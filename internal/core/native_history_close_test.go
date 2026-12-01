package core_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/store"
	"github.com/dawksh/supertree/internal/terminal"
)

func TestCloseRemovedBufferWithLargeLaunchHistory(t *testing.T) {
	f := stoppedNativeTerminal(t)
	ctx := context.Background()
	doc := buffer.Document{Version: 1, WorkspaceID: f.workspaceID, Terminals: []buffer.Terminal{{ID: f.original.TerminalID}}, Tabs: []buffer.Tab{}, Loans: []buffer.Loan{}}
	if _, err := callNative(ctx, f.registry, "buffer.save", core.BufferSave{Edits: []core.BufferEdit{{Buffer: doc}}}); err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(f.options.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// Equivalent controller history after repeated explicit restarts of one terminal.
	// Every historical payload has the validated shape required by terminalIntents.
	for n := 0; n < 600; n++ {
		id := fmt.Sprintf("history-%d", n)
		intent := map[string]any{"version": 1, "epoch": f.original.HostEpoch, "operation": "restart", "launch": terminal.Launch{RequestID: id, TerminalID: f.original.TerminalID, Generation: int64(n + 2), Definition: f.definition}, "complete": true, "info": terminal.Info{RequestID: id, TerminalID: f.original.TerminalID, WorkspaceID: f.workspaceID, HostEpoch: f.original.HostEpoch, Generation: int64(n + 2), State: "exited"}}
		if _, err = s.PutDocument(ctx, "native-terminal-intent-v1", id, intent, 0); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.RemoveAll(f.tree); err != nil {
		t.Fatal(err)
	}
	value, err := callNative(ctx, f.registry, "buffer.close", core.BufferClose{WorkspaceID: f.workspaceID, ExpectedRevision: 1})
	if err != nil {
		t.Fatal("could not close removed buffer with large history", err)
	}
	if len(value.(core.Buffers).Buffers) != 0 {
		t.Fatal("closed buffer is still saved")
	}
	history, err := s.Documents(ctx, "native-terminal-intent-v1")
	if err != nil || len(history) != 0 {
		t.Fatal("close left historical controller intents", len(history), err)
	}
	hello, err := terminal.Call(ctx, filepath.Join(f.options.StateDir, "native-host"), terminal.Request{Op: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hello.Status.Terminals) != 0 {
		t.Fatal("closed buffer retained a host slot")
	}
}
