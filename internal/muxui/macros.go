package muxui

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/workflow"
	"github.com/dawksh/supertree/internal/workspace"
)

type workflowResponse struct {
	raw json.RawMessage
	err error
}
type workflowRequest struct {
	ctx              context.Context
	call             workflow.Call
	config           nativeconfig.Config
	done             chan workflowResponse
	issued, waitView bool
	result           any
}
type clientWorkflow struct {
	id, name string
	cancel   context.CancelFunc
	config   nativeconfig.Config
	status   workflow.Outcome
}

const lastRecordedName = "Last recording"

func (u *workspaceUI) initWorkflows() {
	if u.workflowRequests == nil {
		u.workflowRequests = make(chan *workflowRequest, 1)
		u.workflowUpdates = make(chan workflow.Outcome, 8)
		u.workflowFinished = make(chan workflow.Outcome, 1)
	}
}
func (u *workspaceUI) recordAction(name string, args any, result any) {
	if u.recording == nil || u.workflowRun != nil || u.workflowStep != nil || u.recordInhibit {
		return
	}
	if len(u.recording.Steps) >= workflow.MaxSteps {
		u.stopRecording()
		u.message = "Recording stopped at 64 steps"
		return
	}
	raw, _ := json.Marshal(args)
	values := map[string]any{}
	_ = json.Unmarshal(raw, &values)
	outRaw, _ := json.Marshal(result)
	out := map[string]any{}
	_ = json.Unmarshal(outRaw, &out)
	step := workflow.Step{Action: name, Args: values}
	if name == "workspace.create" {
		param := fmt.Sprintf("branch%d", len(u.recording.Parameters)+1)
		u.recording.Parameters[param] = workflow.Parameter{Type: "branch"}
		values["branch"] = "${params." + param + "}"
	}
	for k, v := range values {
		if k != "workspace_id" && k != "terminal_id" {
			continue
		}
		if s, ok := v.(string); ok {
			if ref := u.recordRefs[s]; ref != "" {
				values[k] = ref
			}
		}
	}
	if out["workspace_id"] != "" && (name == "workspace.create" || name == "program.start") {
		step.As = fmt.Sprintf("step%d", len(u.recording.Steps)+1)
		for _, field := range []string{"workspace_id", "terminal_id"} {
			if s, ok := out[field].(string); ok && s != "" {
				u.recordRefs[s] = "${steps." + step.As + "." + field + "}"
			}
		}
	}
	candidate := *u.recording
	candidate.Steps = append(slices.Clone(candidate.Steps), step)
	if err := workflow.Validate(candidate); err != nil {
		u.stopRecording()
		u.message = "Recording stopped: " + err.Error()
		return
	}
	*u.recording = candidate
}
func (u *workspaceUI) startRecording() {
	if u.workflowRun != nil || u.pending || u.creating != nil {
		u.message = "Finish the pending workflow/operation first"
		return
	}
	u.recording = &workflow.Definition{Version: 1, Parameters: map[string]workflow.Parameter{}, Steps: []workflow.Step{}}
	u.recordStopPending = false
	u.recordRefs = map[string]string{}
	u.message = "Recording workspace actions; terminal text stays private"
}
func (u *workspaceUI) stopRecording() {
	if u.pending {
		u.recordStopPending = true
		u.message = "Finishing recording after the current action"
		return
	}
	if u.recording == nil {
		u.message = "No recording is active"
		return
	}
	if len(u.recording.Steps) > 0 {
		u.lastWorkflow = *u.recording
		u.message = fmt.Sprintf("Recorded %d steps", len(u.recording.Steps))
	} else {
		u.message = "Recording was empty"
	}
	u.recording = nil
	u.recordStopPending = false
}

func (u *workspaceUI) dispatchMacro(id actionID) {
	switch id {
	case "macro.record":
		u.startRecording()
	case "macro.stop":
		u.stopRecording()
	case "macro.end-or-replay":
		if u.recording != nil {
			u.stopRecording()
		} else {
			u.promptWorkflow(lastRecordedName, u.lastWorkflow, 1)
		}
	case "macro.replay":
		u.promptWorkflow(lastRecordedName, u.lastWorkflow, 1)
	case "macro.repeat":
		u.repeatWorkflow()
	case "macro.run":
		u.macroPicker()
	case "macro.save":
		u.saveWorkflow()
	case "macro.cancel":
		u.cancelWorkflow()
	case "macro.result":
		raw, _ := json.MarshalIndent(u.lastOutcome, "", "  ")
		u.menu = &picker{title: "Last workflow result · Tab inspects completed outputs", items: []menuItem{{label: fmt.Sprintf("%d/%d completed", u.lastOutcome.Completed, u.lastOutcome.Total), detail: string(raw)}}}
	}
}

// Capture declarative arguments at the same boundary that sends manual layout
// operations. Never serialize PaneArgs: it contains writer credentials and argv.
func (u *workspaceUI) recordSubmission(method string, a core.PaneArgs) func(error) {
	if u.recording == nil || u.workflowRun != nil || u.workflowStep != nil {
		return nil
	}
	name := ""
	var args any = struct{}{}
	var result any = workflow.LocalResult{WorkspaceID: a.WorkspaceID}
	switch method {
	case "pane.split":
		if a.Recipe == "" {
			break // Interactive agent choice without a configured workflow recipe.
		}
		name = "program.start"
		args = workflow.ProgramArgs{Program: a.Recipe, Axis: a.Change.Axis}
		result = workflow.TerminalResult{WorkspaceID: a.WorkspaceID, TerminalID: "term_" + fmt.Sprintf("%x", shaRequest(a.RequestID))}
	case "tab.merge", "terminal.borrow":
		if saved := u.savedByID(a.Source.WorkspaceID); saved != nil {
			for _, t := range saved.Buffer.Tabs {
				for _, n := range t.Nodes {
					if n.ID == a.Source.PaneID {
						recipe := u.recipeFor(n.TerminalID)
						if recipe == "" {
							recipe = t.Name
						}
						name = "pane.merge"
						args = workflow.ProgramArgs{Program: recipe, Axis: a.Change.Axis}
						if method == "terminal.borrow" {
							name = "pane.borrow"
							args = workflow.BorrowArgs{WorkspaceID: a.Source.WorkspaceID, Program: recipe, Axis: a.Change.Axis}
						}
						result = workflow.TerminalResult{WorkspaceID: a.WorkspaceID, TerminalID: n.TerminalID}
					}
				}
			}
		}
	case "terminal.return":
		name = "pane.return"
	case "tab.reorder":
		if saved := u.savedByID(a.WorkspaceID); saved != nil {
			for i, t := range saved.Buffer.Tabs {
				if t.ID == a.Change.TabID {
					name = "tab.move-right"
					if a.Position < i {
						name = "tab.move-left"
					}
				}
			}
		}
	case "pane.close":
		if !a.Force {
			name = "pane.stop"
		}
	case "pane.edit":
		switch a.Change.Operation {
		case "hide":
			name = "pane.hide"
		case "place":
			if recipe := u.recipeFor(a.Change.TerminalID); recipe != "" {
				name = "program.restore"
				args = workflow.ProgramArgs{Program: recipe, Axis: a.Change.Axis}
				result = workflow.TerminalResult{WorkspaceID: a.WorkspaceID, TerminalID: a.Change.TerminalID}
			}
		case "move":
			name = "pane.move-right"
			if a.Change.Axis == "rows" {
				name = "pane.move-down"
			}
			if a.Change.Before {
				if a.Change.Axis == "rows" {
					name = "pane.move-up"
				} else {
					name = "pane.move-left"
				}
			}
		case "resize":
			for _, n := range u.currentTab().Nodes {
				if n.ID == a.Change.SplitID {
					name = "layout.resize"
					args = workflow.ResizeArgs{Axis: n.Axis, Ratio: a.Change.Ratio}
				}
			}
		}
	}
	return func(err error) {
		if err != nil {
			u.stopRecording()
			u.message = "Recording stopped at failed/uncertain action: " + err.Error()
			return
		}
		if name == "" {
			u.stopRecording()
			u.message = "Recording stopped before an unsupported workspace operation"
			return
		}
		u.recordAction(name, args, result)
	}
}
func (u *workspaceUI) cancelWorkflow() {
	if u.workflowRun != nil {
		u.workflowRun.cancel()
		u.menu = nil
		u.message = "Workflow cancelled; issued work is kept"
	}
}
func (u *workspaceUI) macroPicker() {
	items := []menuItem{}
	names := []string{}
	for name := range u.config.Macros {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		name := name
		def := u.config.Macros[name]
		raw, _ := json.MarshalIndent(def, "", "  ")
		items = append(items, menuItem{label: name, detail: string(raw), run: func() { u.promptWorkflow(name, def, 1) }})
	}
	if len(u.lastWorkflow.Steps) > 0 {
		def := u.lastWorkflow
		raw, _ := json.MarshalIndent(def, "", "  ")
		items = append(items, menuItem{label: "Last recorded workflow", detail: string(raw), run: func() { u.promptWorkflow(lastRecordedName, def, 1) }})
	}
	u.menu = &picker{title: "Run workflow · Tab inspects steps", items: items}
}
func (u *workspaceUI) saveWorkflow() {
	if u.pending {
		u.message = "Finish the pending action before saving its recording"
		return
	}
	if u.recording != nil {
		u.stopRecording()
	}
	if len(u.lastWorkflow.Steps) == 0 {
		u.message = "Record a workflow first"
		return
	}
	def := u.lastWorkflow
	p := &picker{title: "Save workflow name · edit/delete in native TOML, then Reload config"}
	p.free = func(name string) {
		if err := nativeconfig.SaveMacro(nativeconfig.Path(u.configPath), name, def); err != nil {
			u.message = err.Error()
			return
		}
		u.reloadConfig()
	}
	u.menu = p
}
func (u *workspaceUI) repeatWorkflow() {
	def, name := u.lastWorkflow, lastRecordedName
	if u.lastRunName != "" && u.lastRunName != lastRecordedName {
		var ok bool
		name = u.lastRunName
		def, ok = u.config.Macros[name]
		if !ok {
			u.message = "Last named workflow was removed; choose another workflow"
			return
		}
	}
	if len(def.Steps) == 0 {
		u.message = "Record a workflow first"
		return
	}
	p := &picker{title: "Repeat " + name + " · 1–16", query: "2"}
	p.free = func(value string) {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > workflow.MaxRepeat {
			u.message = "Repeat must be 1–16"
			return
		}
		u.promptWorkflow(name, def, n)
	}
	u.menu = p
}
func (u *workspaceUI) promptWorkflow(name string, def workflow.Definition, repeat int) {
	if u.recording != nil || u.workflowRun != nil || u.pending || u.creating != nil {
		u.message = "Finish recording or the pending operation first"
		return
	}
	if err := workflow.Validate(def); err != nil {
		u.message = err.Error()
		return
	}
	// Freeze before any interactive answers; reload can only affect future runs.
	raw, _ := json.Marshal(def)
	_ = json.Unmarshal(raw, &def)
	config := u.config
	params := workflow.Parameters(def)
	values := map[string]string{}
	var ask func(int)
	ask = func(i int) {
		if i == len(params) {
			u.startWorkflow(name, def, values, repeat, config)
			return
		}
		param := params[i]
		spec := def.Parameters[param]
		p := &picker{title: fmt.Sprintf("%s · %s (%s)", name, param, spec.Type), query: spec.Default}
		p.free = func(text string) {
			if _, err := workflow.ParameterValue(spec, text); err != nil {
				u.message = err.Error()
				ask(i)
				return
			}
			values[param] = text
			ask(i + 1)
		}
		u.menu = p
	}
	ask(0)
}
func (u *workspaceUI) startWorkflow(name string, def workflow.Definition, values map[string]string, repeat int, config nativeconfig.Config) {
	for _, recipe := range workflow.Programs(def, values) {
		if _, ok := config.Programs[recipe]; !ok {
			u.message = "Unknown workflow program recipe: " + recipe
			return
		}
	}
	u.lastRunName = name
	u.initWorkflows()
	ctx, cancel := context.WithCancel(u.ctx)
	run := &clientWorkflow{id: requestID(), name: name, cancel: cancel, config: config}
	u.workflowRun = run
	u.message = ""
	u.workflowWorkers.Add(1)
	go func() {
		defer u.workflowWorkers.Done()
		defer cancel()
		out := workflow.Run(ctx, run.id, def, values, repeat, func(ctx context.Context, call workflow.Call) (json.RawMessage, error) {
			r := workflow.Registry(func(ctx context.Context, action string, args json.RawMessage) (json.RawMessage, error) {
				req := &workflowRequest{ctx: ctx, call: workflow.Call{ID: call.ID, Action: action, Args: args}, config: config, done: make(chan workflowResponse, 1)}
				select {
				case u.workflowRequests <- req:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				select {
				case result := <-req.done:
					return result.raw, result.err
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			})
			result, err := r.Invoke(ctx, call.Action, call.Args)
			raw, encodeErr := json.Marshal(result)
			if err != nil {
				return raw, err
			}
			return raw, encodeErr
		}, func(status workflow.Outcome) {
			select {
			case u.workflowUpdates <- status:
			case <-ctx.Done():
			}
		})
		select {
		case u.workflowFinished <- out:
		case <-u.ctx.Done():
		}
	}()
}
func (u *workspaceUI) finishWorkflowStep(err error) {
	req := u.workflowStep
	if req == nil {
		return
	}
	u.workflowStep = nil
	if err == nil && req.result == nil {
		req.result = workflow.LocalResult{WorkspaceID: u.workspace}
	}
	raw, _ := json.Marshal(req.result)
	req.done <- workflowResponse{raw: raw, err: err}
}
func (u *workspaceUI) workflowMutationDone(err error) {
	if req := u.workflowStep; req != nil && req.issued {
		if err != nil {
			u.finishWorkflowStep(err)
		} else if !req.waitView {
			u.finishWorkflowStep(nil)
		}
	}
}
func (u *workspaceUI) advanceWorkflow() {
	req := u.workflowStep
	if req == nil {
		return
	}
	if err := req.ctx.Err(); err != nil {
		if !u.pending {
			u.finishWorkflowStep(err)
		}
		return
	}
	if req.issued {
		if req.waitView && !u.pending && u.menu == nil {
			if u.viewError {
				u.finishWorkflowStep(fmt.Errorf("cannot acquire workspace view"))
				return
			}
			if u.view == nil {
				return
			}
			for _, p := range u.panes {
				s, g, err, ready := p.read()
				if err != nil {
					u.finishWorkflowStep(err)
					return
				}
				if s == nil || !ready || s.Screen.Geometry < g {
					return
				}
			}
			u.finishWorkflowStep(nil)
		}
		return
	}
	if u.pending || u.menu != nil || u.draft != nil || u.copy != nil {
		return
	}
	if u.readOnly {
		u.finishWorkflowStep(fmt.Errorf("writable workspace required"))
		return
	}
	if u.view == nil {
		if u.viewError {
			u.finishWorkflowStep(fmt.Errorf("writable view unavailable"))
		}
		return
	}
	req.issued = true
	if err := u.executeWorkflow(req); err != nil {
		u.finishWorkflowStep(err)
	}
}

func (u *workspaceUI) executeWorkflow(req *workflowRequest) error {
	local := func() { u.finishWorkflowStep(nil) }
	switch req.call.Action {
	case "workspace.create":
		var a workflow.CreateArgs
		_ = json.Unmarshal(req.call.Args, &a)
		if _, err := workflow.ParameterValue(workflow.Parameter{Type: "branch"}, a.Branch); err != nil {
			return err
		}
		if !filepath.IsAbs(a.Repository) {
			return fmt.Errorf("repository must be absolute")
		}
		known := false
		for _, w := range u.workspaces {
			known = known || w.RepositoryPath == a.Repository && w.State != "missing"
		}
		if !known {
			return fmt.Errorf("repository is not in this workspace inventory")
		}
		u.menu = &picker{title: fmt.Sprintf("Create %s from %s in %s and run trusted setup?", a.Branch, a.Base, a.Repository), cancel: func() { u.finishWorkflowStep(fmt.Errorf("creation cancelled")) }, items: []menuItem{
			{label: "Cancel", run: func() { u.finishWorkflowStep(fmt.Errorf("creation cancelled")) }},
			{label: "Create worktree and run setup", run: func() {
				log, err := newShellLog()
				if err != nil {
					u.finishWorkflowStep(err)
					return
				}
				var w workspace.Workspace
				var path string
				u.shellTask("Creating "+a.Branch+"…", func() (core.NativeSession, error) {
					var err error
					path, err = CreateNewWorktree(context.WithoutCancel(req.ctx), a.Repository, a.Branch, a.Base, a.Repository, log.file)
					if err != nil {
						return core.NativeSession{}, err
					}
					w, err = inspectAt(u.ctx, u.socket, path)
					if err != nil {
						return core.NativeSession{}, err
					}
					return readNativeSession(u.ctx, u.socket)
				}, func(err error) {
					req.result = workflow.TreeResult{WorkspaceID: w.ID, Path: path}
					if err != nil {
						u.message = log.fail("Creation stopped; inspect the worktree before retrying")
						return
					}
					log.discard()
					u.workspaces[w.ID] = w
					req.result = workflow.TreeResult{WorkspaceID: w.ID, Path: w.Path}
				})
			}},
		}}
		return nil
	case "workspace.open", "workspace.focus":
		var a workflow.OpenArgs
		_ = json.Unmarshal(req.call.Args, &a)
		w, ok := u.workspaces[a.WorkspaceID]
		if !ok || w.State == "missing" || w.ID == u.removingID {
			return fmt.Errorf("workspace is unavailable")
		}
		req.result = workflow.TreeResult{WorkspaceID: w.ID, Path: w.Path}
		req.waitView = true
		focus := func() {
			if req.ctx.Err() == nil {
				u.selectBuffer(w.ID)
				if u.view == nil && !u.viewError {
					u.claimView()
				}
			}
		}
		if req.call.Action == "workspace.open" {
			tabs := req.config.TabOrder()
			if a.Tabs != nil {
				tabs = slices.Clone(a.Tabs)
			}
			u.background("Opening workflow buffer…", func() (core.NativeSession, error) {
				if err := EnsureBuffer(u.ctx, u.socket, rpc.Meta{Directory: w.Path}, w, req.config, tabs); err != nil {
					return core.NativeSession{}, err
				}
				return readNativeSession(u.ctx, u.socket)
			}, func(err error) {
				if err == nil {
					focus()
				}
			})
			if !u.pending {
				return fmt.Errorf("open request was not queued")
			}
		} else {
			if b := u.savedByID(w.ID); b == nil || b.Revision == 0 {
				return fmt.Errorf("workspace has no saved buffer")
			}
			focus()
		}
		return nil
	case "program.start":
		var a workflow.ProgramArgs
		_ = json.Unmarshal(req.call.Args, &a)
		w, ok := u.workspaces[u.workspace]
		if !ok {
			return fmt.Errorf("workspace unavailable")
		}
		definition, err := req.config.Resolve(a.Program, u.workspace, w.Path)
		if err != nil {
			return err
		}
		args := u.args()
		args.Definition = &definition
		args.Recipe = a.Program
		args.Change = u.placementChange()
		if err = workflowAxis(a.Axis); err != nil {
			return err
		}
		if a.Axis != "" {
			args.Change.Axis = a.Axis
		}
		u.submit("pane.split", args, "pane_"+fmt.Sprintf("%x", shaRequest(args.RequestID)))
		req.result = workflow.TerminalResult{WorkspaceID: u.workspace, TerminalID: "term_" + fmt.Sprintf("%x", shaRequest(args.RequestID))}
	case "program.focus":
		var a workflow.ProgramArgs
		_ = json.Unmarshal(req.call.Args, &a)
		ids := []string{}
		if saved := u.saved(); saved != nil {
			for _, tab := range saved.Buffer.Tabs {
				for _, node := range tab.Nodes {
					if node.Kind == "pane" && u.recipeFor(node.TerminalID) == a.Program {
						ids = append(ids, node.TerminalID)
					}
				}
			}
		}
		if len(ids) != 1 {
			return fmt.Errorf("focus needs exactly one placed %s terminal; found %d", a.Program, len(ids))
		}
		if !u.focusTerminal(ids[0]) {
			return fmt.Errorf("terminal placement changed")
		}
		req.result = workflow.TerminalResult{WorkspaceID: u.workspace, TerminalID: ids[0]}
		local()
		return nil
	case "terminal.focus":
		var a workflow.TerminalArgs
		_ = json.Unmarshal(req.call.Args, &a)
		if !u.focusTerminal(a.TerminalID) {
			return fmt.Errorf("terminal is not placed in this buffer; restore or return it explicitly")
		}
		req.result = workflow.TerminalResult{WorkspaceID: u.workspace, TerminalID: a.TerminalID}
		local()
		return nil
	case "program.restore":
		var a workflow.ProgramArgs
		_ = json.Unmarshal(req.call.Args, &a)
		if err := workflowAxis(a.Axis); err != nil {
			return err
		}
		ids := []string{}
		if saved := u.saved(); saved != nil {
			for _, term := range saved.Buffer.Terminals {
				placed := false
				for _, tab := range saved.Buffer.Tabs {
					for _, node := range tab.Nodes {
						placed = placed || node.TerminalID == term.ID
					}
				}
				if !placed && u.recipeFor(term.ID) == a.Program {
					ids = append(ids, term.ID)
				}
			}
		}
		if len(ids) != 1 {
			return fmt.Errorf("restore needs exactly one hidden %s terminal; found %d", a.Program, len(ids))
		}
		args := u.args()
		args.Change = u.placementChange()
		args.Change.Operation = "place"
		args.Change.TerminalID = ids[0]
		args.Change.PaneID = "pane_" + args.RequestID
		if a.Axis != "" {
			args.Change.Axis = a.Axis
		}
		u.submit("pane.edit", args, args.Change.PaneID)
		req.result = workflow.TerminalResult{WorkspaceID: u.workspace, TerminalID: ids[0]}
	case "pane.merge", "pane.borrow":
		var a workflow.ProgramArgs
		wid := u.workspace
		if req.call.Action == "pane.borrow" {
			var b workflow.BorrowArgs
			_ = json.Unmarshal(req.call.Args, &b)
			wid = b.WorkspaceID
			a.Program, a.Axis = b.Program, b.Axis
			if wid == u.workspace {
				return fmt.Errorf("borrow requires a different workspace")
			}
		} else {
			_ = json.Unmarshal(req.call.Args, &a)
		}
		if err := workflowAxis(a.Axis); err != nil {
			return err
		}
		var found []buffer.Location
		var terminalID string
		if saved := u.savedByID(wid); saved != nil {
			for _, tab := range saved.Buffer.Tabs {
				for _, node := range tab.Nodes {
					if (wid != u.workspace || tab.ID != u.tab) && node.Kind == "pane" && node.LoanID == "" && (u.recipeFor(node.TerminalID) == a.Program || tab.Name == a.Program) {
						found = append(found, buffer.Location{WorkspaceID: wid, TabID: tab.ID, PaneID: node.ID})
						terminalID = node.TerminalID
					}
				}
			}
		}
		if len(found) != 1 {
			return fmt.Errorf("merge needs exactly one available %s source; found %d", a.Program, len(found))
		}
		args := u.args()
		args.Source = found[0]
		args.Destination = buffer.Location{WorkspaceID: u.workspace, TabID: u.tab, PaneID: "pane_" + req.call.ID}
		args.Change = u.placementChange()
		method := "tab.merge"
		if wid != u.workspace {
			method = "terminal.borrow"
			args.ExpectedRevisions[wid] = u.savedByID(wid).Revision
		}
		if a.Axis != "" {
			args.Change.Axis = a.Axis
		}
		u.submit(method, args, args.Destination.PaneID)
		req.result = workflow.TerminalResult{WorkspaceID: u.workspace, TerminalID: terminalID}
	case "layout.resize":
		var a workflow.ResizeArgs
		_ = json.Unmarshal(req.call.Args, &a)
		if a.Axis != "columns" && a.Axis != "rows" || a.Ratio < 5 || a.Ratio > 95 {
			return fmt.Errorf("resize needs columns/rows and ratio 5..95")
		}
		tab := u.currentTab()
		id := u.focus
		split := ""
		for range len(tab.Nodes) {
			parent := ""
			for _, n := range tab.Nodes {
				if n.Kind == "split" && slices.Contains(n.Children, id) {
					parent = n.ID
					if n.Axis == a.Axis {
						split = n.ID
					}
					break
				}
			}
			if split != "" || parent == "" {
				break
			}
			id = parent
		}
		if split == "" {
			return fmt.Errorf("no matching split around focused pane")
		}
		args := u.args()
		args.Change = buffer.Change{Operation: "resize", TabID: u.tab, SplitID: split, Ratio: a.Ratio}
		u.submit("pane.edit", args, "")
	case "pane.stop":
		if u.panes[u.focus] == nil {
			return fmt.Errorf("no focused program")
		}
		u.confirmStop(false)
		return nil // normal cancellation/confirmation is owned by the picker.
	default:
		id := actionID(req.call.Action)
		if strings.HasPrefix(req.call.Action, "tab.") {
			if n, err := strconv.Atoi(strings.TrimPrefix(req.call.Action, "tab.")); err == nil {
				if b := u.saved(); b == nil || n > len(b.Buffer.Tabs) {
					return fmt.Errorf("tab slot is unavailable")
				}
			}
		}
		u.workflowDispatch = true
		u.dispatch(id)
		u.workflowDispatch = false
		if u.pending {
			return nil
		}
		for _, action := range u.keys.actions {
			if action.ID == id && action.Mutates {
				return fmt.Errorf("workspace action was not applied: %s", u.message)
			}
		}
		local()
		return nil
	}
	if !u.pending {
		return fmt.Errorf("workspace request was not queued: %s", u.message)
	}
	return nil
}
func workflowAxis(axis string) error {
	if axis != "" && axis != "columns" && axis != "rows" {
		return fmt.Errorf("axis must be columns or rows")
	}
	return nil
}
func (u *workspaceUI) savedByID(id string) *core.SavedBuffer {
	for i := range u.data.Buffers.Buffers {
		if u.data.Buffers.Buffers[i].Buffer.WorkspaceID == id {
			return &u.data.Buffers.Buffers[i]
		}
	}
	return nil
}
