package nativeconfig

import (
	"os"
	"path/filepath"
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
