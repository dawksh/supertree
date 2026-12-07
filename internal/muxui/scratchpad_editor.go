package muxui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/terminal"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

type scratchpadEdit struct {
	note   core.Scratchpad
	args   core.ScratchpadArgs
	root   string
	editor terminal.Definition
}

type scratchpadDraft struct {
	dir   string
	title string
}

const scratchpadDraftFile = "scratchpad.md"

// The editor borrows the foreground TTY. The native host and its existing
// pane attachments keep running. Only a clean editor exit publishes the draft.
func (e scratchpadEdit) run(ctx context.Context, socket string, input, output *os.File) string {
	dir, lock, err := createScratchpadDraft(e.root, e.note)
	if err != nil {
		return "Could not prepare scratchpad draft: " + err.Error()
	}
	defer lock.Close()
	state, err := term.GetState(int(input.Fd()))
	if err != nil {
		return "Could not read terminal settings. Your draft is in Scratchpads"
	}
	args := append(slices.Clone(e.editor.Args), filepath.Join(dir, scratchpadDraftFile))
	cmd := exec.CommandContext(ctx, e.editor.Executable, args...)
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = e.editor.Directory, input, output, output
	for name, value := range e.editor.Environment {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	err = cmd.Run()
	restoreErr := term.Restore(int(input.Fd()), state)
	if err != nil || restoreErr != nil || ctx.Err() != nil {
		return "Editor interrupted. Recover the draft in Scratchpads"
	}
	text, err := readScratchpadDraft(dir)
	if err != nil {
		return err.Error() + ". Your draft is in Scratchpads"
	}
	if text != e.note.Text {
		saveCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		args := core.ScratchpadSave{WorkspaceID: e.args.WorkspaceID, ID: e.args.ID, ExpectedRevision: e.note.Revision, Text: text}
		var saved core.Scratchpad
		if err := scratchpadCall(saveCtx, socket, "scratchpad.save", args, &saved); err != nil {
			return err.Error() + ". Recover the draft in Scratchpads"
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return "Scratchpad saved. An extra draft remains in Scratchpads"
	}
	return "Scratchpad saved"
}

func createScratchpadDraft(root string, note core.Scratchpad) (string, *os.File, error) {
	if err := rpc.PrivateDir(filepath.Dir(root)); err != nil {
		return "", nil, err
	}
	if err := rpc.PrivateDir(root); err != nil {
		return "", nil, err
	}
	dir, err := os.MkdirTemp(root, note.ID+"-")
	if err != nil {
		return "", nil, err
	}
	lock, err := lockScratchpadDraft(dir, unix.O_CREAT|unix.O_EXCL)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, scratchpadDraftFile), []byte(note.Text), 0600)
	}
	if err != nil {
		if lock != nil {
			lock.Close()
		}
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	return dir, lock, nil
}

// Use a separate lock file because editors may replace the text file on save.
func lockScratchpadDraft(dir string, flags int) (*os.File, error) {
	fd, err := unix.Open(filepath.Join(dir, "edit.lock"), flags|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), "scratchpad-draft"), nil
}

func readScratchpadDraft(dir string) (string, error) {
	path := filepath.Join(dir, scratchpadDraftFile)
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", errors.New("Could not read the scratchpad file")
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("The scratchpad draft must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, core.ScratchpadTextLimit+1))
	if err != nil {
		return "", err
	}
	if len(data) > core.ScratchpadTextLimit {
		return "", fmt.Errorf("The scratchpad exceeds %d KiB", core.ScratchpadTextLimit>>10)
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", errors.New("The scratchpad must be UTF-8 text")
	}
	return string(data), nil
}

func listScratchpadDrafts(root string, notes []core.ScratchpadInfo) ([]scratchpadDraft, error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	titles := make(map[string]string, len(notes))
	for _, note := range notes {
		titles[note.ID] = note.Title
	}
	var drafts []scratchpadDraft
	for _, entry := range entries {
		id, _, ok := strings.Cut(entry.Name(), "-")
		if !ok || !entry.IsDir() || titles[id] == "" {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		lock, err := lockScratchpadDraft(dir, 0)
		if err != nil {
			continue
		}
		info, err := os.Lstat(filepath.Join(dir, scratchpadDraftFile))
		lock.Close()
		if err == nil && info.Mode().IsRegular() {
			drafts = append(drafts, scratchpadDraft{dir: dir, title: titles[id]})
		}
	}
	return drafts, nil
}
