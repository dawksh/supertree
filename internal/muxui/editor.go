package muxui

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"

	"github.com/dawksh/supertree/internal/nativeconfig"
	"github.com/dawksh/supertree/internal/terminal"
	"golang.org/x/term"
)

type foregroundEdit func(input, output *os.File) string

// Release raw mode and the input reader before handing the TTY to the
// editor. Keep the host attachments alive and restore the UI on return.
func (edit foregroundEdit) run(ctx context.Context, input, output *os.File, cleanup func()) (next *outer, closeOuter func(), message string, err error) {
	cleanup()
	message = edit(input, output)
	if ctx.Err() == nil {
		next, closeOuter, err = openOuter(ctx, input, output)
	}
	return
}

func configuredEditor(config nativeconfig.Config, workspaceID, root string) (terminal.Definition, error) {
	for _, names := range [][]string{config.TabOrder(), config.Names()} {
		for _, name := range names {
			if config.Programs[name].Role == "editor" {
				return config.Resolve(name, workspaceID, root)
			}
		}
	}
	return terminal.Definition{}, errors.New("Configure an editor recipe to open files")
}

// The editor borrows the foreground TTY. The native host and its existing
// pane attachments keep running.
func runEditor(ctx context.Context, editor terminal.Definition, input, output *os.File, extra ...string) error {
	state, err := term.GetState(int(input.Fd()))
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, editor.Executable, append(slices.Clone(editor.Args), extra...)...)
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = editor.Directory, input, output, output
	for name, value := range editor.Environment {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	err = cmd.Run()
	return errors.Join(err, term.Restore(int(input.Fd()), state), ctx.Err())
}
