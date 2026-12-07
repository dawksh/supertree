package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"unicode"

	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/command"
	"github.com/dawksh/supertree/internal/store"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/workspace"
)

const placementOperationKind = "native-placement-operation-v1"
const managedBufferKind = "native-managed-buffer-v1"

type PaneArgs struct {
	RequestID         string               `json:"request_id"`
	WorkspaceID       string               `json:"workspace_id"`
	ExpectedRevisions map[string]int64     `json:"expected_revisions"`
	View              string               `json:"view,omitempty"`
	Change            buffer.Change        `json:"change"`
	Source            buffer.Location      `json:"source"`
	Destination       buffer.Location      `json:"destination"`
	LoanID            string               `json:"loan_id,omitempty"`
	Position          int                  `json:"position,omitempty"`
	Definition        *terminal.Definition `json:"definition,omitempty"`
	// Recipe names the config program a fresh split started, so a later
	// restart can offer that program's resume command.
	Recipe string `json:"recipe,omitempty"`
	// Target is required by pane.close, which stops this exact generation before
	// removing its placement. Other placement operations never stop programs.
	Target *terminal.Target `json:"target,omitempty"`
	Force  bool             `json:"force,omitempty"`
}
type placementOperation struct {
	Error        *command.Error     `json:"error,omitempty"`
	Kind         string             `json:"kind"`
	Fingerprint  string             `json:"fingerprint"`
	Epoch        string             `json:"epoch"`
	Phase        string             `json:"phase"`
	Edits        []BufferEdit       `json:"edits"`
	Placement    terminal.Placement `json:"placement"`
	Launch       *terminal.Launch   `json:"launch,omitempty"`
	Recipe       string             `json:"recipe,omitempty"`
	AgentGrantID string             `json:"agent_grant_id,omitempty"`
	Stop         *terminal.Target   `json:"stop,omitempty"`
	Force        bool               `json:"force,omitempty"`
}
type NativeProgram struct {
	TerminalID string `json:"terminal_id"`
	Label      string `json:"label"`
}

type NativeSession struct {
	Programs []NativeProgram `json:"programs,omitempty"`
	// Recipes maps terminal IDs to the config program that started them.
	Recipes    map[string]string     `json:"recipes,omitempty"`
	Workspaces []workspace.Workspace `json:"workspaces"`
	Writers    []string              `json:"writers"`
	Buffers    Buffers               `json:"buffers"`
	Host       terminal.Status       `json:"host"`
	Bindings   []terminal.Binding    `json:"bindings"`
	Activity   []WorkspaceActivity   `json:"activity,omitempty"`
}

func (c *Core) registerNativePanes(r *command.Registry) error {
	if err := command.Register(r, command.Definition{Name: "native.session", Version: 1, Description: "Reconcile native placements and inspect buffers without launching missing programs.", Effects: []string{"buffer.bind"}}, func(ctx context.Context, _ struct{}) (NativeSession, error) {
		c.refresh.Lock()
		defer c.refresh.Unlock()
		return c.nativeSession(ctx)
	}); err != nil {
		return err
	}
	for _, name := range []string{"pane.edit", "pane.close", "pane.split", "tab.reorder", "tab.merge", "terminal.borrow", "terminal.return"} {
		description := "Revision-checked native placement operation; preserves existing terminal identity and fences input before transfer."
		effects := []string{"buffer.save", "terminal.placement"}
		if name == "pane.close" {
			description = "Stop the specified terminal generation, then remove its pane; borrowed terminals return stopped to their source."
			effects = append(effects, "terminal.stop")
		}
		if err := command.Register(r, command.Definition{Name: name, Version: 1, Description: description, Effects: effects, SensitiveArguments: []string{"view", "definition.args", "definition.environment"}}, func(ctx context.Context, args PaneArgs) (Buffers, error) {
			c.refresh.Lock()
			defer c.refresh.Unlock()
			return c.paneOperation(ctx, name, args)
		}); err != nil {
			return err
		}
	}
	return nil
}
func (c *Core) placementOperations(ctx context.Context, ids ...string) (map[string]placementOperation, map[string]int64, error) {
	docs, err := c.store.PendingDocuments(ctx, placementOperationKind)
	if len(ids) > 0 {
		docs = nil
		for _, id := range ids {
			d, ok, e := c.store.Document(ctx, placementOperationKind, id)
			if e != nil {
				return nil, nil, e
			}
			if ok {
				docs = append(docs, d)
			}
		}
	}
	if err != nil {
		return nil, nil, err
	}
	ops := map[string]placementOperation{}
	revs := map[string]int64{}
	for _, d := range docs {
		var op placementOperation
		if json.Unmarshal(d.Data, &op) != nil || op.Fingerprint == "" || (op.Phase != "intent" && op.Phase != "committed" && op.Phase != "complete") {
			return nil, nil, fmt.Errorf("invalid native placement journal")
		}
		ops[d.ID] = op
		revs[d.ID] = d.Revision
	}
	return ops, revs, nil
}
func (c *Core) checkNativeReservations(ctx context.Context, ids []string, except string) error {
	retirements, err := c.store.PendingDocuments(ctx, retirementKind)
	if err != nil {
		return err
	}
	for _, d := range retirements {
		var intent retirementIntent
		if json.Unmarshal(d.Data, &intent) != nil || !intent.valid() {
			return fmt.Errorf("invalid pending terminal retirement")
		}
		if slices.Contains(ids, intent.Args.WorkspaceID) {
			return &command.Error{Code: "placement_pending", Message: "workspace has a pending retirement; inspect native.session to reconcile it"}
		}
	}
	ops, _, err := c.placementOperations(ctx)
	if err != nil {
		return err
	}
	for id, op := range ops {
		if id == except || op.Phase == "complete" {
			continue
		}
		for _, e := range op.Edits {
			if slices.Contains(ids, e.Buffer.WorkspaceID) {
				return &command.Error{Code: "placement_pending", Message: "buffer has a pending operation; reconcile native.session before editing"}
			}
		}
	}
	return nil
}
func (c *Core) checkManagedBuffers(ctx context.Context, ids []string) error {
	docs, err := c.store.Documents(ctx, managedBufferKind)
	if err != nil {
		return err
	}
	for _, d := range docs {
		if slices.Contains(ids, d.ID) {
			return &command.Error{Code: "managed_buffer", Message: "use pane.edit, pane.split or transfer commands for managed native buffers"}
		}
	}
	return nil
}
func nativeBindings(docs []SavedBuffer) []terminal.Binding {
	result := []terminal.Binding{}
	for _, d := range docs {
		for _, t := range d.Buffer.Terminals {
			b := terminal.Binding{TerminalID: t.ID, Version: 1}
			for _, other := range docs {
				for _, tab := range other.Buffer.Tabs {
					for _, n := range tab.Nodes {
						if n.TerminalID == t.ID && n.Kind == "pane" {
							b.Location = buffer.Location{WorkspaceID: other.Buffer.WorkspaceID, TabID: tab.ID, PaneID: n.ID}
						}
					}
				}
			}
			result = append(result, b)
		}
	}
	slices.SortFunc(result, func(a, b terminal.Binding) int {
		if a.TerminalID < b.TerminalID {
			return -1
		}
		if a.TerminalID > b.TerminalID {
			return 1
		}
		return 0
	})
	return result
}
func (c *Core) hostCall(ctx context.Context, epoch, op string, p *terminal.Placement) (terminal.Response, error) {
	return terminal.Call(ctx, c.terminalDir(), terminal.Request{Op: op, Epoch: epoch, Placement: p})
}
func (c *Core) nativeSession(ctx context.Context) (NativeSession, error) {
	if err := c.reconcileRetirements(ctx); err != nil {
		return NativeSession{}, err
	}
	response, err := terminal.Call(ctx, c.terminalDir(), terminal.Request{Op: "hello"})
	if err != nil {
		return NativeSession{}, err
	}
	if err = terminal.RequireCapabilities(*response.Status, "native-placement-v1", "native-view-v1", "screen-stream-v1", "single-writer-input-v1"); err != nil {
		return NativeSession{}, err
	}
	ops, revs, err := c.placementOperations(ctx)
	if err != nil {
		return NativeSession{}, err
	}
	ids := make([]string, 0, len(ops))
	for id := range ops {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if ops[id].Phase != "complete" {
			// A launch refusal or uncertain agent receipt is scoped to its
			// request. Existing human buffers must remain usable.
			if _, err = c.applyPlacement(ctx, id, ops[id], revs[id], response.Status.Epoch); err != nil && ops[id].Kind != agentPlacement {
				return NativeSession{}, err
			}
		}
	}
	saved, err := c.loadBuffers(ctx)
	if err != nil {
		return NativeSession{}, err
	}
	if err = buffer.ValidateSet(func() []buffer.Document {
		d := []buffer.Document{}
		for _, s := range saved {
			d = append(d, s.Buffer)
		}
		return d
	}()); err != nil {
		return NativeSession{}, err
	}
	for _, s := range saved {
		for _, t := range s.Buffer.Terminals {
			for _, info := range response.Status.Terminals {
				if info.TerminalID == t.ID && info.WorkspaceID != s.Buffer.WorkspaceID {
					return NativeSession{}, fmt.Errorf("terminal runtime owner differs from saved owner")
				}
			}
		}
	}
	managed, err := c.store.Documents(ctx, managedBufferKind)
	if err != nil {
		return NativeSession{}, err
	}
	for _, s := range saved {
		if !slices.ContainsFunc(managed, func(d store.Document) bool { return d.ID == s.Buffer.WorkspaceID }) {
			if _, err = c.store.PutDocument(ctx, managedBufferKind, s.Buffer.WorkspaceID, struct{}{}, 0); err != nil {
				return NativeSession{}, err
			}
		}
	}
	binding, err := c.hostCall(ctx, response.Status.Epoch, "placement", &terminal.Placement{OperationID: "initial", After: nativeBindings(saved)})
	if err != nil {
		return NativeSession{}, err
	}
	inspected := c.inspectSavedBuffers(saved, "")
	snapshot, _ := c.Snapshot("")
	programs := []NativeProgram{}
	requestIDs := make([]string, 0, len(response.Status.Terminals))
	for _, info := range response.Status.Terminals {
		requestIDs = append(requestIDs, info.RequestID)
	}
	intents, loadErr := c.store.DocumentsByID(ctx, terminalIntentKind, requestIDs)
	if loadErr == nil {
		for _, doc := range intents {
			var intent terminalIntent
			if json.Unmarshal(doc.Data, &intent) != nil {
				continue
			}
			for _, info := range response.Status.Terminals {
				if info.TerminalID == intent.Launch.TerminalID && info.Generation == intent.Launch.Generation && info.WorkspaceID == intent.Launch.Definition.WorkspaceID {
					label := strings.Map(func(r rune) rune {
						if unicode.IsControl(r) {
							return -1
						}
						return r
					}, filepath.Base(intent.Launch.Definition.Executable))
					if len(label) > 64 {
						label = "program"
					}
					programs = append(programs, NativeProgram{TerminalID: info.TerminalID, Label: label})
				}
			}
		}
	}
	return NativeSession{Programs: programs, Recipes: c.recipes(ctx, saved), Buffers: inspected, Host: *response.Status, Bindings: binding.Bindings, Writers: binding.Writers, Workspaces: snapshot.Workspaces, Activity: c.nativeActivitySnapshot()}, err
}

func (c *Core) paneOperation(ctx context.Context, kind string, args PaneArgs) (Buffers, error) {
	invalid := func(msg string) (Buffers, error) {
		return Buffers{}, &command.Error{Code: "invalid_arguments", Message: msg}
	}
	if args.RequestID == "" || len(args.RequestID) > 128 || args.WorkspaceID == "" || len(args.ExpectedRevisions) < 1 || len(args.ExpectedRevisions) > 2 || len(args.Recipe) > 64 {
		return invalid("operation requires a bounded request ID, workspace and one or two expected revisions")
	}
	fingerprintArgs := args
	fingerprintArgs.View = ""
	raw, _ := json.Marshal(struct {
		Kind string
		Args PaneArgs
	}{kind, fingerprintArgs})
	sum := sha256.Sum256(raw)
	fingerprint := fmt.Sprintf("%x", sum)
	id := "placement_" + fmt.Sprintf("%x", sha256.Sum256([]byte(args.RequestID)))[:32]
	ops, revs, err := c.placementOperations(ctx, id)
	if err != nil {
		return Buffers{}, err
	}
	host, err := terminal.Call(ctx, c.terminalDir(), terminal.Request{Op: "hello"})
	if err != nil {
		return Buffers{}, err
	}
	if old, ok := ops[id]; ok {
		if old.Fingerprint != fingerprint {
			return Buffers{}, &command.Error{Code: "conflict", Message: "request ID already used with different arguments"}
		}
		return c.applyPlacement(ctx, id, old, revs[id], host.Status.Epoch)
	}
	if _, err = terminal.Call(ctx, c.terminalDir(), terminal.Request{Op: "view.check", Epoch: host.Status.Epoch, Claim: &terminal.ViewClaim{WorkspaceID: args.WorkspaceID, Token: args.View}}); err != nil {
		return Buffers{}, err
	}
	count, err := c.store.CountDocuments(ctx, placementOperationKind)
	if err != nil {
		return Buffers{}, err
	}
	if count >= terminal.MaxReceipts {
		return Buffers{}, &command.Error{Code: "resource_limit", Message: "placement operation journal is full; retained IDs cannot be forgotten safely"}
	}
	ids := []string{}
	for id := range args.ExpectedRevisions {
		ids = append(ids, id)
	}
	if err = c.checkNativeReservations(ctx, ids, ""); err != nil {
		return Buffers{}, err
	}
	saved, err := c.loadBuffers(ctx)
	if err != nil {
		return Buffers{}, err
	}
	docs := []buffer.Document{}
	selected := -1
	for i, s := range saved {
		docs = append(docs, s.Buffer)
		if expected, ok := args.ExpectedRevisions[s.Buffer.WorkspaceID]; ok && expected != s.Revision {
			return Buffers{}, &command.Error{Code: "conflict", Message: "buffer revision changed; inspect before retrying"}
		}
		if s.Buffer.WorkspaceID == args.WorkspaceID {
			selected = i
		}
	}
	if selected < 0 {
		return invalid("selected buffer is not saved")
	}
	for _, id := range ids {
		if !slices.ContainsFunc(saved, func(s SavedBuffer) bool { return s.Buffer.WorkspaceID == id }) {
			return invalid("affected buffer is not saved")
		}
	}
	if err = buffer.ValidateSet(docs); err != nil {
		return invalid(err.Error())
	}
	original := slices.Clone(docs)
	var launch *terminal.Launch
	switch kind {
	case "pane.edit":
		docs[selected], err = buffer.Edit(docs[selected], args.Change)
	case "pane.close":
		if args.Target == nil || args.Target.Generation <= 0 || args.Target.TerminalID == "" {
			return invalid("close requires the focused terminal ID and generation")
		}
		var pane buffer.Node
		for _, tab := range docs[selected].Tabs {
			if tab.ID == args.Change.TabID {
				for _, n := range tab.Nodes {
					if n.ID == args.Change.PaneID {
						pane = n
					}
				}
			}
		}
		if pane.Kind != "pane" || pane.TerminalID != args.Target.TerminalID {
			return invalid("close target must match the selected live pane")
		}
		found := false
		for _, info := range host.Status.Terminals {
			if info.TerminalID == args.Target.TerminalID && info.Generation == args.Target.Generation {
				for _, doc := range docs {
					if doc.WorkspaceID == info.WorkspaceID && slices.ContainsFunc(doc.Terminals, func(t buffer.Terminal) bool { return t.ID == info.TerminalID }) {
						found = true
					}
				}
			}
		}
		if !found {
			return Buffers{}, &command.Error{Code: "stale_generation", Message: "terminal generation changed; inspect before closing"}
		}
		if pane.LoanID != "" {
			docs, err = buffer.Return(docs, pane.LoanID)
		} else {
			docs[selected], err = buffer.Edit(docs[selected], buffer.Change{Operation: "hide", TabID: args.Change.TabID, PaneID: pane.ID})
		}
	case "tab.reorder":
		docs[selected], err = buffer.Reorder(docs[selected], args.Change.TabID, args.Position)
	case "tab.merge", "terminal.borrow":
		if args.Destination.WorkspaceID != args.WorkspaceID {
			return invalid("transfer destination must be the initiating buffer")
		}
		if kind == "tab.merge" && args.Source.WorkspaceID != args.Destination.WorkspaceID {
			return invalid("local merge requires two tabs in the same buffer")
		}
		docs, err = buffer.Transfer(docs, args.Source, args.Destination, "loan_"+id[10:], args.Change)
	case "terminal.return":
		allowed := false
		for _, doc := range docs {
			for _, loan := range doc.Loans {
				if loan.ID == args.LoanID && (loan.Source.WorkspaceID == args.WorkspaceID || loan.Destination.WorkspaceID == args.WorkspaceID) {
					allowed = true
				}
			}
		}
		if !allowed {
			return invalid("return must originate at the loan source or destination")
		}
		docs, err = buffer.Return(docs, args.LoanID)
	case "pane.split":
		if err := c.checkNativeLaunchCapacity(ctx, *host.Status); err != nil {
			return Buffers{}, err
		}
		if args.Definition == nil || args.Definition.WorkspaceID != args.WorkspaceID {
			return invalid("fresh split requires an explicit owned launch definition")
		}
		if err = args.Definition.Validate(); err == nil {
			err = c.validateTerminalDirectory(ctx, *args.Definition)
		}
		if err != nil {
			return Buffers{}, err
		}
		tid := "term_" + id[10:]
		d := docs[selected]
		d.Terminals = slices.Clone(d.Terminals)
		d.Terminals = append(d.Terminals, buffer.Terminal{ID: tid})
		change := args.Change
		change.Operation = "place"
		change.TerminalID = tid
		change.PaneID = "pane_" + id[10:]
		if change.TargetPaneID != "" {
			change.SplitID = "split_" + id[10:]
		}
		docs[selected], err = buffer.Edit(d, change)
		launch = &terminal.Launch{RequestID: id, TerminalID: tid, Generation: 1, Definition: *args.Definition}
	}
	if err != nil {
		return invalid(err.Error())
	}
	if err = buffer.ValidateSet(docs); err != nil {
		return invalid(err.Error())
	}
	op := placementOperation{Kind: kind, Fingerprint: fingerprint, Epoch: host.Status.Epoch, Phase: "intent", Placement: terminal.Placement{OperationID: id, View: args.View}, Launch: launch}
	if kind == "pane.close" {
		op.Stop, op.Force = args.Target, args.Force
	}
	if launch != nil {
		op.Recipe = args.Recipe
	}
	for i, d := range docs {
		if !reflect.DeepEqual(d, original[i]) {
			rev, ok := args.ExpectedRevisions[d.WorkspaceID]
			if !ok {
				return invalid("all affected buffers require their expected revisions")
			}
			op.Edits = append(op.Edits, BufferEdit{ExpectedRevision: rev, Buffer: d})
		}
	}
	if len(op.Edits) == 0 {
		return invalid("operation makes no change")
	}
	bindings, err := c.hostCall(ctx, host.Status.Epoch, "placement", nil)
	if err != nil {
		return Buffers{}, err
	}
	afterDocs := make([]SavedBuffer, len(docs))
	for i, d := range docs {
		afterDocs[i].Buffer = d
	}
	after := nativeBindings(afterDocs)
	for _, a := range after {
		before := terminal.Binding{TerminalID: a.TerminalID, Version: 1}
		for _, b := range bindings.Bindings {
			if b.TerminalID == a.TerminalID {
				before = b
				break
			}
		}

		if before.Location != a.Location {
			a.Version = before.Version + 1
			op.Placement.Before = append(op.Placement.Before, before)
			op.Placement.After = append(op.Placement.After, a)
		}
	}
	// Geometry-only edits need no input fence. Transfers require the host-held
	// view token; another buffer's writable view can never be displaced.
	if len(op.Placement.Before) > 0 && args.View == "" {
		return invalid("live placement changes require the initiating view claim")
	}
	rev, err := c.store.PutDocument(ctx, placementOperationKind, id, op, 0)
	if err != nil {
		return Buffers{}, err
	}
	return c.applyPlacement(ctx, id, op, rev, host.Status.Epoch)
}

func (c *Core) checkNativeLaunchCapacity(ctx context.Context, host terminal.Status) error {
	limit := terminal.MaxTerminals
	if slices.Contains(host.Capabilities, "host-capacity-v1") {
		capacity, err := terminal.Call(ctx, c.terminalDir(), terminal.Request{Op: "capacity", Epoch: host.Epoch})
		if err != nil {
			return err
		}
		if capacity.Capacity == nil {
			return &command.Error{Code: "invalid_state", Message: "host returned no capacity"}
		}
		limit = capacity.Capacity.Terminals
	}
	if len(host.Terminals) >= limit {
		return &command.Error{Code: "resource_limit", Message: fmt.Sprintf("host retains %d terminal IDs; explicitly retire a hidden stopped terminal to release a slot", limit)}
	}
	return nil
}

func (c *Core) applyPlacement(ctx context.Context, id string, op placementOperation, revision int64, epoch string) (Buffers, error) {
	if op.Phase == "complete" {
		if op.Error != nil {
			return Buffers{}, op.Error
		}
		return c.inspectBuffers(ctx, "")
	}
	var rollback []store.DocumentUpdate
	var rollbackBindings []terminal.Binding
	var rollbackWorkspace string
	rollbackLaunch := func() error {
		var err error
		rollback, rollbackBindings, err = c.unstartedSplitRollback(ctx, op)
		if err == nil {
			rollbackWorkspace = op.Launch.Definition.WorkspaceID
		}
		return err
	}
	finish := func(cause error) (Buffers, error) {
		var coded *command.Error
		if cause != nil {
			if !errors.As(cause, &coded) {
				coded = &command.Error{Code: "operation_failed", Message: "placement could not be applied; inspect saved arrangement"}
			}
			op.Error = coded
		}
		op.Phase = "complete"
		op.Launch = nil
		op.Stop = nil
		op.Recipe = ""
		op.AgentGrantID = ""
		op.Edits = nil
		op.Placement = terminal.Placement{OperationID: id}
		if len(rollback) == 0 {
			if _, err := c.store.PutDocument(ctx, placementOperationKind, id, op, revision); err != nil {
				return Buffers{}, err
			}
		} else {
			// Keep the failed request's replay guard and remove only its proven
			// unstarted identity in the same commit. Launch intents, including
			// definite host refusals, retain their definitions and fingerprints.
			updates := append(rollback, store.DocumentUpdate{Kind: placementOperationKind, ID: id, Value: op, ExpectedRevision: revision})
			if _, err := c.store.PutDocuments(ctx, updates); err != nil {
				return Buffers{}, err
			}
			c.bufferChanged(ctx, []string{rollbackWorkspace})
			// If this reply is lost, native.session repeats the authoritative
			// binding reconciliation from the already committed document set.
			if _, err := c.hostCall(ctx, epoch, "placement", &terminal.Placement{OperationID: "initial", After: rollbackBindings}); err != nil {
				return Buffers{}, err
			}
		}
		if cause != nil {
			return Buffers{}, cause
		}
		return c.inspectBuffers(ctx, "")
	}
	if op.Epoch != epoch {
		if op.Phase == "committed" && (op.Kind == "pane.split" || op.Kind == agentPlacement) && op.Launch != nil && len(op.Edits) > 0 {
			if _, exists, err := c.store.Document(ctx, terminalIntentKind, id); err != nil {
				return Buffers{}, err
			} else if !exists {
				if err := rollbackLaunch(); err != nil {
					return Buffers{}, err
				}
			}
		}
		// Host loss cannot preserve PTYs. Retain desired committed metadata and
		// settle the old operation without dispatching a launch to the new epoch.
		_, err := finish(&command.Error{Code: "host_lost", Message: "placement host was lost; no program was relaunched"})
		if err != nil {
			var coded *command.Error
			if !errors.As(err, &coded) || coded.Code != "host_lost" {
				return Buffers{}, err
			}
		}
		return c.inspectBuffers(ctx, "")
	}
	if op.Kind == agentPlacement && op.Launch != nil {
		grant, rev, err := agentDocument[agentGrant](ctx, c.store, agentGrantKind, op.AgentGrantID)
		if err != nil {
			return Buffers{}, err
		}
		if rev == 0 || grant.Revoked {
			// Session reconciliation runs without a caller grant. An old
			// pending receipt with no stored owner also cannot dispatch from
			// this path. Preserve any confirmed or uncertain existing work.
			reply, err := terminal.Call(ctx, c.terminalDir(), terminal.Request{Op: "hello"})
			if err != nil {
				return Buffers{}, err
			}
			if reply.Status.Epoch != epoch {
				return Buffers{}, &command.Error{Code: "stale_epoch", Message: "terminal host changed during reconciliation"}
			}
			for _, info := range reply.Status.Terminals {
				if info.RequestID == id && info.TerminalID == op.Launch.TerminalID && info.Generation == op.Launch.Generation {
					return finish(nil)
				}
			}
			if op.Phase == "committed" {
				if _, dispatched, err := c.store.Document(ctx, terminalIntentKind, id); err != nil {
					return Buffers{}, err
				} else if !dispatched {
					if err := rollbackLaunch(); err != nil {
						return Buffers{}, err
					}
				}
			}
			return finish(&command.Error{Code: "capability_denied", Message: "pending launch lacks an active grant; no program was started by reconciliation"})
		}
	}
	if op.Phase == "intent" {
		if len(op.Placement.Before) > 0 {
			bindings, err := c.hostCall(ctx, epoch, "placement", nil)
			if err != nil {
				return Buffers{}, err
			}
			missing := []terminal.Binding{}
			for _, before := range op.Placement.Before {
				if !slices.ContainsFunc(bindings.Bindings, func(b terminal.Binding) bool { return b.TerminalID == before.TerminalID }) {
					if before.Version != 1 || before.Location != (buffer.Location{}) {
						return finish(&command.Error{Code: "stale_binding", Message: "expected placement is missing from this host"})
					}
					missing = append(missing, before)
				}
			}
			if len(missing) > 0 {
				if _, err = c.hostCall(ctx, epoch, "placement", &terminal.Placement{OperationID: id, After: missing}); err != nil {
					return Buffers{}, err
				}
			}
		}
		if len(op.Placement.Before) > 0 {
			if _, err := c.hostCall(ctx, epoch, "placement.prepare", &op.Placement); err != nil {
				var coded *command.Error
				if errors.As(err, &coded) && (coded.Code == "writer_busy" || coded.Code == "stale_binding") {
					return finish(err)
				}
				return Buffers{}, err
			}
		}
		if op.Stop != nil {
			// The intent reserves the affected buffers across control restarts.
			// Repeat only this generation's stop after a lost reply, never restart
			// it or remove the placement before stop has succeeded.
			if _, err := terminal.Call(ctx, c.terminalDir(), terminal.Request{Op: "stop", Epoch: epoch, Target: op.Stop, Force: op.Force}); err != nil {
				var coded *command.Error
				if !errors.As(err, &coded) || coded.Code == "delivery_uncertain" || coded.Code == "host_unavailable" {
					return Buffers{}, err
				}
				if _, abortErr := c.hostCall(ctx, epoch, "placement.abort", &op.Placement); abortErr != nil {
					return Buffers{}, abortErr
				}
				return finish(err)
			}
		}
		op.Phase = "committed"
		updates := []store.DocumentUpdate{{Kind: placementOperationKind, ID: id, ExpectedRevision: revision, Value: op}}
		if op.Launch != nil && op.Recipe != "" {
			updates = append(updates, store.DocumentUpdate{Kind: terminalRecipeKind, ID: op.Launch.TerminalID, Value: terminalRecipe{Recipe: op.Recipe}})
		}
		_, err := c.saveBuffersWith(ctx, BufferSave{Edits: op.Edits}, updates)
		if err != nil {
			// Inspect the journal before aborting: a lost commit acknowledgement must
			// never roll back a compound edit that reached SQLite.
			current, revs, readErr := c.placementOperations(ctx, id)
			if readErr != nil {
				return Buffers{}, err
			}
			if current[id].Phase == "committed" {
				op = current[id]
				revision = revs[id] - 1
			} else {
				if len(op.Placement.Before) > 0 {
					if _, abortErr := c.hostCall(ctx, epoch, "placement.abort", &op.Placement); abortErr != nil {
						return Buffers{}, abortErr
					}
				}
				return finish(err)
			}
		}
		revision++
	}
	if len(op.Placement.Before) > 0 {
		if _, err := c.hostCall(ctx, epoch, "placement.finish", &op.Placement); err != nil {
			return Buffers{}, err
		}
	}
	if op.Launch != nil {
		if op.Kind == agentPlacement {
			// Only the new terminal is bound. Existing placements and the
			// human's current input lease stay exactly where they are.
			bindings := nativeBindings([]SavedBuffer{{Buffer: op.Edits[0].Buffer}})
			bindings = slices.DeleteFunc(bindings, func(b terminal.Binding) bool { return b.TerminalID != op.Launch.TerminalID })
			if _, err := c.hostCall(ctx, epoch, "placement", &terminal.Placement{OperationID: id, After: bindings}); err != nil {
				var coded *command.Error
				if errors.As(err, &coded) && coded.Code == "resource_limit" {
					if _, dispatched, check := c.store.Document(ctx, terminalIntentKind, id); check != nil {
						return Buffers{}, check
					} else if !dispatched {
						if rollbackErr := rollbackLaunch(); rollbackErr != nil {
							return Buffers{}, rollbackErr
						}
						return finish(err)
					}
				}
				return Buffers{}, err
			}
		}
		if _, err := c.ensureTerminal(ctx, id, *op.Launch, "ensure", epoch); err != nil {
			var coded *command.Error
			if errors.As(err, &coded) && (coded.Code == "resource_limit" || coded.Code == "workspace_unavailable" || coded.Code == "invalid_arguments" || (op.Kind == agentPlacement && coded.Code == "host_draining")) {
				_, dispatched, readErr := c.store.Document(ctx, terminalIntentKind, id)
				if readErr != nil {
					return Buffers{}, readErr
				}
				// Validation without an intent precedes every host dispatch. A
				// resource_limit or host_draining also proves admission was refused: the host
				// reconciles an existing request before checking its quota. Other
				// dispatched/uncertain requests keep their definition and reservation.
				if !dispatched || coded.Code == "resource_limit" || coded.Code == "host_draining" {
					if rollbackErr := rollbackLaunch(); rollbackErr != nil {
						return Buffers{}, rollbackErr
					}
					return finish(err)
				}
			}
			return Buffers{}, err
		}
	}
	return finish(nil)
}

// unstartedSplitRollback removes the new leaf rather than restoring an old
// whole-buffer snapshot. Its committed revision must still match, so cleanup
// cannot erase a newer arrangement, a loan, or any existing terminal identity.
func (c *Core) unstartedSplitRollback(ctx context.Context, op placementOperation) ([]store.DocumentUpdate, []terminal.Binding, error) {
	if (op.Kind != "pane.split" && op.Kind != agentPlacement) || op.Phase != "committed" || op.Launch == nil {
		return nil, nil, &command.Error{Code: "conflict", Message: "only a committed unstarted split can be removed"}
	}
	saved, err := c.loadBuffers(ctx)
	if err != nil {
		return nil, nil, err
	}
	id, owner := op.Launch.TerminalID, op.Launch.Definition.WorkspaceID
	updates := []store.DocumentUpdate{}
	documents := []buffer.Document{}
	var removeBuffer string
	for i := range saved {
		doc := saved[i].Buffer
		if doc.WorkspaceID == owner {
			expected := int64(0)
			for _, edit := range op.Edits {
				if edit.Buffer.WorkspaceID == owner {
					expected = edit.ExpectedRevision + 1
				}
			}
			if expected == 0 || saved[i].Revision != expected || !slices.ContainsFunc(doc.Terminals, func(t buffer.Terminal) bool { return t.ID == id }) {
				return nil, nil, &command.Error{Code: "conflict", Message: "failed split buffer changed; preserve its pending operation"}
			}
			for _, loan := range doc.Loans {
				if loan.TerminalID == id {
					return nil, nil, &command.Error{Code: "conflict", Message: "failed split has a loan; preserve its pending operation"}
				}
			}
			if op.Kind == agentPlacement {
				tabID := "tab_" + op.Placement.OperationID[len("placement_"):]
				doc.Tabs = slices.DeleteFunc(slices.Clone(doc.Tabs), func(t buffer.Tab) bool { return t.ID == tabID })
			} else {
				for _, tab := range doc.Tabs {
					for _, node := range tab.Nodes {
						if node.TerminalID == id {
							doc, err = buffer.Edit(doc, buffer.Change{Operation: "hide", TabID: tab.ID, PaneID: node.ID})
							if err != nil {
								return nil, nil, err
							}
						}
					}
				}
			}
			doc.Terminals = slices.DeleteFunc(slices.Clone(doc.Terminals), func(t buffer.Terminal) bool { return t.ID == id })
			saved[i].Buffer = doc
			update := store.DocumentUpdate{Kind: nativeBufferKind, ID: owner, Value: doc, ExpectedRevision: saved[i].Revision}
			if op.Kind == agentPlacement && expected == 1 {
				// The rejected launch created this buffer. Restore the actual
				// unopened state so the human's configured tabs can still start.
				update.Value, update.Delete = nil, true
				removeBuffer = owner
			}
			updates = append(updates, update)
		}
		documents = append(documents, doc)
	}
	if len(updates) != 1 {
		return nil, nil, &command.Error{Code: "conflict", Message: "failed split owner is unavailable"}
	}
	if op.Kind == agentPlacement {
		for _, key := range [][2]string{{terminalRecipeKind, id}, {managedBufferKind, removeBuffer}} {
			if key[1] == "" {
				continue
			}
			doc, exists, err := c.store.Document(ctx, key[0], key[1])
			if err != nil {
				return nil, nil, err
			}
			if exists {
				updates = append(updates, store.DocumentUpdate{Kind: key[0], ID: key[1], ExpectedRevision: doc.Revision, Delete: true})
			}
		}
	}
	if err := buffer.ValidateSet(documents); err != nil {
		return nil, nil, err
	}
	return updates, nativeBindings(saved), nil
}

const terminalRecipeKind = "native-terminal-recipe-v1"

type terminalRecipe struct {
	Recipe string `json:"recipe"`
}

func (c *Core) recipes(ctx context.Context, saved []SavedBuffer) map[string]string {
	docs, err := c.store.Documents(ctx, terminalRecipeKind)
	if err != nil {
		return nil
	}
	known := map[string]bool{}
	for _, s := range saved {
		for _, t := range s.Buffer.Terminals {
			known[t.ID] = true
		}
	}
	result := map[string]string{}
	for _, d := range docs {
		var r terminalRecipe
		if known[d.ID] && json.Unmarshal(d.Data, &r) == nil && r.Recipe != "" {
			result[d.ID] = r.Recipe
		}
	}
	return result
}
