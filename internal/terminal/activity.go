package terminal

import (
	"context"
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
