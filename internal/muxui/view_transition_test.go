package muxui

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/terminal"
)

func TestNextBufferClaimRespectsTerminalOverlap(t *testing.T) {
	t.Run("independent", func(t *testing.T) { testNextBufferClaim(t, false) })
	t.Run("shared", func(t *testing.T) { testNextBufferClaim(t, true) })
}

func testNextBufferClaim(t *testing.T, shared bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dir := filepath.Join(t.TempDir(), "host")
	ready, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- terminal.ServeReady(ctx, dir, func() { close(ready) }) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	old, err := terminal.OpenView(ctx, dir, "old")
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	oldReader := &livePane{target: terminal.Target{TerminalID: "old-terminal", Generation: 1}, queue: make(chan paneInput, 1), done: make(chan struct{})}
	nextID := "new-terminal"
	if shared {
		nextID = oldReader.target.TerminalID
	}
	u := &workspaceUI{ctx: ctx, hostDir: dir, workspace: "next", tab: "tab", view: old,
		panes: map[string]*livePane{"old": oldReader}, viewReplies: make(chan viewReply, 1)}
	u.data.Buffers = core.Buffers{Buffers: []core.SavedBuffer{{Buffer: buffer.Document{Version: 1, WorkspaceID: "next", Tabs: []buffer.Tab{{ID: "tab", Root: "pane", Nodes: []buffer.Node{{ID: "pane", Kind: "pane", TerminalID: nextID}}}}}}}}
	u.claimView()
	defer func() { cancel(); u.views.Wait() }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		diagnostics, err := terminal.Diagnose(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(diagnostics.Views, "next") {
			if !slices.Contains(diagnostics.Views, "old") {
				t.Fatal("old view was released before its queued input drained")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("independent next claim waited for old readers")
		}
		time.Sleep(time.Millisecond)
	}
	receiveView := func(workspace string) *terminal.View {
		t.Helper()
		select {
		case reply := <-u.viewReplies:
			if reply.err != nil || reply.view == nil || reply.view.Claim.WorkspaceID != workspace {
				t.Fatal("next view was not published", reply.err)
			}
			return reply.view
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		return nil
	}
	if shared {
		select {
		case reply := <-u.viewReplies:
			if reply.view != nil {
				reply.view.Close()
			}
			t.Fatal("shared terminal view was published before queued input drained")
		default:
		}
	} else {
		next := receiveView("next") // unrelated queues do not delay the frame.
		defer next.Close()
		// A rapid return must respect the old view until its own queue drains,
		// then acquire a fresh claim without taking over or replaying input.
		u.view, u.workspace = next, "old"
		u.claimView()
		select {
		case reply := <-u.viewReplies:
			if reply.view != nil {
				reply.view.Close()
			}
			t.Fatal("rapid return bypassed the old reader barrier", reply.err)
		case <-time.After(100 * time.Millisecond):
		}
	}
	close(oldReader.done)
	if shared {
		receiveView("next").Close()
	} else {
		returned := receiveView("old")
		if returned.Claim.Token == old.Claim.Token {
			t.Fatal("rapid return reused a retiring view claim")
		}
		returned.Close()
	}
}
