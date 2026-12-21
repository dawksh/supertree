package terminal

import (
	"context"
	"maps"
	"slices"
)

// Active inventories live session members, including jobs whose original shell
// has exited. Older hosts must be inspected/stopped with a compatible client;
// leader exit status alone cannot authorize removal of their worktree.
func Active(ctx context.Context, dir string) ([]Info, error) {
	hello, err := Call(ctx, dir, Request{Op: "hello"})
	if err != nil {
		return nil, err
	}
	if !slices.Contains(hello.Status.Capabilities, "session-activity-v1") {
		return nil, failure("protocol_mismatch", "host cannot verify background jobs; preserve its programs and use a compatible client to stop and drain it")
	}
	reply, err := Call(ctx, dir, Request{Op: "activity", Epoch: hello.Status.Epoch})
	return reply.Active, err
}

// activityScans bounds how often one request rescans when terminals start or
// retire underneath it.
const activityScans = 3

// activity enters and leaves with h.mu held. A launch or retirement during a
// scan makes its result stale, so scan again a bounded number of times before
// reporting that activity cannot be verified.
func (h *host) activity(scan func(func(member)) error) Response {
	for range activityScans {
		activeIDs, ok := h.scanActivity(scan)
		if !ok {
			continue
		}
		active := make([]Info, 0, len(activeIDs))
		for _, id := range activeIDs {
			active = append(active, h.info(h.journal.Receipts[h.current[id]]))
		}
		return Response{Active: active}
	}
	return responseError(failure("programs_unknown", "could not tell which programs are still running; try again"))
}

// scanActivity enters and leaves with h.mu held. Pin unreaped leaders in a
// consistent order across concurrent scans. Release every pin before taking
// h.mu again, since restart and retirement take these locks in reverse.
func (h *host) scanActivity(scan func(func(member)) error) ([]string, bool) {
	processes := maps.Clone(h.processes)
	h.mu.Unlock()
	ids := slices.Sorted(maps.Keys(processes))
	sessions := make(map[int]bool, len(ids))
	for _, id := range ids {
		p := processes[id]
		p.sessionMu.Lock()
		if !p.reaped {
			sessions[p.cmd.Process.Pid] = false
		}
	}
	var err error
	if len(sessions) > 0 {
		err = scan(func(m member) {
			if _, owned := sessions[m.session]; owned {
				sessions[m.session] = true
			}
		})
	}
	var activeIDs []string
	for _, id := range ids {
		p := processes[id]
		if !p.reaped && sessions[p.cmd.Process.Pid] {
			activeIDs = append(activeIDs, id)
		}
		p.sessionMu.Unlock()
	}
	h.mu.Lock()
	return activeIDs, err == nil && maps.Equal(processes, h.processes)
}
