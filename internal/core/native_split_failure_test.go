package core_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/command"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/store"
	"github.com/dawksh/supertree/internal/terminal"
)

func TestCommittedSplitAdmissionFailureRemovesOnlyUnstartedIdentity(t *testing.T) {
	for _, mode := range []string{"missing-cwd", "host-quota", "rollback-write-failure"} {
		t.Run(mode, func(t *testing.T) {
			f := stoppedNativeTerminal(t)
			ctx := context.Background()
			dir := filepath.Join(f.options.StateDir, "native-host")
			original := buffer.Document{Version: 1, WorkspaceID: f.workspaceID,
				Terminals: []buffer.Terminal{{ID: f.original.TerminalID}}, Loans: []buffer.Loan{},
				Tabs: []buffer.Tab{{ID: "shell", Name: "Shell", Root: "original", Nodes: []buffer.Node{{ID: "original", Kind: "pane", TerminalID: f.original.TerminalID}}}}}
			if _, err := callNative(ctx, f.registry, "buffer.save", core.BufferSave{Edits: []core.BufferEdit{{Buffer: original}}}); err != nil {
				t.Fatal(err)
			}
			if _, err := callNative(ctx, f.registry, "native.session", struct{}{}); err != nil {
				t.Fatal(err)
			}
			definition := f.definition
			definition.Args = []string{"-c", "printf started >> split-starts; exec sleep 60"}
			args := core.PaneArgs{RequestID: "interrupted-split", WorkspaceID: f.workspaceID,
				ExpectedRevisions: map[string]int64{f.workspaceID: 1}, Definition: &definition,
				Change: buffer.Change{TabID: "shell", TargetPaneID: "original", Axis: "columns", Ratio: 50}}
			raw, _ := json.Marshal(struct {
				Kind string
				Args core.PaneArgs
			}{"pane.split", args})
			fingerprint := fmt.Sprintf("%x", sha256.Sum256(raw))
			id := "placement_" + fmt.Sprintf("%x", sha256.Sum256([]byte(args.RequestID)))[:32]
			tid := "term_" + id[10:]
			candidate := original
			candidate.Terminals = append(slices.Clone(candidate.Terminals), buffer.Terminal{ID: tid})
			change := args.Change
			change.Operation, change.TerminalID, change.PaneID, change.SplitID = "place", tid, "new-pane", "new-split"
			candidate, err := buffer.Edit(candidate, change)
			if err != nil {
				t.Fatal(err)
			}
			before := terminal.Binding{TerminalID: tid, Version: 1}
			after := before
			after.Version, after.Location = 2, buffer.Location{WorkspaceID: f.workspaceID, TabID: "shell", PaneID: "new-pane"}
			placement := terminal.Placement{OperationID: id, Before: []terminal.Binding{before}, After: []terminal.Binding{after}}
			callHost := func(request terminal.Request) terminal.Response {
				t.Helper()
				request.Epoch = f.original.HostEpoch
				response, err := terminal.Call(ctx, dir, request)
				if err != nil {
					t.Fatal(err)
				}
				return response
			}
			// Model the real commit/finish boundary before the new launch is
			// dispatched. The same host and the original terminal survive.
			callHost(terminal.Request{Op: "placement", Placement: &terminal.Placement{OperationID: id, After: []terminal.Binding{before}}})
			callHost(terminal.Request{Op: "placement.prepare", Placement: &placement})
			launch := terminal.Launch{RequestID: id, TerminalID: tid, Generation: 1, Definition: definition}
			op := map[string]any{"kind": "pane.split", "fingerprint": fingerprint, "epoch": f.original.HostEpoch, "phase": "committed",
				"edits": []core.BufferEdit{{ExpectedRevision: 1, Buffer: candidate}}, "placement": placement, "launch": launch}
			s, err := store.Open(f.options.StateDir)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if _, err := s.PutDocuments(ctx, []store.DocumentUpdate{{Kind: "native-buffer-v1", ID: f.workspaceID, Value: candidate, ExpectedRevision: 1}, {Kind: "native-placement-operation-v1", ID: id, Value: op}}); err != nil {
				t.Fatal(err)
			}
			callHost(terminal.Request{Op: "placement.finish", Placement: &placement})
			// Consume the final capacity after metadata commit, or remove the
			// validated cwd before the restarted controller reaches dispatch.
			wantCode := "invalid_arguments"
			if mode == "host-quota" {
				wantCode = "resource_limit"
				for n := 1; n < terminal.MaxTerminals; n++ {
					fill := terminal.Launch{RequestID: fmt.Sprintf("fill-%d", n), TerminalID: fmt.Sprintf("fill-%d", n), Generation: 1, Definition: f.definition}
					fill.Definition.Args = []string{"-c", "exit 0"}
					callHost(terminal.Request{Op: "ensure", Launch: &fill})
				}
			} else if err := os.RemoveAll(f.cwd); err != nil {
				t.Fatal(err)
			}
			c, err := core.OpenNative(ctx, f.options)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			r := nativeRegistry(t, c)
			if mode == "rollback-write-failure" {
				db, err := sql.Open("sqlite", filepath.Join(f.options.StateDir, "next", "state.db"))
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				if _, err := db.Exec(`CREATE TRIGGER fail_split_cleanup BEFORE UPDATE ON documents WHEN OLD.kind='native-buffer-v1' BEGIN SELECT RAISE(ABORT,'fixture cleanup failure'); END`); err != nil {
					t.Fatal(err)
				}
				if _, err := callNative(ctx, r, "native.session", struct{}{}); err == nil {
					t.Fatal("failed rollback unexpectedly succeeded")
				}
				saved, _, err := s.Document(ctx, "native-buffer-v1", f.workspaceID)
				pending, _, pendingErr := s.Document(ctx, "native-placement-operation-v1", id)
				var journal struct{ Phase string }
				_ = json.Unmarshal(pending.Data, &journal)
				if err != nil || pendingErr != nil || saved.Revision != 2 || journal.Phase != "committed" {
					t.Fatal("failed rollback partly committed", err, pendingErr)
				}
				if _, err := db.Exec("DROP TRIGGER fail_split_cleanup"); err != nil {
					t.Fatal(err)
				}
			}
			_, err = callNative(ctx, r, "native.session", struct{}{})
			if coded, ok := err.(*command.Error); !ok || coded.Code != wantCode {
				t.Fatalf("failure = %v; want %s", err, wantCode)
			}
			v, err := callNative(ctx, r, "native.session", struct{}{})
			if err != nil {
				t.Fatal(err)
			}
			state := v.(core.NativeSession)
			var saved core.SavedBuffer
			for _, b := range state.Buffers.Buffers {
				if b.Buffer.WorkspaceID == f.workspaceID {
					saved = b
				}
			}
			if saved.Revision != 3 || !reflect.DeepEqual(saved.Buffer, original) {
				t.Fatal("failed split did not restore only its new leaf/identity", saved)
			}
			for _, binding := range state.Bindings {
				if binding.TerminalID == tid {
					t.Fatal("failed split leaked its host binding")
				}
			}
			for _, info := range state.Host.Terminals {
				if info.TerminalID == tid || (info.TerminalID == f.original.TerminalID && (info.PID != f.original.PID || info.Generation != 1)) {
					t.Fatal("failure admitted a new program or replaced the original", info)
				}
			}
			if _, exists, err := s.Document(ctx, "native-terminal-intent-v1", id); err != nil || exists != (mode == "host-quota") {
				t.Fatal("dispatch replay guard was lost or fabricated", exists, err)
			}
			// Exact retries retain the original failed outcome even after the cwd
			// and capacity recover. A fresh request is the only way to start.
			if err := os.MkdirAll(f.cwd, 0700); err != nil {
				t.Fatal(err)
			}
			if mode == "host-quota" {
				target := terminal.Target{TerminalID: "fill-1", Generation: 1}
				callHost(terminal.Request{Op: "stop", Target: &target, Force: true})
				callHost(terminal.Request{Op: "retire", Target: &target})
			}
			for range 2 {
				if _, err := callNative(ctx, r, "pane.split", args); err == nil {
					t.Fatal("replayed split lost its failed outcome")
				} else if coded, ok := err.(*command.Error); !ok || coded.Code != wantCode {
					t.Fatal("replayed split changed outcome", err)
				}
			}
			if _, err := os.Stat(filepath.Join(f.cwd, "split-starts")); !os.IsNotExist(err) {
				t.Fatal("a failed request replay launched the program")
			}
			view, err := terminal.OpenView(ctx, dir, f.workspaceID)
			if err != nil {
				t.Fatal(err)
			}
			defer view.Close()
			args.RequestID, args.View, args.ExpectedRevisions[f.workspaceID] = "explicit-new-split", view.Claim.Token, saved.Revision
			if _, err := callNative(ctx, r, "pane.split", args); err != nil {
				t.Fatal("fresh explicit split failed", err)
			}
			deadline := time.Now().Add(3 * time.Second)
			for {
				data, _ := os.ReadFile(filepath.Join(f.cwd, "split-starts"))
				if string(data) == "started" {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("fresh explicit split did not start exactly once")
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}
