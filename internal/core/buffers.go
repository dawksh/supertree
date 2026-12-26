package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/command"
	"github.com/dawksh/supertree/internal/store"
	"github.com/dawksh/supertree/internal/terminal"
)

const nativeBufferKind = "native-buffer-v1"
const nativeOpenKind = "native-open-v1"

type OpenTab struct {
	Name       string              `json:"name"`
	Definition terminal.Definition `json:"definition"`
}

// BufferOpen starts a workspace's first tabs once. Later calls return the saved
// buffer; the first call's definitions are kept so a retry cannot change them.
type BufferOpen struct {
	WorkspaceID string    `json:"workspace_id"`
	Tabs        []OpenTab `json:"tabs"`
}

type openIntent struct {
	Version int       `json:"version"`
	Tabs    []OpenTab `json:"tabs"`
	// Nonce separates request IDs when a removed worktree's path is reused.
	Nonce string `json:"nonce,omitempty"`
}

func (i openIntent) request(name string) string {
	if i.Nonce == "" {
		return "open:" + name
	}
	return "open:" + i.Nonce + ":" + name
}

type BufferReference struct {
	WorkspaceID string `json:"workspace_id"`
	State       string `json:"state"`
}

type SavedBuffer struct {
	Revision   int64             `json:"revision"`
	Buffer     buffer.Document   `json:"buffer"`
	References []BufferReference `json:"references"`
}

type Buffers struct {
	Buffers []SavedBuffer `json:"buffers"`
}

type BufferEdit struct {
	ExpectedRevision int64           `json:"expected_revision"`
	Buffer           buffer.Document `json:"buffer"`
}

type BufferSave struct {
	Edits []BufferEdit `json:"edits"`
}

type BufferChange struct {
	WorkspaceID      string        `json:"workspace_id"`
	ExpectedRevision int64         `json:"expected_revision"`
	Change           buffer.Change `json:"change"`
}

func (c *Core) registerBuffers(r *command.Registry) error {
	if err := command.Register(r, command.Definition{Name: "buffer.inspect", Version: 1, Description: "Inspect saved native tabs and terminal placements; missing workspaces remain explicit.", Effects: []string{"read"}, Repeatable: true}, func(ctx context.Context, args InspectArgs) (Buffers, error) {
		c.refresh.Lock()
		defer c.refresh.Unlock()
		return c.inspectBuffers(ctx, args.WorkspaceID)
	}); err != nil {
		return err
	}
	if err := command.Register(r, command.Definition{Name: "buffer.save", Version: 1, Description: "Atomically save revision-checked native arrangements; never launch or resize a terminal.", Effects: []string{"buffer.save"}}, c.saveBuffers); err != nil {
		return err
	}
	if err := command.Register(r, command.Definition{Name: "buffer.open", Version: 1, Description: "Start a workspace's configured tabs once and save them as its buffer; an existing buffer is returned without launching anything.", Effects: []string{"terminal.launch", "buffer.save"}, SensitiveArguments: []string{"tabs"}}, c.openBuffer); err != nil {
		return err
	}
	if err := command.Register(r, command.Definition{Name: "buffer.close", Version: 1, Description: "Forget the saved native buffer of a removed worktree once none of its programs run and no loan involves it.", Effects: []string{"buffer.save"}}, c.closeBuffer); err != nil {
		return err
	}
	return command.Register(r, command.Definition{Name: "buffer.edit", Version: 1, Description: "Revision-check a native tab placement, hide, move, split resize or reversal; preserve terminal lifetime and client focus.", Effects: []string{"buffer.save"}}, c.editBuffer)
}

type BufferClose struct {
	WorkspaceID      string `json:"workspace_id"`
	ExpectedRevision int64  `json:"expected_revision"`
}

// closeBuffer only forgets layout metadata. It never stops a program, and it
// refuses while the worktree still exists so removal stays with the Git guards.
func (c *Core) closeBuffer(ctx context.Context, args BufferClose) (Buffers, error) {
	c.refresh.Lock()
	defer c.refresh.Unlock()
	if args.WorkspaceID == "" || args.ExpectedRevision < 1 {
		return Buffers{}, &command.Error{Code: "invalid_arguments", Message: "buffer close requires a workspace and its current revision"}
	}
	if err := c.refreshState(ctx, c.options.Directory, command.Caller(ctx)); err != nil {
		return Buffers{}, err
	}
	w, err := c.workspace(args.WorkspaceID)
	if err != nil {
		return Buffers{}, err
	}
	if w.State == "available" {
		return Buffers{}, &command.Error{Code: "invalid_state", Message: "worktree still exists; remove it before closing its buffer"}
	}
	// Failed Git probes and permission errors can leave an existing checkout
	// unavailable. Only a confirmed missing path permits retiring its programs.
	if w.State != "missing" {
		return Buffers{}, &command.Error{Code: "workspace_unavailable", Message: "cannot verify worktree removal; saved layout kept"}
	}
	saved, err := c.loadBuffers(ctx)
	if err != nil {
		return Buffers{}, err
	}
	var target *SavedBuffer
	for i := range saved {
		for _, loan := range saved[i].Buffer.Loans {
			if loan.Source.WorkspaceID == args.WorkspaceID || loan.Destination.WorkspaceID == args.WorkspaceID {
				return Buffers{}, &command.Error{Code: "loan_active", Message: "return borrowed terminals before closing this buffer"}
			}
		}
		if saved[i].Buffer.WorkspaceID == args.WorkspaceID {
			target = &saved[i]
		}
	}
	if target == nil {
		return Buffers{}, &command.Error{Code: "not_found", Message: "native buffer is not saved"}
	}
	if target.Revision != args.ExpectedRevision {
		return Buffers{}, &command.Error{Code: "conflict", Message: "buffer revision changed; inspect before closing"}
	}
	response, err := terminal.Call(ctx, c.terminalDir(), terminal.Request{Op: "hello"})
	if err != nil {
		return Buffers{}, err
	}
	active, err := terminal.Active(ctx, c.terminalDir())
	if err != nil {
		return Buffers{}, err
	}
	for _, info := range active {
		if info.WorkspaceID == args.WorkspaceID {
			return Buffers{}, &command.Error{Code: "programs_running", Message: "stop this worktree's programs before closing its buffer"}
		}
	}
	if err := c.checkNativeReservations(ctx, []string{args.WorkspaceID}, ""); err != nil {
		return Buffers{}, err
	}
	// Retire the host's stopped terminals first so a removed worktree frees its
	// slots. If this fails midway, the saved buffer and intents remain and the
	// close can be retried; deleting intents first could leave unfreeable slots.
	retired := map[string]bool{}
	if slices.Contains(response.Status.Capabilities, "terminal-retire-v1") {
		for _, info := range response.Status.Terminals {
			if info.WorkspaceID != args.WorkspaceID {
				continue
			}
			target := terminal.Target{TerminalID: info.TerminalID, Generation: info.Generation}
			if _, err := terminal.Call(ctx, c.terminalDir(), terminal.Request{Op: "retire", Epoch: response.Status.Epoch, Target: &target}); err != nil {
				return Buffers{}, err
			}
			retired[info.TerminalID] = true
		}
	}
	deletes := []store.DocumentUpdate{
		{Kind: nativeBufferKind, ID: args.WorkspaceID, ExpectedRevision: args.ExpectedRevision},
		{Kind: managedBufferKind, ID: args.WorkspaceID},
		{Kind: nativeOpenKind, ID: args.WorkspaceID},
	}
	intents, _, err := c.terminalIntents(ctx)
	if err != nil {
		return Buffers{}, err
	}
	for id, intent := range intents {
		if intent.Launch.Definition.WorkspaceID == args.WorkspaceID && (retired[intent.Launch.TerminalID] || !slices.ContainsFunc(response.Status.Terminals, func(i terminal.Info) bool { return i.TerminalID == intent.Launch.TerminalID })) {
			deletes = append(deletes, store.DocumentUpdate{Kind: terminalIntentKind, ID: id})
		}
	}
	recipeIDs := map[string]bool{}
	for _, owned := range target.Buffer.Terminals {
		recipeIDs[owned.ID] = true
	}
	for id := range retired {
		recipeIDs[id] = true
	}
	for id := range recipeIDs {
		deletes = append(deletes, store.DocumentUpdate{Kind: terminalRecipeKind, ID: id})
	}
	// One transaction covers the buffer, bounded launch intents and recipe IDs.
	// A failed/cancelled cleanup leaves its revision available for a retry.
	if err := c.store.DeleteDocuments(ctx, deletes); err != nil {
		return Buffers{}, err
	}
	// The refresh lock covers the read and the deletion. No other layout
	// changed, so rebuild references from the remaining decoded documents.
	remaining := slices.DeleteFunc(saved, func(b SavedBuffer) bool { return b.Buffer.WorkspaceID == args.WorkspaceID })
	return c.inspectSavedBuffers(remaining, ""), nil
}

func (c *Core) editBuffer(ctx context.Context, args BufferChange) (Buffers, error) {
	c.refresh.Lock()
	defer c.refresh.Unlock()
	if args.WorkspaceID == "" || args.ExpectedRevision < 1 {
		return Buffers{}, &command.Error{Code: "invalid_arguments", Message: "buffer edit requires a workspace and an existing positive revision"}
	}
	if _, err := c.workspace(args.WorkspaceID); err != nil {
		return Buffers{}, err
	}
	saved, err := c.loadBuffers(ctx)
	if err != nil {
		return Buffers{}, err
	}
	for _, current := range saved {
		if current.Buffer.WorkspaceID != args.WorkspaceID {
			continue
		}
		if current.Revision != args.ExpectedRevision {
			return Buffers{}, &command.Error{Code: "conflict", Message: "buffer revision changed; inspect before retrying the edit"}
		}
		next, err := buffer.Edit(current.Buffer, args.Change)
		if err != nil {
			return Buffers{}, &command.Error{Code: "invalid_arguments", Message: err.Error()}
		}
		return c.saveBuffersLocked(ctx, BufferSave{Edits: []BufferEdit{{ExpectedRevision: args.ExpectedRevision, Buffer: next}}})
	}
	return Buffers{}, &command.Error{Code: "not_found", Message: "native buffer is not saved; configure its tabs before editing"}
}

func (c *Core) openBuffer(ctx context.Context, args BufferOpen) (Buffers, error) {
	c.refresh.Lock()
	defer c.refresh.Unlock()
	if args.WorkspaceID == "" || len(args.Tabs) == 0 || len(args.Tabs) > buffer.MaxTabs {
		return Buffers{}, &command.Error{Code: "invalid_arguments", Message: "buffer open requires a workspace and 1 through 32 tabs"}
	}
	if _, err := c.workspace(args.WorkspaceID); err != nil {
		return Buffers{}, err
	}
	saved, err := c.loadBuffers(ctx)
	if err != nil {
		return Buffers{}, err
	}
	if slices.ContainsFunc(saved, func(s SavedBuffer) bool { return s.Buffer.WorkspaceID == args.WorkspaceID }) {
		return c.inspectSavedBuffers(saved, args.WorkspaceID), nil
	}
	if err := c.checkNativeReservations(ctx, []string{args.WorkspaceID}, ""); err != nil {
		return Buffers{}, err
	}
	intent, revision, err := c.openIntent(ctx, args)
	if err != nil {
		return Buffers{}, err
	}
	doc := buffer.Document{Version: buffer.Version, WorkspaceID: args.WorkspaceID, Terminals: []buffer.Terminal{}, Tabs: []buffer.Tab{}, Loans: []buffer.Loan{}}
	var failed []string
	var firstErr error
	for i, tab := range intent.Tabs {
		id := intentID(args.WorkspaceID, intent.request(tab.Name))
		launch := terminal.Launch{RequestID: id, TerminalID: "term_" + strings.TrimPrefix(id, "launch_"), Generation: 1, Definition: tab.Definition}
		if _, err := c.ensureTerminal(ctx, id, launch, "ensure", ""); err != nil {
			// The host refuses admission before it records a request, so this
			// intent never ran. Left behind, it would report the tab as lost
			// once the host restarts with room for it.
			var coded *command.Error
			if errors.As(err, &coded) && (coded.Code == "resource_limit" || coded.Code == "host_draining") {
				if deleteErr := c.store.DeleteDocuments(ctx, []store.DocumentUpdate{{Kind: terminalIntentKind, ID: id}}); deleteErr != nil {
					err = fmt.Errorf("%w; refused launch was not cleared: %v", err, deleteErr)
				}
			}
			failed = append(failed, tab.Name+": "+err.Error())
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		pane := fmt.Sprintf("pane_open_%d", i)
		doc.Terminals = append(doc.Terminals, buffer.Terminal{ID: launch.TerminalID})
		doc.Tabs = append(doc.Tabs, buffer.Tab{ID: fmt.Sprintf("tab_open_%d", i), Name: tab.Name, Root: pane, Nodes: []buffer.Node{{ID: pane, Kind: "pane", TerminalID: launch.TerminalID}}})
	}
	// With nothing started, keep the intent so a retry reuses its definitions.
	// Once anything runs, save what started: running programs must always have
	// a buffer that can be opened, stopped and removed.
	if len(doc.Tabs) == 0 {
		return Buffers{}, firstErr
	}
	updates := []store.DocumentUpdate{{Kind: nativeOpenKind, ID: args.WorkspaceID, Value: openIntent{Version: 1}, ExpectedRevision: revision}}
	for i, t := range doc.Tabs {
		updates = append(updates, store.DocumentUpdate{Kind: terminalRecipeKind, ID: doc.Terminals[i].ID, Value: terminalRecipe{Recipe: t.Name}})
	}
	result, err := c.saveBuffersWith(ctx, BufferSave{Edits: []BufferEdit{{Buffer: doc}}}, updates)
	if err != nil {
		return Buffers{}, err
	}
	if len(failed) > 0 {
		return Buffers{}, &command.Error{Code: PartialOpen, Message: fmt.Sprintf("opened %d of %d tabs; not started: %s", len(doc.Tabs), len(intent.Tabs), strings.Join(failed, "; "))}
	}
	// saveBuffersWith already inspected the committed buffers and references.
	result.Buffers = slices.DeleteFunc(result.Buffers, func(b SavedBuffer) bool { return b.Buffer.WorkspaceID != args.WorkspaceID })
	return result, nil
}

// PartialOpen reports a saved buffer that is missing tabs which failed to start.
const PartialOpen = "partial_open"

// openIntent records the tabs before any launch. A pending intent from an
// interrupted open wins over new arguments, whose environment may differ.
func (c *Core) openIntent(ctx context.Context, args BufferOpen) (openIntent, int64, error) {
	doc, exists, err := c.store.Document(ctx, nativeOpenKind, args.WorkspaceID)
	if err != nil {
		return openIntent{}, 0, err
	}
	if exists {
		var intent openIntent
		if json.Unmarshal(doc.Data, &intent) != nil || intent.Version != 1 || len(intent.Tabs) == 0 {
			return openIntent{}, 0, &command.Error{Code: "invalid_state", Message: "native open was already completed for this workspace; its buffer is missing"}
		}
		return intent, doc.Revision, nil
	}
	// Share registration only for preflight. ensureTerminal rechecks the
	// owning checkout and cwd separately for each possible spawn.
	w, err := c.launchWorkspace(ctx, args.WorkspaceID)
	if err != nil {
		return openIntent{}, 0, err
	}
	names := map[string]bool{}
	for _, tab := range args.Tabs {
		if tab.Name == "" || len(tab.Name) > 64 || names[tab.Name] || tab.Definition.WorkspaceID != args.WorkspaceID {
			return openIntent{}, 0, &command.Error{Code: "invalid_arguments", Message: "open tabs need distinct bounded names and definitions for this workspace"}
		}
		if err := tab.Definition.Validate(); err != nil {
			return openIntent{}, 0, err
		}
		if err := validateTerminalCWD(w, tab.Definition.Directory); err != nil {
			return openIntent{}, 0, err
		}
		names[tab.Name] = true
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return openIntent{}, 0, err
	}
	intent := openIntent{Version: 1, Tabs: args.Tabs, Nonce: hex.EncodeToString(nonce[:])}
	revision, err := c.store.PutDocument(ctx, nativeOpenKind, args.WorkspaceID, intent, 0)
	return intent, revision, err
}

func (c *Core) loadBuffers(ctx context.Context) ([]SavedBuffer, error) {
	docs, err := c.store.Documents(ctx, nativeBufferKind)
	if err != nil {
		return nil, err
	}
	result := make([]SavedBuffer, 0, len(docs))
	for _, doc := range docs {
		value, err := buffer.Decode(doc.Data)
		if err != nil {
			return nil, fmt.Errorf("invalid persisted native buffer %s: %w", doc.ID, err)
		}
		if value.WorkspaceID != doc.ID || doc.Revision < 1 {
			return nil, fmt.Errorf("native buffer identity or revision mismatch")
		}
		result = append(result, SavedBuffer{Revision: doc.Revision, Buffer: value})
	}
	return result, nil
}

// inspectBuffers runs with refresh held, matching compound saves. Reference
// states describe workspace availability, not the existence of a live PTY.
func (c *Core) inspectBuffers(ctx context.Context, id string) (Buffers, error) {
	if id != "" {
		if _, err := c.workspace(id); err != nil {
			return Buffers{}, err
		}
	}
	saved, err := c.loadBuffers(ctx)
	if err != nil {
		return Buffers{}, err
	}
	return c.inspectSavedBuffers(saved, id), nil
}

// Callers hold refresh, so a native session can reuse the documents it already
// decoded and validated while reconciling placements.
func (c *Core) inspectSavedBuffers(saved []SavedBuffer, id string) Buffers {
	states := map[string]string{}
	c.mu.Lock()
	for _, w := range c.observed {
		states[w.ID] = w.State
	}
	c.mu.Unlock()
	owners := map[string]string{}
	for _, doc := range saved {
		for _, terminal := range doc.Buffer.Terminals {
			owners[terminal.ID] = doc.Buffer.WorkspaceID
		}
	}
	result := Buffers{Buffers: []SavedBuffer{}}
	for _, doc := range saved {
		if id != "" && doc.Buffer.WorkspaceID != id {
			continue
		}
		refs := map[string]bool{doc.Buffer.WorkspaceID: true}
		for _, loan := range doc.Buffer.Loans {
			refs[loan.Source.WorkspaceID], refs[loan.Destination.WorkspaceID] = true, true
		}
		for _, tab := range doc.Buffer.Tabs {
			for _, node := range tab.Nodes {
				if owner := owners[node.TerminalID]; owner != "" {
					refs[owner] = true
				}
			}
		}
		doc.References = []BufferReference{}
		for workspaceID := range refs {
			state := states[workspaceID]
			if state == "" {
				state = "unknown"
			}
			doc.References = append(doc.References, BufferReference{workspaceID, state})
		}
		sort.Slice(doc.References, func(i, j int) bool { return doc.References[i].WorkspaceID < doc.References[j].WorkspaceID })
		result.Buffers = append(result.Buffers, doc)
	}
	if id != "" && len(result.Buffers) == 0 {
		result.Buffers = append(result.Buffers, SavedBuffer{Buffer: buffer.Document{Version: buffer.Version, WorkspaceID: id, Terminals: []buffer.Terminal{}, Tabs: []buffer.Tab{}, Loans: []buffer.Loan{}}, References: []BufferReference{{id, states[id]}}})
	}
	return result
}

func (c *Core) saveBuffers(ctx context.Context, args BufferSave) (Buffers, error) {
	c.refresh.Lock()
	defer c.refresh.Unlock()
	return c.saveBuffersLocked(ctx, args)
}

func (c *Core) saveBuffersLocked(ctx context.Context, args BufferSave) (Buffers, error) {
	ids := []string{}
	for _, e := range args.Edits {
		ids = append(ids, e.Buffer.WorkspaceID)
	}
	if err := c.checkNativeReservations(ctx, ids, ""); err != nil {
		return Buffers{}, err
	}
	if c.native {
		if err := c.checkManagedBuffers(ctx, ids); err != nil {
			return Buffers{}, err
		}
	}
	return c.saveBuffersWith(ctx, args, nil)
}

func (c *Core) saveBuffersWith(ctx context.Context, args BufferSave, extra []store.DocumentUpdate) (Buffers, error) {
	invalid := func(message string) (Buffers, error) {
		return Buffers{}, &command.Error{Code: "invalid_arguments", Message: message}
	}
	if len(args.Edits) == 0 || len(args.Edits) > 64 {
		return invalid("buffer save requires 1 through 64 edits")
	}
	saved, err := c.loadBuffers(ctx)
	if err != nil {
		return Buffers{}, err
	}
	candidate := map[string]buffer.Document{}
	owners := map[string]string{}
	for _, doc := range saved {
		candidate[doc.Buffer.WorkspaceID] = doc.Buffer
		for _, terminal := range doc.Buffer.Terminals {
			owners[terminal.ID] = doc.Buffer.WorkspaceID
		}
	}
	updates := make([]store.DocumentUpdate, 0, len(args.Edits))
	ids := []string{}
	for _, edit := range args.Edits {
		doc := edit.Buffer
		if slices.Contains(ids, doc.WorkspaceID) {
			return invalid("duplicate workspace edit")
		}
		if _, err := c.workspace(doc.WorkspaceID); err != nil {
			return Buffers{}, err
		}
		if err := buffer.Validate(doc); err != nil {
			return invalid(err.Error())
		}
		candidate[doc.WorkspaceID] = doc
		ids = append(ids, doc.WorkspaceID)
		updates = append(updates, store.DocumentUpdate{Kind: nativeBufferKind, ID: doc.WorkspaceID, Value: doc, ExpectedRevision: edit.ExpectedRevision})
	}
	documents := make([]buffer.Document, 0, len(candidate))
	newOwners := map[string]string{}
	for _, doc := range candidate {
		documents = append(documents, doc)
		for _, terminal := range doc.Terminals {
			newOwners[terminal.ID] = doc.WorkspaceID
		}
	}
	for id, owner := range owners {
		if newOwners[id] != owner {
			return invalid("terminal ownership cannot be removed or transferred by a layout edit")
		}
	}
	if err := buffer.ValidateSet(documents); err != nil {
		return invalid(err.Error())
	}
	if _, err := c.store.PutDocuments(ctx, append(updates, extra...)); err != nil {
		return Buffers{}, err
	}
	c.bufferChanged(ctx, ids)
	return c.inspectBuffers(ctx, "")
}

func (c *Core) bufferChanged(ctx context.Context, ids []string) {
	c.mu.Lock()
	c.state.Sequence++
	c.state.CapturedAt = time.Now().UTC().Format(time.RFC3339Nano)
	origin := command.Caller(ctx)
	if origin.Actor == "" {
		origin.Actor = "system"
	}
	slices.Sort(ids)
	c.publish(Event{SchemaVersion: command.SchemaVersion, Epoch: c.state.Epoch, Sequence: c.state.Sequence, Type: "buffer.changed", CapturedAt: c.state.CapturedAt, WorkspaceIDs: ids, Actor: origin.Actor, RequestID: origin.RequestID})
	c.mu.Unlock()
}
