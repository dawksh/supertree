package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func fixtureDefinition() Definition {
	return Definition{Version: 1, Parameters: map[string]Parameter{"branch": {Type: "branch"}}, Steps: []Step{
		{Action: "workspace.create", As: "tree", Args: map[string]any{"repository": "/repo", "branch": "${params.branch}", "base": "main"}},
		{Action: "workspace.open", Args: map[string]any{"workspace_id": "${steps.tree.workspace_id}"}},
		{Action: "program.start", As: "tests", Args: map[string]any{"program": "tests"}},
	}}
}
func TestInvalidWorkflowsHaveNoEffects(t *testing.T) {
	for _, change := range []func(*Definition){
		func(d *Definition) { d.Version = 2 }, func(d *Definition) { d.Steps[0].Action = "terminal.input" },
		func(d *Definition) { d.Steps[0].Action = "macro.replay" },
		func(d *Definition) { d.Steps[1].Args["workspace_id"] = "${steps.tests.workspace_id}" },
		func(d *Definition) { d.Steps[1].Args["workspace_id"] = "${steps.tree.missing}" },
		func(d *Definition) { d.Steps[0].Args["branch"] = "${params.unknown}" },
		func(d *Definition) { d.Steps[0].Args["branch"] = "feature/${params.branch}" },
		func(d *Definition) { d.Steps[0].Args["repository"] = "relative" },
		func(d *Definition) { d.Steps[0].Args["branch"] = "--unsafe" },
		func(d *Definition) { d.Steps[2].Args["environment"] = map[string]string{"secret": "hidden"} },
		func(d *Definition) {
			d.Parameters["number"] = Parameter{Type: "integer"}
			d.Steps[0].Args["branch"] = "${params.number}"
		},
		func(d *Definition) { d.Steps = append(d.Steps, Step{Action: "pane.hide", As: "tree"}) },
		func(d *Definition) { d.Steps[0].Args["base"] = "-unsafe" },
	} {
		d := fixtureDefinition()
		change(&d)
		calls := 0
		out := Run(context.Background(), "run", d, map[string]string{"branch": "feature"}, 1, func(context.Context, Call) (json.RawMessage, error) { calls++; return json.RawMessage(`{}`), nil }, nil)
		if out.Error == "" || calls != 0 {
			t.Fatalf("invalid workflow executed: calls=%d error=%q definition=%+v", calls, out.Error, d)
		}
	}
}
func TestParametersSelectorsAndAcknowledgedResults(t *testing.T) {
	d := fixtureDefinition()
	ids := []string{}
	actions := []string{}
	out := Run(context.Background(), "run", d, map[string]string{"branch": "feature-a"}, 1, func(ctx context.Context, c Call) (json.RawMessage, error) {
		ids = append(ids, c.ID)
		actions = append(actions, c.Action)
		var args map[string]any
		_ = json.Unmarshal(c.Args, &args)
		if c.Action == "workspace.create" && args["branch"] != "feature-a" {
			t.Fatal("parameter not substituted")
		}
		if c.Action == "workspace.open" && args["workspace_id"] != "created-tree" {
			t.Fatal("result selector lost identity")
		}
		return json.RawMessage(`{"workspace_id":"created-tree","path":"/tree","terminal_id":"test-terminal"}`), nil
	}, nil)
	if out.Error != "" || out.Completed != 3 || !reflect.DeepEqual(ids, []string{"run-0-0", "run-0-1", "run-0-2"}) {
		t.Fatal(out, ids)
	}
	if len(out.Results) != 2 || len(actions) != 3 {
		t.Fatal("named results missing")
	}
}
func TestFailureAndLostAcknowledgementStopWithoutRetry(t *testing.T) {
	for _, errText := range []string{"reply lost; delivery uncertain", "branch exists", "stale revision"} {
		calls := 0
		out := Run(context.Background(), "run", fixtureDefinition(), map[string]string{"branch": "feature"}, 1, func(context.Context, Call) (json.RawMessage, error) {
			calls++
			if calls == 2 {
				return nil, fmt.Errorf("%s", errText)
			}
			return json.RawMessage(`{"workspace_id":"retained","path":"/retained"}`), nil
		}, nil)
		if calls != 2 || out.Completed != 1 || out.Error != errText || len(out.Results) != 1 {
			t.Fatal("failed step retried or prior results lost", out, calls)
		}
	}
}
func TestCancelDoesNotRunQueuedStepsOrCompensate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	out := Run(ctx, "run", fixtureDefinition(), map[string]string{"branch": "feature"}, 1, func(context.Context, Call) (json.RawMessage, error) {
		calls++
		cancel()
		return json.RawMessage(`{"workspace_id":"kept","path":"/kept"}`), nil
	}, nil)
	if calls != 1 || out.Completed != 1 || !strings.Contains(out.Error, "canceled") || len(out.Results) != 1 {
		t.Fatal(out, calls)
	}
}
func TestFrozenDefinitionAndProgressSnapshots(t *testing.T) {
	d := fixtureDefinition()
	var snapshots []Outcome
	out := Run(context.Background(), "run", d, map[string]string{"branch": "feature"}, 1, func(ctx context.Context, c Call) (json.RawMessage, error) {
		d.Steps[1].Action = "terminal.input"
		return json.RawMessage(`{"workspace_id":"kept","path":"/kept","terminal_id":"test"}`), nil
	}, func(o Outcome) { snapshots = append(snapshots, o) })
	if out.Error != "" || out.Completed != 3 || len(snapshots[0].Results) != 0 {
		t.Fatal("definition or previous progress changed", out)
	}
}
func TestBoundedRepeatAndMissingDynamicOutput(t *testing.T) {
	d := Definition{Version: 1, Steps: []Step{{Action: "pane.zoom"}}}
	for _, repeat := range []int{0, 17, 3} {
		calls := 0
		out := Run(context.Background(), "run", d, nil, repeat, func(context.Context, Call) (json.RawMessage, error) {
			calls++
			return json.RawMessage(`{"workspace_id":"tree"}`), nil
		}, nil)
		if repeat == 3 {
			if calls != 3 || out.Error != "" {
				t.Fatal(out, calls)
			}
		} else if calls != 0 || out.Error == "" {
			t.Fatal("unbounded repeat")
		}
	}
	calls := 0
	out := Run(context.Background(), "run", fixtureDefinition(), map[string]string{"branch": "feature"}, 1, func(context.Context, Call) (json.RawMessage, error) { calls++; return json.RawMessage(`{}`), nil }, nil)
	if calls != 1 || out.Completed != 1 || out.Error == "" {
		t.Fatal("missing selector result was guessed", out)
	}
}

func TestParameterizedDomainErrorsAreRejectedBeforeFirstEffect(t *testing.T) {
	d := Definition{Version: 1, Parameters: map[string]Parameter{"ratio": {Type: "integer"}}, Steps: []Step{{Action: "pane.zoom"}, {Action: "layout.resize", Args: map[string]any{"axis": "columns", "ratio": "${params.ratio}"}}}}
	calls := 0
	out := Run(context.Background(), "run", d, map[string]string{"ratio": "100"}, 1, func(context.Context, Call) (json.RawMessage, error) { calls++; return json.RawMessage(`{}`), nil }, nil)
	if out.Error == "" || calls != 0 {
		t.Fatal("late parameter validation caused effects", out, calls)
	}
}
func TestParameterDataIsNeverReinterpretedAsAnotherSelector(t *testing.T) {
	d := fixtureDefinition()
	d.Steps = d.Steps[:1]
	value := "feature/${params.not_a_parameter}"
	out := Run(context.Background(), "run", d, map[string]string{"branch": value}, 1, func(ctx context.Context, c Call) (json.RawMessage, error) {
		var a CreateArgs
		_ = json.Unmarshal(c.Args, &a)
		if a.Branch != value {
			t.Fatal("parameter evaluated as syntax", a.Branch)
		}
		return json.RawMessage(`{"workspace_id":"tree","path":"/tree"}`), nil
	}, nil)
	if out.Error != "" || out.Completed != 1 {
		t.Fatal(out)
	}
}
func TestTerminalIdentityCanReferenceAcknowledgedProgramResult(t *testing.T) {
	d := fixtureDefinition()
	d.Steps = append(d.Steps, Step{Action: "terminal.focus", Args: map[string]any{"terminal_id": "${steps.tests.terminal_id}"}})
	out := Run(context.Background(), "run", d, map[string]string{"branch": "feature"}, 1, func(ctx context.Context, c Call) (json.RawMessage, error) {
		if c.Action == "terminal.focus" {
			var a TerminalArgs
			_ = json.Unmarshal(c.Args, &a)
			if a.TerminalID != "test-id" {
				t.Fatal("wrong terminal identity", a)
			}
		}
		return json.RawMessage(`{"workspace_id":"tree","path":"/tree","terminal_id":"test-id"}`), nil
	}, nil)
	if out.Error != "" || out.Completed != 4 {
		t.Fatal(out)
	}
}

func TestOpenPreservesExplicitTabsAndLegacyDefaultOmission(t *testing.T) {
	for _, tabs := range [][]string{nil, {"shell", "editor"}} {
		t.Run(fmt.Sprint(tabs), func(t *testing.T) {
			d := fixtureDefinition()
			if tabs != nil {
				d.Steps[1].Args["tabs"] = tabs
			}
			out := Run(context.Background(), "run", d, map[string]string{"branch": "feature"}, 1, func(ctx context.Context, c Call) (json.RawMessage, error) {
				if c.Action == "workspace.open" {
					r := Registry(func(ctx context.Context, action string, raw json.RawMessage) (json.RawMessage, error) {
						var a OpenArgs
						if err := json.Unmarshal(raw, &a); err != nil {
							t.Fatal(err)
						}
						if a.WorkspaceID != "tree" || !reflect.DeepEqual(a.Tabs, tabs) {
							t.Fatal("open changed starting tab selection", a)
						}
						return json.RawMessage(`{"workspace_id":"tree","path":"/tree"}`), nil
					})
					_, err := r.Invoke(ctx, c.Action, c.Args)
					if err != nil {
						t.Fatal(err)
					}
				}
				return json.RawMessage(`{"workspace_id":"tree","path":"/tree","terminal_id":"test"}`), nil
			}, nil)
			if out.Error != "" || out.Completed != 3 {
				t.Fatal(out)
			}
		})
	}
}

func TestInvalidStartingTabSelectionsFailBeforeCreating(t *testing.T) {
	tooMany := []string{}
	for i := 0; i < 33; i++ {
		tooMany = append(tooMany, fmt.Sprintf("program%d", i))
	}
	for _, tabs := range []any{nil, []string{}, []string{"shell", "shell"}, []string{""}, []string{"unsafe\nname"}, []any{7}, tooMany, "shell"} {
		d := fixtureDefinition()
		d.Steps[1].Args["tabs"] = tabs
		calls := 0
		out := Run(context.Background(), "run", d, map[string]string{"branch": "feature"}, 1, func(context.Context, Call) (json.RawMessage, error) {
			calls++
			return json.RawMessage(`{}`), nil
		}, nil)
		if calls != 0 || out.Error == "" {
			t.Fatalf("invalid tabs caused effects: tabs=%v calls=%d outcome=%+v", tabs, calls, out)
		}
	}
}
