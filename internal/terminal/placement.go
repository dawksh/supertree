package terminal

import (
	"context"
	"net"
	"reflect"
	"slices"
	"sync"
	"time"
)

type writerHandle struct {
	conn net.Conn
	done <-chan struct{}
	view string
}

func (r Request) boundScreen(s Screen) Screen {
	s.Binding = r.Binding
	if !r.Hyperlinks {
		s.Links = nil
	}
	return s
}
func (h *host) placementPending(id string) bool {
	for _, op := range h.prepared {
		for _, b := range op.Before {
			if b.TerminalID == id {
				return true
			}
		}
	}
	return false
}

func (h *host) allowAttachment(req Request, id string) error {
	if h.stoppingTerminals[id] {
		return failure("stop_pending", "terminal is still stopping")
	}
	if h.placementPending(id) {
		return failure("placement_pending", "terminal placement is being transferred; reconcile the operation")
	}
	b, managed := h.bindings[id]
	if !managed {
		if req.View != "" || req.Binding != 0 {
			return failure("stale_binding", "terminal has no managed placement")
		}
		return nil
	}
	v, ok := h.viewClaims[req.View]
	if !ok || v.WorkspaceID != b.Location.WorkspaceID || b.Location.PaneID == "" || req.Binding != b.Version {
		return failure("managed_terminal", "use native workspace attachment at the terminal's current placement")
	}
	return nil
}

// placement deliberately waits for input readers outside h.mu. A reader may
// already have passed checkWriter; its completion is the transfer barrier.
func (h *host) placement(ctx context.Context, req Request) Response {
	h.mu.Lock()
	if req.Epoch != h.journal.Epoch || h.stopping {
		h.mu.Unlock()
		return responseError(failure("stale_epoch", "host changed"))
	}
	result := func() Response {
		list := make([]Binding, 0, len(h.bindings))
		for _, b := range h.bindings {
			list = append(list, b)
		}
		slices.SortFunc(list, func(a, b Binding) int {
			if a.TerminalID < b.TerminalID {
				return -1
			}
			if a.TerminalID > b.TerminalID {
				return 1
			}
			return 0
		})
		writers := []string{}
		for id, lease := range h.writers {
			if lease != "" {
				writers = append(writers, id)
			}
		}
		slices.Sort(writers)
		return Response{Bindings: list, Writers: writers}
	}
	if req.Placement == nil {
		r := result()
		h.mu.Unlock()
		return r
	}
	op := *req.Placement
	fail := func(code, msg string) Response { h.mu.Unlock(); return responseError(failure(code, msg)) }
	if len(op.After) > 128 || len(op.Before) > 128 || !identifier(op.OperationID) {
		return fail("invalid_arguments", "invalid placement operation")
	}
	if req.Op == "placement" {
		newCount := 0
		seen := map[string]bool{}
		for _, b := range op.After {
			if seen[b.TerminalID] {
				return fail("invalid_arguments", "duplicate initial terminal binding")
			}
			seen[b.TerminalID] = true
			if _, ok := h.bindings[b.TerminalID]; !ok {
				newCount++
			}
		}
		prunable := map[string]bool{}
		if op.OperationID == "initial" {
			// The controller supplies the complete committed placement set.
			// A failed fresh split may have installed a binding before launch
			// admission. Drop only unused bindings: a host-owned identity or a
			// reader/transfer still in flight must survive reconciliation.
			for id := range h.bindings {
				if seen[id] || h.current[id] != "" || h.processes[id] != nil || h.writers[id] != "" || h.writerHandles[id] != nil {
					continue
				}
				prepared := false
				for _, pending := range h.prepared {
					for _, b := range pending.Before {
						prepared = prepared || b.TerminalID == id
					}
					for _, b := range pending.After {
						prepared = prepared || b.TerminalID == id
					}
				}
				if !prepared {
					// A receipt commit can succeed before its acknowledgement or
					// in-memory current entry. Only indexed durable absence proves
					// this binding has no host identity, including uncertain starts.
					exists, err := h.ledger.hasTerminal(id)
					if err != nil {
						return fail("receipt_uncertain", "cannot verify unused terminal bindings; preserve them")
					}
					if exists {
						continue
					}
					prunable[id] = true
				}
			}
		}
		if len(h.bindings)-len(prunable)+newCount > 128 {
			return fail("resource_limit", "host binding limit reached")
		}
		for _, b := range op.After {
			if !identifier(b.TerminalID) || b.Version != 1 {
				return fail("invalid_arguments", "invalid initial binding")
			}
			if old, ok := h.bindings[b.TerminalID]; ok {
				if old.Location != b.Location {
					return fail("conflict", "host placement differs; reconcile pending operations first")
				}
			} else if h.writers[b.TerminalID] != "" {
				return fail("writer_busy", "detach unmanaged writer before managing its terminal")
			}
		}
		for _, b := range op.After {
			if _, ok := h.bindings[b.TerminalID]; !ok {
				h.bindings[b.TerminalID] = b
			}
		}
		for id := range prunable {
			delete(h.bindings, id)
		}
		r := result()
		h.mu.Unlock()
		return r
	}
	if req.Op == "placement.prepare" {
		if len(op.Before) == 0 || len(op.Before) != len(op.After) {
			return fail("invalid_arguments", "transfer requires matching old and new bindings")
		}
		if old, ok := h.prepared[op.OperationID]; ok {
			if !reflect.DeepEqual(old, op) {
				return fail("conflict", "operation ID has different bindings")
			}
		} else {
			seen := map[string]bool{}
			for i, b := range op.Before {
				a := op.After[i]
				if h.stoppingTerminals[b.TerminalID] {
					return fail("stop_pending", "terminal is still stopping")
				}
				if seen[b.TerminalID] || h.bindings[b.TerminalID] != b || a.TerminalID != b.TerminalID || b.Version == int64(1<<63-1) || a.Version != b.Version+1 {
					return fail("stale_binding", "placement version changed")
				}
				seen[b.TerminalID] = true
				for _, pending := range h.prepared {
					for _, p := range pending.Before {
						if p.TerminalID == b.TerminalID {
							return fail("placement_pending", "another operation reserved this terminal")
						}
					}
				}
				// A transfer can quiesce only its own view. A destination held by a
				// different human view is a conflict even if that tab is not visible.
				for token, v := range h.viewClaims {
					if token != op.View && (v.WorkspaceID == b.Location.WorkspaceID || v.WorkspaceID == a.Location.WorkspaceID) {
						return fail("writer_busy", "another client owns an affected buffer")
					}
				}
				if w := h.writerHandles[b.TerminalID]; w != nil && w.view != op.View {
					return fail("writer_busy", "another client owns this writer")
				}
			}
			h.prepared[op.OperationID] = op
			h.fences[op.OperationID] = make(chan struct{})
		}
		var waits []<-chan struct{}
		for _, b := range op.Before {
			if w := h.writerHandles[b.TerminalID]; w != nil {
				delete(h.writers, b.TerminalID)
				w.conn.Close()
				waits = append(waits, w.done)
			}
		}
		h.mu.Unlock()
		for _, done := range waits {
			select {
			case <-done:
			case <-ctx.Done():
				return responseError(ctx.Err())
			}
		}
		h.mu.Lock()
		if pending, ok := h.prepared[op.OperationID]; ok && reflect.DeepEqual(pending, op) {
			if fence := h.fences[op.OperationID]; fence != nil {
				select {
				case <-fence:
				default:
					close(fence)
				}
			}
			for _, b := range op.Before {
				if h.writers[b.TerminalID] == "" {
					delete(h.writerHandles, b.TerminalID)
				}
			}
		}
		h.mu.Unlock()
		return Response{}
	}
	pending, ok := h.prepared[op.OperationID]
	if !ok {
		// Lost finish replies are harmless. Abort cannot undo an already committed
		// binding; callers reconcile the durable core phase before choosing either.
		if req.Op == "placement.finish" {
			for _, b := range op.After {
				if h.bindings[b.TerminalID] != b {
					return fail("conflict", "no matching prepared or completed placement")
				}
			}
			r := result()
			h.mu.Unlock()
			return r
		}
		return fail("not_found", "prepared operation not found")
	}
	if !reflect.DeepEqual(pending, op) {
		return fail("conflict", "prepared operation differs")
	}
	for _, b := range pending.Before {
		if h.stoppingTerminals[b.TerminalID] {
			return fail("stop_pending", "terminal is still stopping")
		}
	}
	select {
	case <-h.fences[op.OperationID]:
	default:
		return fail("placement_pending", "input reader barrier is not complete")
	}

	if req.Op == "placement.finish" {
		for _, b := range op.After {
			h.bindings[b.TerminalID] = b
		}
	} else if req.Op != "placement.abort" {
		return fail("invalid_arguments", "unknown placement phase")
	}
	delete(h.prepared, op.OperationID)
	delete(h.fences, op.OperationID)
	r := result()
	h.mu.Unlock()
	return r
}

// revokeViewWriters runs under h.mu. The caller waits for every input reader
// outside the mutex before releasing a view or granting a replacement writer.
func (h *host) revokeViewWriters(view string) []<-chan struct{} {
	var waits []<-chan struct{}
	for id, w := range h.writerHandles {
		if w.view == view {
			delete(h.writers, id)
			w.conn.Close()
			waits = append(waits, w.done)
		}
	}
	return waits
}
func waitReaders(ctx context.Context, waits []<-chan struct{}) error {
	for _, done := range waits {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// A view connection is the host-held authority for a selected buffer. Its
// lifetime is independent of the control daemon and bounded by idle timeout.
func (h *host) serveView(ctx context.Context, conn net.Conn, req Request) {
	h.mu.Lock()
	if h.stopping || req.Epoch != h.journal.Epoch || req.Claim == nil || !identifier(req.Claim.WorkspaceID) {
		h.mu.Unlock()
		_ = writeFrame(conn, responseError(failure("invalid_arguments", "view requires current epoch and workspace")))
		return
	}
	workspace := req.Claim.WorkspaceID
	if h.viewChanges[workspace] {
		h.mu.Unlock()
		_ = writeFrame(conn, responseError(failure("writer_busy", "buffer writer is being fenced; retry attachment explicitly")))
		return
	}
	var waits []<-chan struct{}
	for id, v := range h.viewClaims {
		if v.WorkspaceID != workspace {
			continue
		}
		if !req.Force {
			h.mu.Unlock()
			_ = writeFrame(conn, responseError(failure("writer_busy", "buffer already has a writable view; open read-only or explicitly take over")))
			return
		}
		waits = append(waits, h.revokeViewWriters(id)...)
		if c := h.viewHandles[id]; c != nil {
			c.Close()
		}
		delete(h.viewClaims, id)
		delete(h.viewHandles, id)
	}
	// Reserve this buffer while old readers finish. Repeated takeovers cannot
	// grant a new lease while bytes from the previous owner are still in flight.
	h.viewChanges[workspace] = true
	h.mu.Unlock()
	err := waitReaders(ctx, waits)
	h.mu.Lock()
	delete(h.viewChanges, workspace)
	if err != nil || h.stopping || ctx.Err() != nil {
		h.mu.Unlock()
		return
	}
	claim := ViewClaim{WorkspaceID: workspace, Token: token()}
	h.viewClaims[claim.Token] = claim
	h.viewHandles[claim.Token] = conn
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		waits := h.revokeViewWriters(claim.Token)
		delete(h.viewClaims, claim.Token)
		delete(h.viewHandles, claim.Token)
		// A takeover may already own the transition reservation. Only release
		// a reservation created here; an old view cannot unlock a newer fence.
		ownsFence := !h.viewChanges[workspace]
		if ownsFence {
			h.viewChanges[workspace] = true
		}
		h.mu.Unlock()
		// Keep the buffer reserved until the final checked write has drained.
		// Host cancellation closes all readers, so shutdown cannot deadlock here.
		_ = waitReaders(ctx, waits)
		h.mu.Lock()
		if ownsFence {
			delete(h.viewChanges, workspace)
		}
		h.mu.Unlock()
	}()
	_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if writeFrame(conn, Response{View: &claim}) != nil {
		return
	}
	for {
		_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		var ping Request
		if readFrame(conn, &ping, MaxRequest) != nil || ping.Op != "ping" || ping.Epoch != req.Epoch || ping.Namespace != req.Namespace || ping.Version != ProtocolVersion || ctx.Err() != nil {
			return
		}
		_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
		if writeFrame(conn, Response{Event: "pong"}) != nil {
			return
		}
	}
}

type View struct {
	Claim  ViewClaim
	conn   net.Conn
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

func OpenView(ctx context.Context, dir, workspace string) (*View, error) {
	return openView(ctx, dir, workspace, false, nil)
}

func OpenViewKnown(ctx context.Context, dir, workspace string, host Status) (*View, error) {
	return openView(ctx, dir, workspace, false, &host)
}

// TakeoverView explicitly revokes the current human writer. It never stops or
// restarts a program, replays input, changes a placement or resizes a PTY.
func TakeoverView(ctx context.Context, dir, workspace string) (*View, error) {
	return openView(ctx, dir, workspace, true, nil)
}
func openView(ctx context.Context, dir, workspace string, takeover bool, known *Status) (*View, error) {
	conn, status, direct, err := dialStreamHost(ctx, dir, known)
	if err != nil {
		return nil, err
	}
	stopDial := context.AfterFunc(ctx, func() { conn.Close() })
	defer stopDial()
	capabilities := []string{"native-view-v1"}
	if takeover {
		capabilities = append(capabilities, "native-view-takeover-v1")
	}
	if err = RequireCapabilities(*status, capabilities...); err != nil {
		conn.Close()
		return nil, err
	}
	req := Request{Version: ProtocolVersion, Namespace: status.Namespace, Epoch: status.Epoch, Op: "view", Claim: &ViewClaim{WorkspaceID: workspace}, Force: takeover}
	if err = writeFrame(conn, req); err != nil {
		conn.Close()
		return nil, err
	}
	var reply Response
	if err = readFrame(conn, &reply, MaxMessage); err != nil {
		conn.Close()
		return nil, err
	}
	if reply.Error != nil {
		conn.Close()
		if direct && reply.Error.Code == "protocol_mismatch" {
			return openView(ctx, dir, workspace, takeover, nil)
		}
		return nil, reply.Error
	}
	if reply.View == nil || !identifier(reply.View.Token) || reply.View.WorkspaceID != workspace {
		conn.Close()
		return nil, failure("protocol_mismatch", "missing view claim")
	}
	life, cancel := context.WithCancel(ctx)
	v := &View{Claim: *reply.View, conn: conn, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(v.done)
		defer conn.Close()
		stop := context.AfterFunc(life, func() { conn.Close() })
		defer stop()
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-life.Done():
				return
			case <-ticker.C:
				_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
				req.Op = "ping"
				req.Claim = nil
				if writeFrame(conn, req) != nil {
					return
				}
				var response Response
				if readFrame(conn, &response, MaxMessage) != nil || response.Event != "pong" {
					return
				}
			}
		}
	}()
	return v, nil
}
func (v *View) Done() <-chan struct{} { return v.done }
func (v *View) Close()                { v.once.Do(func() { v.cancel(); v.conn.Close(); <-v.done }) }
