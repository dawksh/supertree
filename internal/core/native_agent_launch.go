package core

import (
	"context"
	"slices"
	"strings"

	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/store"
	"github.com/dawksh/supertree/internal/terminal"
)

const agentPlacement = "agent.launch"

type AgentLaunchArgs struct {
	WorkspaceID      string `json:"workspace_id,omitempty"`
	RequestID        string `json:"request_id"`
	Recipe           string `json:"recipe"`
	ExpectedRevision int64  `json:"expected_revision"`
}
type AgentJobArgs struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	RequestID   string `json:"request_id"`
}
type AgentJob struct {
	WorkspaceID string `json:"workspace_id"`
	RequestID   string `json:"request_id"`
	Recipe      string `json:"recipe"`
	TabID       string `json:"tab_id"`
	TerminalID  string `json:"terminal_id"`
	Generation  int64  `json:"generation"`
	State       string `json:"state"`
	ExitCode    *int   `json:"exit_code,omitempty"`
}
type AgentOutput struct {
	Lines    []string `json:"lines"`
	Omitted  int      `json:"omitted"`
	Sequence int64    `json:"sequence"`
}
type agentLaunchRecord struct {
	Args  AgentLaunchArgs
	Epoch string
}

func (c *Core) launchAgentRecipe(ctx context.Context, args AgentLaunchArgs) (AgentJob, error) {
	c.refresh.Lock()
	defer c.refresh.Unlock()
	grant, w, err := c.agentScope(ctx, args.WorkspaceID)
	if err != nil {
		return AgentJob{}, err
	}
	if !validAgentRef(args.RequestID, 128) || args.ExpectedRevision < 0 {
		return AgentJob{}, agentError("invalid_arguments", "launch requires a request ID and nonnegative buffer revision")
	}
	if !slices.Contains(grant.Recipes, args.Recipe) {
		return AgentJob{}, agentError("capability_denied", "recipe is outside this grant")
	}
	args.WorkspaceID = w.ID
	id := agentLaunchID(grant.ID, w.ID, args.RequestID)
	record, revision, err := agentDocument[agentLaunchRecord](ctx, c.store, agentLaunchKind, id)
	if err != nil {
		return AgentJob{}, err
	}
	host, err := terminal.Call(ctx, c.terminalDir(), terminal.Request{Op: "hello"})
	if err != nil {
		return AgentJob{}, err
	}
	if revision != 0 {
		if record.Args != args {
			return AgentJob{}, agentError("conflict", "launch request ID was used with different arguments")
		}
		if record.Epoch == host.Status.Epoch {
			ops, revisions, err := c.placementOperations(ctx, id)
			if err != nil {
				return AgentJob{}, err
			}
			if revisions[id] == 0 {
				return AgentJob{}, agentError("invalid_state", "launch operation receipt is missing")
			}
			op := ops[id]
			op.AgentGrantID = grant.ID
			if _, err := c.applyPlacement(ctx, id, op, revisions[id], record.Epoch); err != nil {
				return AgentJob{}, err
			}
		}
		return c.agentJob(ctx, id, record)
	}
	if err := c.agentJournalSpace(ctx, agentLaunchKind); err != nil {
		return AgentJob{}, err
	}
	count, err := c.store.CountDocuments(ctx, placementOperationKind)
	if err != nil {
		return AgentJob{}, err
	}
	if count >= terminal.MaxReceipts {
		return AgentJob{}, agentError("resource_limit", "placement journal is full")
	}
	if err := c.checkNativeReservations(ctx, []string{w.ID}, ""); err != nil {
		return AgentJob{}, err
	}
	doc, bufferRevision, err := agentDocument[buffer.Document](ctx, c.store, nativeBufferKind, w.ID)
	if err != nil {
		return AgentJob{}, err
	}
	if bufferRevision != args.ExpectedRevision {
		return AgentJob{}, agentError("conflict", "buffer revision changed; inspect before retrying")
	}
	if err := c.checkNativeLaunchCapacity(ctx, *host.Status); err != nil {
		return AgentJob{}, err
	}
	if bufferRevision == 0 {
		if _, open, err := c.store.Document(ctx, nativeOpenKind, w.ID); err != nil {
			return AgentJob{}, err
		} else if open {
			return AgentJob{}, agentError("conflict", "a first workspace open is pending; let it finish before starting another program")
		}
		doc = buffer.Document{Version: buffer.Version, WorkspaceID: w.ID, Terminals: []buffer.Terminal{}, Tabs: []buffer.Tab{}, Loans: []buffer.Loan{}}
	}
	cfg, err := nativeconfig.Load(c.options.NativeConfig)
	if err != nil {
		return AgentJob{}, agentError("configuration_error", "could not load the daemon's native recipe configuration")
	}
	definition, err := cfg.Resolve(args.Recipe, w.ID, w.Path)
	if err != nil {
		return AgentJob{}, agentError("recipe_unavailable", "the granted recipe could not be resolved; check the native configuration and installed program")
	}
	if err := c.validateTerminalDirectory(ctx, definition); err != nil {
		return AgentJob{}, err
	}
	suffix := id[len("placement_"):]
	tid, tabID, paneID := "term_"+suffix, "tab_"+suffix, "pane_"+suffix
	doc.Terminals = append(doc.Terminals, buffer.Terminal{ID: tid})
	doc.Tabs = append(doc.Tabs, buffer.Tab{ID: tabID, Name: args.Recipe, Root: paneID, Nodes: []buffer.Node{{ID: paneID, Kind: "pane", TerminalID: tid}}})
	if err := buffer.Validate(doc); err != nil {
		return AgentJob{}, agentError("resource_limit", "workspace cannot add another program tab")
	}
	epoch := host.Status.Epoch
	record = agentLaunchRecord{Args: args, Epoch: epoch}
	op := placementOperation{
		Kind: agentPlacement, Fingerprint: id, Epoch: epoch, Phase: "intent",
		Edits:     []BufferEdit{{Buffer: doc, ExpectedRevision: bufferRevision}},
		Placement: terminal.Placement{OperationID: id},
		Launch:    &terminal.Launch{RequestID: id, TerminalID: tid, Generation: 1, Definition: definition},
		Recipe:    args.Recipe, AgentGrantID: grant.ID,
	}
	if _, err := c.store.PutDocuments(ctx, []store.DocumentUpdate{
		{Kind: agentLaunchKind, ID: id, Value: record},
		{Kind: placementOperationKind, ID: id, Value: op},
	}); err != nil {
		return AgentJob{}, err
	}
	if _, err := c.applyPlacement(ctx, id, op, 1, epoch); err != nil {
		return AgentJob{}, err
	}
	return c.agentJob(ctx, id, record)
}

func agentLaunchID(grant, workspace, request string) string {
	return "placement_" + agentKey("agent-launch", grant, workspace, request)[:32]
}

func (c *Core) agentJob(ctx context.Context, id string, record agentLaunchRecord) (AgentJob, error) {
	job := AgentJob{WorkspaceID: record.Args.WorkspaceID, RequestID: record.Args.RequestID, Recipe: record.Args.Recipe, TabID: "tab_" + id[10:], TerminalID: "term_" + id[10:], Generation: 1, State: "pending"}
	host, err := terminal.Call(ctx, c.terminalDir(), terminal.Request{Op: "hello"})
	if err != nil {
		return AgentJob{}, err
	}
	if host.Status.Epoch != record.Epoch {
		job.State = "lost"
		return job, nil
	}
	for _, info := range host.Status.Terminals {
		if info.TerminalID == job.TerminalID && info.WorkspaceID == job.WorkspaceID {
			job.State = "replaced"
			if info.Generation == job.Generation && info.RequestID == id {
				job.State = info.State
				job.ExitCode = info.ExitCode
			}
			return job, nil
		}
	}
	ops, revs, err := c.placementOperations(ctx, id)
	if err != nil {
		return AgentJob{}, err
	}
	if revs[id] > 0 && ops[id].Phase == "complete" {
		job.State = "unavailable"
		if ops[id].Error != nil {
			job.State = "launch_failed"
		}
	}
	return job, nil
}

// Each operation looks up the request under this grant and workspace. The tool
// caller never supplies a terminal target or session generation.
func (c *Core) ownedAgentJob(ctx context.Context, args AgentJobArgs) (AgentJob, agentLaunchRecord, error) {
	grant, w, err := c.agentScope(ctx, args.WorkspaceID)
	if err != nil {
		return AgentJob{}, agentLaunchRecord{}, err
	}
	if !validAgentRef(args.RequestID, 128) {
		return AgentJob{}, agentLaunchRecord{}, agentError("invalid_arguments", "expected a bounded launch request ID")
	}
	id := agentLaunchID(grant.ID, w.ID, args.RequestID)
	record, revision, err := agentDocument[agentLaunchRecord](ctx, c.store, agentLaunchKind, id)
	if err != nil {
		return AgentJob{}, record, err
	}
	if revision == 0 {
		return AgentJob{}, record, agentError("not_found", "launch request is not owned by this grant in this workspace")
	}
	job, err := c.agentJob(ctx, id, record)
	return job, record, err
}

func (c *Core) statusAgentJob(ctx context.Context, args AgentJobArgs) (AgentJob, error) {
	c.refresh.Lock()
	defer c.refresh.Unlock()
	job, _, err := c.ownedAgentJob(ctx, args)
	return job, err
}

func (c *Core) cancelAgentJob(ctx context.Context, args AgentJobArgs) (AgentJob, error) {
	c.refresh.Lock()
	job, record, err := c.ownedAgentJob(ctx, args)
	c.refresh.Unlock()
	if err != nil {
		return AgentJob{}, err
	}
	switch job.State {
	case "failed-to-start":
		return job, nil
	case "running", "starting", "exited":
	default:
		return AgentJob{}, agentError("not_cancellable", "launch has no current owned program to cancel")
	}
	reply, err := terminal.Call(ctx, c.terminalDir(), terminal.Request{Op: "stop.unattended", Epoch: record.Epoch, Target: &terminal.Target{TerminalID: job.TerminalID, Generation: job.Generation}})
	if err != nil {
		return AgentJob{}, err
	}
	job.State = reply.Info.State
	job.ExitCode = reply.Info.ExitCode
	return job, nil
}

func (c *Core) readAgentOutput(ctx context.Context, args AgentJobArgs) (AgentOutput, error) {
	c.refresh.Lock()
	defer c.refresh.Unlock()
	job, record, err := c.ownedAgentJob(ctx, args)
	if err != nil {
		return AgentOutput{}, err
	}
	switch job.State {
	case "running", "starting", "exited":
	default:
		return AgentOutput{}, agentError("not_found", "launch has no available output for its original generation")
	}
	reply, err := terminal.Call(ctx, c.terminalDir(), terminal.Request{Op: "history", Epoch: record.Epoch, Target: &terminal.Target{TerminalID: job.TerminalID, Generation: job.Generation}})
	if err != nil {
		return AgentOutput{}, err
	}
	h := reply.History
	end := len(h.Lines)
	for end > 0 && strings.TrimSpace(h.Lines[end-1]) == "" {
		end--
	}
	start, bytes := end, 0
	for start > 0 && end-start < 24 && bytes+len(h.Lines[start-1])+1 <= 4096 {
		start--
		bytes += len(h.Lines[start]) + 1
	}
	return AgentOutput{Lines: h.Lines[start:end], Omitted: h.Omitted + start, Sequence: int64(h.Sequence)}, nil
}
