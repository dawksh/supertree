package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/command"
	"github.com/dawksh/supertree/internal/store"
	"github.com/dawksh/supertree/internal/terminal"
)

type TerminalRetireArgs struct {
	WorkspaceID      string          `json:"workspace_id"`
	ExpectedRevision int64           `json:"expected_revision"`
	Target           terminal.Target `json:"target"`
}

const retirementKind = "native-terminal-retirement-v1"

type retirementIntent struct {
	Version int                `json:"version"`
	Phase   string             `json:"phase"`
	Args    TerminalRetireArgs `json:"args"`
}

func (i retirementIntent) valid() bool {
	return i.Version == 1 && i.Phase == "intent" && i.Args.ExpectedRevision > 0 && len(i.Args.WorkspaceID) > 0 && len(i.Args.WorkspaceID) <= 128 && len(i.Args.Target.TerminalID) > 0 && len(i.Args.Target.TerminalID) <= 128 && i.Args.Target.Generation > 0
}

func (c *Core) reconcileRetirements(ctx context.Context) error {
	docs, err := c.store.PendingDocuments(ctx, retirementKind)
	if err != nil {
		return err
	}
	for _, d := range docs {
		var intent retirementIntent
		if json.Unmarshal(d.Data, &intent) != nil || !intent.valid() {
			return fmt.Errorf("invalid pending terminal retirement")
		}
		if _, err = c.applyRetirement(ctx, d.ID, d.Revision, intent); err != nil {
			return err
		}
	}
	return nil
}

// Retirement is an explicit metadata operation, never an implicit stop. The
// exact generation must be owned, unplaced and unloaned; the host independently
// verifies its session is empty before releasing its screen/reservation.
func (c *Core) retireTerminal(ctx context.Context, a TerminalRetireArgs) (Buffers, error) {
	c.refresh.Lock()
	defer c.refresh.Unlock()
	fail := func(code, message string) (Buffers, error) {
		return Buffers{}, &command.Error{Code: code, Message: message}
	}
	if a.WorkspaceID == "" || a.ExpectedRevision < 1 || a.Target.TerminalID == "" || a.Target.Generation < 1 {
		return fail("invalid_arguments", "retirement needs owner, exact generation and buffer revision")
	}
	if _, err := c.workspace(a.WorkspaceID); err != nil {
		return Buffers{}, err
	}
	if err := c.checkNativeReservations(ctx, []string{a.WorkspaceID}, ""); err != nil {
		return Buffers{}, err
	}
	saved, err := c.loadBuffers(ctx)
	if err != nil {
		return Buffers{}, err
	}
	docs := []buffer.Document{}
	var selected *SavedBuffer
	for i := range saved {
		docs = append(docs, saved[i].Buffer)
		if saved[i].Buffer.WorkspaceID == a.WorkspaceID {
			selected = &saved[i]
		}
	}
	if err = buffer.ValidateSet(docs); err != nil {
		return Buffers{}, err
	}
	if selected == nil || selected.Revision != a.ExpectedRevision {
		return fail("conflict", "buffer changed; inspect it before retiring")
	}
	if !slices.ContainsFunc(selected.Buffer.Terminals, func(t buffer.Terminal) bool { return t.ID == a.Target.TerminalID }) {
		return fail("not_found", "terminal is not owned by this buffer")
	}
	for _, doc := range docs {
		for _, tab := range doc.Tabs {
			for _, node := range tab.Nodes {
				if node.TerminalID == a.Target.TerminalID {
					return fail("conflict", "hide or return every placement before retiring this terminal")
				}
			}
		}
	}
	hello, err := terminal.Call(ctx, c.terminalDir(), terminal.Request{Op: "hello"})
	if err != nil {
		return Buffers{}, err
	}
	if err = terminal.RequireCapabilities(*hello.Status, "terminal-retire-replay-v1"); err != nil {
		return Buffers{}, err
	}
	for _, info := range hello.Status.Terminals {
		if info.TerminalID == a.Target.TerminalID && (info.WorkspaceID != a.WorkspaceID || info.Generation != a.Target.Generation) {
			return fail("conflict", "terminal owner or generation changed")
		}
	}
	// A lost retirement reply can leave the old buffer reference. The host's
	// durable tombstone makes this exact-generation retry safe.
	id := fmt.Sprintf("retire_%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%d", a.WorkspaceID, a.Target.TerminalID, a.Target.Generation))))
	intent := retirementIntent{Version: 1, Phase: "intent", Args: a}
	d, exists, err := c.store.Document(ctx, retirementKind, id)
	if err != nil {
		return Buffers{}, err
	}
	revision := d.Revision
	if !exists {
		revision, err = c.store.PutDocument(ctx, retirementKind, id, intent, 0)
		if err != nil {
			return Buffers{}, err
		}
	}
	return c.applyRetirement(ctx, id, revision, intent)
}

func (c *Core) applyRetirement(ctx context.Context, id string, revision int64, intent retirementIntent) (Buffers, error) {
	a := intent.Args
	saved, err := c.loadBuffers(ctx)
	if err != nil {
		return Buffers{}, err
	}
	var selected *SavedBuffer
	for i := range saved {
		if saved[i].Buffer.WorkspaceID == a.WorkspaceID {
			selected = &saved[i]
		}
		for _, tab := range saved[i].Buffer.Tabs {
			for _, node := range tab.Nodes {
				if node.TerminalID == a.Target.TerminalID {
					return Buffers{}, &command.Error{Code: "conflict", Message: "pending retirement must remain hidden; hide/return its placement before retrying"}
				}
			}
		}
	}
	if selected == nil {
		return Buffers{}, &command.Error{Code: "conflict", Message: "retirement owner buffer is unavailable"}
	}
	hello, err := terminal.Call(ctx, c.terminalDir(), terminal.Request{Op: "hello"})
	if err != nil {
		return Buffers{}, err
	}
	if _, err = terminal.Call(ctx, c.terminalDir(), terminal.Request{Op: "retire", Epoch: hello.Status.Epoch, Target: &a.Target}); err != nil {
		if coded, ok := err.(*command.Error); ok && (coded.Code == "conflict" || coded.Code == "stale_generation" || coded.Code == "not_found" || coded.Code == "invalid_arguments" || coded.Code == "protocol_mismatch") {
			// A definite pre-effect refusal needs no recovery reservation.
			if e := c.store.DeleteDocuments(ctx, []store.DocumentUpdate{{Kind: retirementKind, ID: id, ExpectedRevision: revision}}); e != nil {
				return Buffers{}, e
			}
		}
		return Buffers{}, err
	}
	selected.Buffer.Terminals = slices.DeleteFunc(selected.Buffer.Terminals, func(t buffer.Terminal) bool { return t.ID == a.Target.TerminalID })
	// Ordinary layout edits cannot delete ownership. Explicit retirement can,
	// after full placement/loan validation and a durable stopped-host tombstone.
	intent.Phase = "complete"
	if _, err = c.store.PutDocuments(ctx, []store.DocumentUpdate{{Kind: nativeBufferKind, ID: a.WorkspaceID, Value: selected.Buffer, ExpectedRevision: selected.Revision}, {Kind: retirementKind, ID: id, Value: intent, ExpectedRevision: revision}}); err != nil {
		return Buffers{}, err
	}
	c.bufferChanged(ctx, []string{a.WorkspaceID})
	return c.inspectBuffers(ctx, "")
}
