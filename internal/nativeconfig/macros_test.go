package nativeconfig

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dawksh/supertree/internal/workflow"
)

func TestSaveWorkflowPreservesCommentsAndOtherConfiguration(t *testing.T) {
	p := filepath.Join(t.TempDir(), "native.toml")
	original := "# personal comment\nversion=1\n[bindings]\n'buffer.pick'='alt+w'\n"
	if err := os.WriteFile(p, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	d := workflow.Definition{Version: 1, Steps: []workflow.Step{{Action: "pane.zoom"}}}
	for _, name := range []string{"first", "second"} {
		if err := SaveMacro(p, name, d); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := os.ReadFile(p)
	if !strings.HasPrefix(string(data), original) {
		t.Fatal("rewrote user config")
	}
	c, err := Load(p)
	if err != nil || len(c.Macros) != 2 {
		t.Fatal(c, err)
	}
	if err = SaveMacro(p, "first", d); err == nil {
		t.Fatal("replaced existing definition")
	}
	after, _ := os.ReadFile(p)
	if string(after) != string(data) {
		t.Fatal("failed save changed file")
	}
}
func TestMacroReloadRejectsInvalidSelectorsAndUnknownActions(t *testing.T) {
	for _, text := range []string{
		"version=1\n[macros.bad]\nversion=1\n[[macros.bad.steps]]\naction='macro.replay'\n",
		"version=1\n[macros.bad]\nversion=1\n[[macros.bad.steps]]\naction='workspace.focus'\n[macros.bad.steps.args]\nworkspace_id='${steps.future.workspace_id}'\n",
		"version=1\n[keyboard]\nprofile='vim'\n",
	} {
		if _, err := Decode(strings.NewReader(text)); err == nil {
			t.Fatal("invalid workflow config accepted")
		}
	}
}

func TestSaveWorkflowRefusesSymlinkWithoutChangingTarget(t *testing.T) {
	dir := t.TempDir()
	target, link := filepath.Join(dir, "target.toml"), filepath.Join(dir, "native.toml")
	original := "# kept\nversion=1\n"
	if err := os.WriteFile(target, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	d := workflow.Definition{Version: 1, Steps: []workflow.Step{{Action: "pane.zoom"}}}
	if err := SaveMacro(link, "zoom", d); err == nil {
		t.Fatal("replaced symlinked config")
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != original {
		t.Fatal("changed symlink target", err)
	}
	if _, err := os.Readlink(link); err != nil {
		t.Fatal("removed symlink", err)
	}
}

func TestSavedWorkflowRetainsOrderedStartingTabs(t *testing.T) {
	p := filepath.Join(t.TempDir(), "native.toml")
	d := workflow.Definition{Version: 1, Steps: []workflow.Step{{Action: "workspace.open", Args: map[string]any{"workspace_id": "tree", "tabs": []string{"shell", "editor"}}}}}
	if err := SaveMacro(p, "selected", d); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if programs := workflow.Programs(c.Macros["selected"], nil); !reflect.DeepEqual(programs, []string{"shell", "editor"}) {
		t.Fatal("saving and reloading changed starting tabs", programs)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	invalid := strings.Replace(string(data), `"editor"`, `"unconfigured"`, 1)
	if _, err := Decode(strings.NewReader(invalid)); err == nil || !strings.Contains(err.Error(), "unknown program recipe") {
		t.Fatal("unconfigured starting tab accepted", err)
	}
}

func TestWorkflowProgramParameterDefaultsRemainOverridable(t *testing.T) {
	text := `version=1
[macros.parameterized]
version=1
[macros.parameterized.parameters.recipe]
type="program"
default="choose-an-installed-recipe"
[[macros.parameterized.steps]]
action="program.start"
[macros.parameterized.steps.args]
program="${params.recipe}"
`
	if _, err := Decode(strings.NewReader(text)); err != nil {
		t.Fatal("reload rejected a parameter default that the run can override", err)
	}
}
