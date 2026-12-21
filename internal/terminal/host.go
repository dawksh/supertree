package terminal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"golang.org/x/sys/unix"
)

type receipt struct {
	Retired     bool     `json:"retired,omitempty"`
	Launch      Launch   `json:"launch"`
	Fingerprint [32]byte `json:"fingerprint"`
	Info        Info     `json:"info"`
}
type journal struct {
	Version  int                `json:"version"`
	Epoch    string             `json:"epoch"`
	Receipts map[string]receipt `json:"receipts"`
}

type host struct {
	mu              sync.Mutex // journal/launch serialization; never used by PTY readers.
	dir             string
	journal         journal
	current         map[string]string // terminal ID -> most recent request ID
	processes       map[string]*process
	stopping        bool
	draining        bool
	unattendedStops map[string]bool // prevents a new writer or mutation of the stopping PTY
	workers         sync.WaitGroup
	bindings        map[string]Binding
	prepared        map[string]Placement
	fences          map[string]chan struct{}
	viewClaims      map[string]ViewClaim
	viewHandles     map[string]net.Conn
	viewChanges     map[string]bool
	writerHandles   map[string]*writerHandle
	writers         map[string]string
	// Private failure-injection seam; production commits the indexed ledger.
	save     func(string, journal) error
	ledger   *receiptLedger
	capacity Capacity
}

func loadHost(dir string) (*host, error) {
	return loadHostWithLimit(dir, 0)
}

func loadHostWithLimit(dir string, limit int) (*host, error) {
	h := &host{dir: dir, current: map[string]string{}, processes: map[string]*process{}, writers: map[string]string{}, bindings: map[string]Binding{}, prepared: map[string]Placement{}, fences: map[string]chan struct{}{}, viewClaims: map[string]ViewClaim{}, viewHandles: map[string]net.Conn{}, viewChanges: map[string]bool{}, writerHandles: map[string]*writerHandle{}}
	capacity, err := StartupCapacity(dir, limit)
	if err != nil {
		return nil, err
	}
	h.capacity = capacity
	h.ledger, err = openReceiptLedger(dir, capacity)
	if err != nil {
		return nil, err
	}
	loaded := false
	defer func() {
		if !loaded {
			_ = h.ledger.db.Close()
		}
	}()
	h.save = h.ledger.snapshot
	h.journal = journal{Version: 2, Epoch: token(), Receipts: map[string]receipt{}}
	old, err := h.ledger.current()
	if err != nil {
		return nil, err
	}
	for id, r := range old.Receipts {
		switch r.Info.State {
		case "running", "starting":
			r.Info.State = "lost"
			r.Info.Error = "previous host was lost; inspect before an explicit restart"
		}
		r.Info.PID = 0 // never adopt/signal a historical PID.
		h.journal.Receipts[id] = r
		if r.Retired {
			continue
		}
		previous, ok := h.current[r.Info.TerminalID]
		if !ok || h.journal.Receipts[previous].Info.Generation < r.Info.Generation {
			h.current[r.Info.TerminalID] = id
		}
	}
	if len(h.current) > h.capacity.Terminals || int64(len(h.current))*ReservationBytes > h.capacity.MemoryMiB<<20 {
		return nil, failure("invalid_state", "terminal inventory exceeds namespace bound")
	}
	if err := h.save(dir, h.journal); err != nil {
		return nil, err
	}
	loaded = true
	return h, nil
}

// readJournal validates without advancing the epoch or rewriting private state.
// Diagnostics and endpoint repair must never adopt receipts by loading a host.
func readLegacyJournal(dir string) (journal, error) {
	var old journal
	f, err := openPrivate(filepath.Join(dir, "receipts.json"), unix.O_RDONLY)
	if err == nil {
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, MaxMessage+1))
		if err != nil {
			return old, err
		}
		if len(b) > MaxMessage {
			return old, failure("invalid_state", "terminal receipt journal exceeds bound")
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if dec.Decode(&old) != nil || dec.Decode(new(any)) != io.EOF || old.Version != 1 || !identifier(old.Epoch) || len(old.Receipts) > 128 || old.Receipts == nil {
			return old, failure("invalid_state", "terminal receipt journal is invalid; preserve it for explicit recovery")
		}
		generations := map[string]map[int64]bool{}
		for id, r := range old.Receipts {
			if !validLaunch(r.Launch) || r.Launch.RequestID != id || r.Info.TerminalID != r.Launch.TerminalID || r.Info.Generation != r.Launch.Generation || r.Info.RequestID != id || r.Info.WorkspaceID != r.Launch.Definition.WorkspaceID || !identifier(r.Info.HostEpoch) || r.Launch.Definition.Validate() != nil || fingerprint(r.Launch) != r.Fingerprint {
				return old, failure("invalid_state", "terminal receipt identity/definition is invalid")
			}
			switch r.Info.State {
			case "running", "starting", "exited", "failed-to-start", "lost":
			default:
				return old, failure("invalid_state", "terminal receipt state is invalid")
			}
			if generations[r.Info.TerminalID] == nil {
				generations[r.Info.TerminalID] = map[int64]bool{}
			}
			if generations[r.Info.TerminalID][r.Info.Generation] {
				return old, failure("invalid_state", "duplicate terminal generation in journal")
			}
			generations[r.Info.TerminalID][r.Info.Generation] = true
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return old, err
	}
	return old, nil
}

func atomicJournal(dir string, j journal) error {
	if j.Version == 2 {
		capacity, err := readCapacity(dir)
		if err != nil {
			return err
		}
		l, err := connectLedger(dir, true, capacity)
		if err != nil {
			return err
		}
		defer l.db.Close()
		return l.snapshot(dir, j)
	}
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	if len(b) > MaxMessage {
		return failure("resource_limit", "terminal receipts exceed journal bound")
	}
	f, err := os.CreateTemp(dir, ".receipt-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	defer f.Close()
	if _, err = f.Write(b); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(name, filepath.Join(dir, "receipts.json")); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func fingerprint(l Launch) [32]byte { b, _ := json.Marshal(l); return sha256.Sum256(b) }
func validLaunch(l Launch) bool {
	return identifier(l.RequestID) && identifier(l.TerminalID) && l.Generation > 0
}
func (h *host) info(r receipt) Info {
	if p := h.processes[r.Info.TerminalID]; p != nil && h.current[r.Info.TerminalID] == r.Info.RequestID {
		return p.info(r.Info)
	}
	return r.Info
}
func (h *host) status() Status {
	result := Status{Version: ProtocolVersion, Namespace: namespace(h.dir), Epoch: h.journal.Epoch, PID: os.Getpid(), Capabilities: []string{"launch-receipts-v1", "screen-inspect-v1", "legacy-xterm-256color", "bounded-graphemes-256"}, Terminals: []Info{}, ReservedBytes: int64(len(h.current)) * ReservationBytes}
	result.Directory = h.dir
	result.Capabilities = append(result.Capabilities, "screen-stream-v1", "single-writer-input-v1", "native-placement-v1", "native-view-v1", "terminal-retire-v1", "session-activity-v1")
	result.Capabilities = append(result.Capabilities, "native-view-takeover-v1", "host-drain-v1", "host-diagnostics-v1", "history-snapshot-v1", "focus-events-v1")
	result.Capabilities = append(result.Capabilities, "indexed-receipts-v2", "host-capacity-v1", "terminal-metrics-v1")
	result.Capabilities = append(result.Capabilities, "terminal-retire-replay-v1")
	result.Capabilities = append(result.Capabilities, "compact-hello-v1")
	result.Capabilities = append(result.Capabilities, "attach-size-v1")
	result.Capabilities = append(result.Capabilities, "screen-runs-v1")
	result.Capabilities = append(result.Capabilities, "stream-hello-v1")
	result.Capabilities = append(result.Capabilities, "unattended-stop-v1", "unattended-stop-v2")
	result.Capabilities = append(result.Capabilities, "wheel-events-v1", "screen-mouse-tracking-v1", wideScreenCapability, styledCellsCapability)
	return result
}

func (h *host) inventory() Status {
	result := h.status()
	for _, id := range h.current {
		result.Terminals = append(result.Terminals, h.info(h.journal.Receipts[id]))
	}
	sort.Slice(result.Terminals, func(i, j int) bool { return result.Terminals[i].TerminalID < result.Terminals[j].TerminalID })
	return result
}

func (h *host) persist(r receipt) error {
	h.journal.Receipts[r.Launch.RequestID] = r
	if err := h.save(h.dir, h.journal); err != nil {
		// The ledger checks disk usage before commit. Only the initial reservation
		// can be reported as a definitive refusal, before any child could start.
		if r.Info.State == "starting" && responseError(err).Error.Code == "resource_limit" {
			return err
		}
		return failure("receipt_uncertain", "could not persist terminal outcome; inspect inventory before retrying")
	}
	return nil
}

func (h *host) ensure(ctx context.Context, l Launch, restart bool) (Info, error) {
	if !validLaunch(l) {
		return Info{}, failure("invalid_arguments", "valid request ID, terminal ID and nonzero generation are required")
	}
	if err := l.Definition.Validate(); err != nil {
		return Info{}, err
	}
	old, ok := h.journal.Receipts[l.RequestID]
	if !ok {
		var err error
		old, ok, err = h.ledger.lookup(l.RequestID)
		if err != nil {
			return Info{}, failure("invalid_state", "receipt lookup failed; preserve replay history")
		}
		if old.Info.HostEpoch != h.journal.Epoch {
			old.Info.PID = 0
			if old.Info.State == "running" || old.Info.State == "starting" {
				old.Info.State = "lost"
			}
		}
	}
	if ok {
		if old.Fingerprint != fingerprint(l) {
			return Info{}, failure("conflict", "request ID was already used with another launch")
		}
		if old.Retired {
			return Info{}, failure("terminal_retired", "this launch was explicitly retired; it cannot run again")
		}
		return h.info(old), nil
	}
	if h.draining {
		return Info{}, failure("host_draining", "host is drained; existing programs remain usable; explicitly resume admission before a new launch or restart")
	}
	isRetired, err := h.ledger.isRetired(l.TerminalID, 0)
	if err != nil {
		return Info{}, failure("invalid_state", "terminal identity lookup failed")
	}
	if isRetired {
		return Info{}, failure("terminal_retired", "retired terminal identities cannot be reused")
	}
	receiptCount, err := h.ledger.count()
	if err != nil {
		return Info{}, err
	}
	if receiptCount >= h.capacity.Receipts {
		return Info{}, failure("resource_limit", "terminal receipt quota reached; existing programs remain usable")
	}
	var retired *process
	if previous, ok := h.current[l.TerminalID]; ok {
		if h.unattendedStops[l.TerminalID] {
			return Info{}, failure("stop_pending", "terminal is still stopping")
		}
		r := h.journal.Receipts[previous]
		if !restart || r.Info.Generation == math.MaxInt64 || l.Generation != r.Info.Generation+1 {
			return Info{}, failure("conflict", "terminal already exists; restart requires its next generation")
		}
		// Restart is not an implicit stop or an opportunity to change ownership
		// or cwd. The controller may replace argv/environment, for example with
		// a recipe's resume command, after validating it for the same worktree.
		if r.Launch.Definition.WorkspaceID != l.Definition.WorkspaceID || r.Launch.Definition.Directory != l.Definition.Directory {
			return Info{}, failure("conflict", "restart must preserve the terminal's worktree and directory")
		}
		if p := h.processes[l.TerminalID]; p != nil {
			members, err := p.members()
			if err != nil {
				return Info{}, failure("stop_failed", "cannot verify terminal session")
			}
			if len(members) > 0 {
				return Info{}, failure("conflict", "stop the existing terminal session before restarting")
			}
			if err := p.stop(false); err != nil {
				return Info{}, err
			}
			r.Info = p.info(r.Info)
			// The exit watcher may still be waiting for this lock. Preserve the
			// superseded receipt's final outcome before advancing current, so an
			// old request can never report an already-restarted process as live.
			if err := h.persist(r); err != nil {
				return Info{}, err
			}
			retired = p
		}
	} else if restart || l.Generation != 1 {
		return Info{}, failure("conflict", "new terminals start at generation 1")
	} else if err := h.capacity.CheckNewTerminal(len(h.current)); err != nil {
		return Info{}, err
	}
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	r := receipt{Launch: l, Fingerprint: fingerprint(l), Info: Info{TerminalID: l.TerminalID, Generation: l.Generation, WorkspaceID: l.Definition.WorkspaceID, RequestID: l.RequestID, HostEpoch: h.journal.Epoch, State: "starting", EnvironmentKeys: envKeys(l.Definition)}}
	// Before spawn, durable starting means a new host cannot infer permission
	// to execute this request again after a crash at any later instruction.
	if err := h.persist(r); err != nil {
		delete(h.journal.Receipts, l.RequestID)
		return Info{}, err
	}
	h.current[l.TerminalID] = l.RequestID
	h.pruneReceipts()
	if retired != nil {
		retired.dispose()
		delete(h.processes, l.TerminalID)
	}
	p, err := startProcess(l.Definition)
	if err != nil {
		r.Info.State = "failed-to-start"
		r.Info.Error = "executable failed to start"
		if e := h.persist(r); e != nil {
			return r.Info, e
		}
		return r.Info, nil
	}
	h.processes[l.TerminalID] = p
	r.Info.State = "running"
	r.Info.PID = p.cmd.Process.Pid
	h.workers.Add(1)
	go func() {
		defer h.workers.Done()
		<-p.exited
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.current[l.TerminalID] == l.RequestID {
			latest := h.journal.Receipts[l.RequestID]
			latest.Info = p.info(latest.Info)
			_ = h.persist(latest)
		}
	}()
	if err := h.persist(r); err != nil {
		return r.Info, err
	}
	return p.info(r.Info), nil
}

func (h *host) target(t *Target) (receipt, *process, error) {
	if t == nil || !identifier(t.TerminalID) || t.Generation <= 0 {
		return receipt{}, nil, failure("invalid_arguments", "terminal ID and generation are required")
	}
	id, ok := h.current[t.TerminalID]
	if !ok {
		return receipt{}, nil, failure("not_found", "terminal is not in this host inventory")
	}
	r := h.journal.Receipts[id]
	if r.Info.Generation != t.Generation {
		return receipt{}, nil, failure("stale_generation", "terminal generation changed; inspect before retrying")
	}
	return r, h.processes[t.TerminalID], nil
}

func (h *host) handle(ctx context.Context, req Request) (Response, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopping {
		return responseError(failure("host_stopping", "terminal host is stopping")), false
	}
	if req.Op == "hello.compact" {
		status := h.status()
		return Response{Status: &status}, false
	}
	if req.Op == "hello" || req.Op == "inventory" {
		status := h.inventory()
		return Response{Status: &status}, false
	}
	if req.Epoch != h.journal.Epoch {
		return responseError(failure("stale_epoch", "host epoch changed; reconcile inventory without replaying input or launches")), false
	}
	switch req.Op {
	case "capacity":
		c := h.capacity
		return Response{Capacity: &c}, false
	case "metrics":
		m, err := h.metrics()
		if err != nil {
			return responseError(err), false
		}
		return Response{Metrics: &m}, false
	case "diagnostics", "drain", "resume":
		if req.Op != "diagnostics" {
			h.draining = req.Op == "drain"
		}
		d := h.diagnostics()
		return Response{Diagnostics: &d}, false
	case "activity":
		active := []Info{}
		for id, request := range h.current {
			p := h.processes[id]
			if p == nil {
				continue
			}
			members, err := p.members()
			if err != nil {
				return responseError(failure("programs_unknown", "cannot verify terminal session activity")), false
			}
			if len(members) > 0 {
				active = append(active, h.info(h.journal.Receipts[request]))
			}
		}
		sort.Slice(active, func(i, j int) bool { return active[i].TerminalID < active[j].TerminalID })
		return Response{Active: active}, false
	case "view.check":
		if req.Claim == nil || h.viewClaims[req.Claim.Token].WorkspaceID != req.Claim.WorkspaceID || req.Claim.Token == "" {
			return responseError(failure("stale_view", "writable view claim is required")), false
		}
		return Response{}, false
	case "ensure", "restart":
		if req.Launch == nil {
			return responseError(failure("invalid_arguments", "launch is required")), false
		}
		info, err := h.ensure(ctx, *req.Launch, req.Op == "restart")
		if err != nil {
			return responseError(err), false
		}
		return Response{Info: &info}, false
	case "stop.unattended":
		return h.stopUnattended(req), false
	case "inspect", "screen", "history", "stop":
		r, p, err := h.target(req.Target)
		if err != nil {
			return responseError(err), false
		}
		if req.Op == "history" {
			if p == nil {
				return responseError(failure("terminal_lost", "this host has no live history for that receipt")), false
			}
			history, err := p.history(r.Info, req.StyledCells)
			if err != nil {
				return responseError(err), false
			}
			return Response{History: &history}, false
		}
		if req.Op == "screen" {
			if p == nil {
				return responseError(failure("terminal_lost", "this host has no live screen for that receipt")), false
			}
			screen, err := p.screen(r.Info, req.Row, req.Rows)
			if err != nil {
				return responseError(err), false
			}
			return Response{Screen: &screen}, false
		}
		if req.Op == "stop" && p != nil {
			if h.unattendedStops[r.Info.TerminalID] {
				return responseError(failure("stop_pending", "terminal is still stopping")), false
			}
			if err = p.stop(req.Force); err != nil {
				return responseError(err), false
			}
			r.Info = p.info(r.Info)
			if err = h.persist(r); err != nil {
				return responseError(err), false
			}
		}
		info := h.info(r)
		return Response{Info: &info}, false
	case "retire":
		if err := h.retire(req.Target); err != nil {
			return responseError(err), false
		}
		return Response{}, false
	case "shutdown":
		if !req.Force {
			for _, p := range h.processes {
				members, err := p.members()
				if err != nil || len(members) > 0 {
					return responseError(failure("conflict", "host has running jobs; stop them or explicitly force host shutdown")), false
				}
			}
		}
		h.stopping = true
		return Response{}, true
	default:
		return responseError(failure("unknown_command", "unsupported terminal host operation")), false
	}
}

// stopUnattended starts and returns with h.mu held. Reserve this generation
// before waiting on signals or PTY output so other writers remain responsive.
func (h *host) stopUnattended(req Request) Response {
	r, p, err := h.target(req.Target)
	if err != nil {
		return responseError(err)
	}
	id := r.Info.TerminalID
	if h.unattendedStops[id] {
		return responseError(failure("stop_pending", "terminal is still stopping"))
	}
	if h.writers[id] != "" || h.writerHandles[id] != nil || h.placementPending(id) {
		return responseError(failure("writer_busy", "a human owns this terminal or is moving it"))
	}
	location := h.bindings[id].Location.WorkspaceID
	for _, view := range h.viewClaims {
		if view.WorkspaceID == location || view.WorkspaceID == r.Info.WorkspaceID {
			return responseError(failure("writer_busy", "a human owns the terminal's workspace view"))
		}
	}
	if p == nil {
		info := h.info(r)
		return Response{Info: &info}
	}
	if h.unattendedStops == nil {
		h.unattendedStops = make(map[string]bool)
	}
	h.unattendedStops[id] = true
	h.mu.Unlock()
	err = p.stop(false)
	h.mu.Lock()
	delete(h.unattendedStops, id)
	if err != nil {
		return responseError(err)
	}
	r.Info = p.info(r.Info)
	if err := h.persist(r); err != nil {
		return responseError(err)
	}
	return Response{Info: &r.Info}
}

// retire releases a stopped terminal's screen and inventory slot. Its bounded
// receipts remain replay guards: a delayed old request must never launch again.
func (h *host) retire(t *Target) error {
	r, p, err := h.target(t)
	if err != nil {
		if t != nil && identifier(t.TerminalID) && t.Generation > 0 {
			retired, e := h.ledger.isRetired(t.TerminalID, t.Generation)
			if e != nil {
				return failure("receipt_uncertain", "could not reconcile retirement; preserve the pending intent")
			}
			if retired {
				return nil
			}
		}
		return err
	}
	id := r.Info.TerminalID
	if h.unattendedStops[id] {
		return failure("stop_pending", "terminal is still stopping")
	}
	if p != nil {
		members, err := p.members()
		if err != nil {
			return failure("stop_failed", "cannot verify terminal session")
		}
		if len(members) > 0 {
			return failure("conflict", "stop the terminal before retiring it")
		}
	}
	// An attached viewer of the stopped program only sees its stream end, as
	// on restart; its lease entries are cleared when that connection closes.
	next := journal{Version: h.journal.Version, Epoch: h.journal.Epoch, Receipts: map[string]receipt{}}
	for request, receipt := range h.journal.Receipts {
		if receipt.Info.TerminalID == id {
			receipt.Info = h.info(receipt)
			receipt.Retired = true
		}
		next.Receipts[request] = receipt
	}
	if err := h.save(h.dir, next); err != nil {
		return failure("receipt_uncertain", "could not persist terminal retirement")
	}
	h.journal = next
	delete(h.current, id)
	h.pruneReceipts()
	delete(h.bindings, id)
	if p != nil {
		delete(h.processes, id)
		p.dispose()
	}
	return nil
}

func (h *host) close() {
	h.mu.Lock()
	h.stopping = true
	for id, p := range h.processes {
		if err := p.stop(true); err != nil {
			continue
		} // do not claim an exit we cannot verify.
		r := h.journal.Receipts[h.current[id]]
		r.Info = p.info(r.Info)
		_ = h.persist(r)
		p.dispose()
	}
	h.mu.Unlock()
	h.workers.Wait()
	if h.ledger != nil {
		_ = h.ledger.db.Close()
	}
}

// Only current definitions stay in memory. Replays query indexed compact
// outcomes; old request IDs and retired identities remain durable on disk.
func (h *host) pruneReceipts() {
	for id, r := range h.journal.Receipts {
		if h.current[r.Info.TerminalID] != id {
			delete(h.journal.Receipts, id)
		}
	}
}
