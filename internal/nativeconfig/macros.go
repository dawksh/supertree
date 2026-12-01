package nativeconfig

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/dawksh/supertree/internal/workflow"
	"golang.org/x/sys/unix"
)

// SaveMacro appends a new table without rewriting recipes, comments or user
// formatting. Existing definitions are edited/deleted in the same TOML file and
// applied with normal reload. It refuses replacement and concurrent edits.
func SaveMacro(path, name string, def workflow.Definition) error {
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("config is a symlink; edit its target and reload")
	}
	if !workflow.ValidName(name) {
		return fmt.Errorf("use a macro name of letters, numbers, _ or -")
	}
	if err := workflow.Validate(def); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("config save is busy; retry after the other save finishes: %w", err)
	}
	defer unix.Flock(int(lock.Fd()), unix.LOCK_UN)
	original, err := os.ReadFile(path)
	missing := os.IsNotExist(err)
	if err != nil && !missing {
		return err
	}
	if missing {
		original = []byte("version = 1\n")
	}
	c, err := Decode(bytes.NewReader(original))
	if err != nil {
		return err
	}
	if _, exists := c.Macros[name]; exists {
		return fmt.Errorf("macro %s already exists; edit it in %s and reload", name, path)
	}
	var b strings.Builder
	if err = toml.NewEncoder(&b).Encode(struct {
		Macros map[string]workflow.Definition `toml:"macros"`
	}{map[string]workflow.Definition{name: def}}); err != nil {
		return err
	}
	lines := strings.Split(b.String(), "\n")
	out := append([]byte(nil), original...)
	out = append(out, '\n', '\n')
	for _, line := range lines {
		if strings.TrimSpace(line) != "[macros]" {
			out = append(out, []byte(line+"\n")...)
		}
	}
	if _, err = Decode(bytes.NewReader(out)); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".st-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if info, statErr := os.Stat(path); statErr == nil {
		if err = f.Chmod(info.Mode().Perm()); err != nil {
			return err
		}
	}
	if _, err = f.Write(out); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	current, readErr := os.ReadFile(path)
	if missing {
		if !os.IsNotExist(readErr) {
			return fmt.Errorf("config changed while saving; reload and try again")
		}
	} else if readErr != nil || !bytes.Equal(current, original) {
		return fmt.Errorf("config changed while saving; reload and try again")
	}
	return os.Rename(f.Name(), path)
}
