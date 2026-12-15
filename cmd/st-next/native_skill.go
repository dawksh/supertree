package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/dawksh/supertree/internal/harness"
)

func nativeSkillCommand(args []string, out io.Writer) error {
	if len(args) == 0 {
		_, err := io.WriteString(out, harness.NativeSkill)
		return err
	}
	target := "all"
	if len(args) == 2 {
		target = args[1]
	}
	if args[0] != "install" || len(args) > 2 || (target != "all" && target != "codex" && target != "claude") {
		return fmt.Errorf("usage: st native agent skill [install [codex|claude|all]]")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	for _, provider := range []struct{ name, env string }{{"codex", "CODEX_HOME"}, {"claude", "CLAUDE_CONFIG_DIR"}} {
		if target != "all" && target != provider.name {
			continue
		}
		root := os.Getenv(provider.env)
		if root == "" {
			root = filepath.Join(home, "."+provider.name)
		}
		if !filepath.IsAbs(root) {
			return fmt.Errorf("%s must be an absolute path", provider.env)
		}
		dir := filepath.Join(root, "skills", "supertree-workspace")
		if err := installNativeSkill(dir); err != nil {
			return fmt.Errorf("install %s skill: %w", provider.name, err)
		}
		if _, err := fmt.Fprintln(out, filepath.Join(dir, "SKILL.md")); err != nil {
			return err
		}
	}
	return nil
}

// Publish the complete skill without replacing local edits or a symlink.
func installNativeSkill(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("expected a skill directory at %s", dir)
	}
	path := filepath.Join(dir, "SKILL.md")
	if info, err := os.Lstat(path); err == nil {
		if info.Mode().IsRegular() && info.Size() == int64(len(harness.NativeSkill)) {
			if data, err := os.ReadFile(path); err == nil && string(data) == harness.NativeSkill {
				return nil
			}
		}
		return fmt.Errorf("preserved existing %s; review it before replacing", path)
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".skill-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(harness.NativeSkill)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Link(tmp.Name(), path)
}
