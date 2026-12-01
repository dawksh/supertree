package terminal

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"time"

	"golang.org/x/sys/unix"
)

// Diagnostics deliberately omits launch definitions, input/view tokens, screen
// contents and log tails. An unreachable host is never evidence of permission
// to replace it; Running is determined from its process-held lock.
type Diagnostics struct {
	Directory string   `json:"directory"`
	Running   bool     `json:"running"`
	Reachable bool     `json:"reachable"`
	Host      *Status  `json:"host,omitempty"`
	Journal   string   `json:"journal"`
	Receipts  int      `json:"receipts"`
	Draining  bool     `json:"draining"`
	Writers   []string `json:"writers"`
	Views     []string `json:"views"`
	Pending   []string `json:"pending_placements"`
	Problems  []string `json:"problems"`
	Next      []string `json:"next"`
	Repaired  bool     `json:"repaired,omitempty"`
}

// diagnostics runs under the host mutex; its indexed count reads no definitions
// or terminal output and performs no network IO.
func (h *host) diagnostics() Diagnostics {
	s := h.inventory()
	d := Diagnostics{Directory: h.dir, Running: true, Reachable: true, Host: &s, Journal: "valid", Draining: h.draining, Writers: []string{}, Views: []string{}, Pending: []string{}, Problems: []string{}, Next: []string{}}
	var countErr error
	d.Receipts, countErr = h.ledger.count()
	if countErr != nil {
		d.Journal = "invalid"
		d.Problems = append(d.Problems, "Receipt index could not be inspected.")
	}
	for id := range h.writers {
		d.Writers = append(d.Writers, id)
	}
	for _, v := range h.viewClaims {
		d.Views = append(d.Views, v.WorkspaceID)
	}
	for id := range h.prepared {
		d.Pending = append(d.Pending, id)
	}
	slices.Sort(d.Writers)
	slices.Sort(d.Views)
	slices.Sort(d.Pending)
	if len(d.Pending) > 0 {
		d.Next = append(d.Next, "Reconnect the native control daemon to reconcile pending placements; do not clear receipts or layouts.")
	}
	if h.draining {
		d.Next = append(d.Next, "Admission is paused for this host epoch. Attach/inspect/stop still work; resume explicitly or stop once no jobs remain.")
	}
	return d
}

// Diagnose works with a live, incompatible, stopped or damaged namespace. It
// never creates a directory, starts a host, changes an epoch or repairs state.
func Diagnose(ctx context.Context, dir string) (Diagnostics, error) {
	dir, err := privateDir(dir, false)
	if err != nil {
		return Diagnostics{}, err
	}
	if err = testScope(dir); err != nil {
		return Diagnostics{}, err
	}
	d := Diagnostics{Directory: dir, Writers: []string{}, Views: []string{}, Pending: []string{}, Problems: []string{}, Next: []string{}}
	d.Running, err = Running(dir)
	if err != nil {
		return d, err
	}
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	hello, callErr := Call(probe, dir, Request{Op: "hello"})
	if callErr == nil {
		d.Host, d.Reachable = hello.Status, true
		if slices.Contains(hello.Status.Capabilities, "host-diagnostics-v1") {
			r, e := Call(probe, dir, Request{Op: "diagnostics", Epoch: hello.Status.Epoch})
			if e == nil && r.Diagnostics != nil {
				d = *r.Diagnostics
			} else {
				d.Problems = append(d.Problems, "Live host diagnostics were unavailable; preserve its programs.")
			}
		} else {
			d.Next = append(d.Next, "Loaded host predates extended diagnostics; keep using its compatible client until an explicit drain/stop.")
		}
	} else if d.Running {
		d.Problems = append(d.Problems, "A host owns the namespace but could not negotiate this client protocol.")
		d.Next = append(d.Next, "Keep the host and private state. Use the client binary matching the loaded host; do not force-stop it to upgrade.")
	} else {
		d.Next = append(d.Next, "No host lock is held. Explicit host start reads receipts as historical; it never restores PTYs or replays launches.")
	}
	j, err := readJournal(dir)
	if err != nil {
		d.Journal = "invalid"
		d.Problems = append(d.Problems, "Private receipt state is unreadable, unsafe, corrupt or from an unsupported version.")
		d.Next = append(d.Next, "Preserve the entire private namespace for recovery; use a separate new namespace rather than deleting replay guards.")
	} else if j.Receipts == nil {
		d.Journal = "absent"
	} else {
		d.Journal = "valid"
		d.Receipts, err = receiptCount(dir)
		if err != nil {
			d.Journal = "invalid"
			d.Problems = append(d.Problems, "Receipt count could not be inspected.")
		}
	}
	return d, nil
}

// RepairEndpoint removes only an abandoned socket, holding both lifecycle
// locks. It refuses live hosts, corrupt/future journals and non-socket paths.
// Receipt replay guards, epochs, layouts, logs and programs remain untouched.
func RepairEndpoint(ctx context.Context, dir string) (Diagnostics, error) {
	dir, err := privateDir(dir, false)
	if err != nil {
		return Diagnostics{}, err
	}
	if err = testScope(dir); err != nil {
		return Diagnostics{}, err
	}
	var locks []*os.File
	defer func() {
		for _, f := range locks {
			f.Close()
		}
	}()
	for _, name := range []string{"startup.lock", "host.lock"} {
		f, e := openPrivate(filepath.Join(dir, name), unix.O_CREAT|unix.O_RDWR)
		if e != nil {
			return Diagnostics{}, e
		}
		locks = append(locks, f)
		if e = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); e != nil {
			return Diagnostics{}, failure("host_busy", "host is running or starting; repair never replaces an owned namespace")
		}
	}
	if _, err = readJournal(dir); err != nil {
		return Diagnostics{}, failure("invalid_state", "repair will not rewrite private receipts; preserve this namespace and use a separate one for new programs")
	}
	if err = ctx.Err(); err != nil {
		return Diagnostics{}, err
	}
	socket := socketPath(dir)
	if info, err := os.Lstat(socket); err == nil {
		if _, err = privateDir(filepath.Dir(socket), false); err != nil {
			return Diagnostics{}, err
		}
		if info.Mode()&os.ModeSocket == 0 {
			return Diagnostics{}, failure("unsafe_state", "repair refuses a non-socket endpoint")
		}
		conn, e := (&net.Dialer{Timeout: 200 * time.Millisecond}).DialContext(ctx, "unix", socket)
		if e == nil {
			conn.Close()
			return Diagnostics{}, failure("host_busy", "an endpoint still accepts connections; preserve it for inspection")
		}
		// Only connection-refused establishes an abandoned socket. Timeout,
		// cancellation or permission errors are uncertainty, never deletion.
		if !errors.Is(e, unix.ECONNREFUSED) {
			return Diagnostics{}, failure("host_busy", "endpoint liveness is uncertain; preserve it for inspection")
		}
		if err = os.Remove(socket); err != nil {
			return Diagnostics{}, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Diagnostics{}, err
	}
	return Diagnostics{Directory: dir, Journal: "preserved", Repaired: true, Writers: []string{}, Views: []string{}, Pending: []string{}, Problems: []string{}, Next: []string{"Stale endpoint cleared; explicitly start the host when ready. No programs or receipts were changed."}}, nil
}
