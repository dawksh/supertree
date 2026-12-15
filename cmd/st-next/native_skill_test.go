package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeSkillInstall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	var skill bytes.Buffer
	if err := nativeAgentCommand(context.Background(), []string{"agent", "skill"}, &skill); err != nil || skill.Len() == 0 {
		t.Fatal("skill preview", err)
	}
	install := func(args ...string) error {
		return nativeAgentCommand(context.Background(), append([]string{"agent", "skill", "install"}, args...), &bytes.Buffer{})
	}
	if err := install("unknown"); err == nil {
		t.Fatal("accepted unknown provider")
	}
	for range 2 {
		if err := install(); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".codex", ".claude"} {
		data, err := os.ReadFile(filepath.Join(home, name, "skills", "supertree-workspace", "SKILL.md"))
		if err != nil || !bytes.Equal(data, skill.Bytes()) {
			t.Fatalf("wrong %s skill: %v", name, err)
		}
	}
	custom := filepath.Join(home, "custom home")
	t.Setenv("CODEX_HOME", custom)
	t.Setenv("CLAUDE_CONFIG_DIR", "relative")
	if err := install("codex"); err != nil {
		t.Fatal(err)
	}
	if err := install("claude"); err == nil {
		t.Fatal("accepted relative install location")
	}
	path := filepath.Join(custom, "skills", "supertree-workspace", "SKILL.md")
	if err := os.WriteFile(path, []byte("local edits"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := install("codex"); err == nil {
		t.Fatal("accepted local edits")
	}
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path+".old", path); err != nil {
		t.Fatal(err)
	}
	if err := install("codex"); err == nil {
		t.Fatal("followed skill symlink")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "local edits" {
		t.Fatal("overwrote user skill", err)
	}
}
