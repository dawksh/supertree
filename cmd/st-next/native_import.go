package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/dawksh/supertree/internal/muxui"
	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/workspace"
)

// Seed only an empty namespace. Later native visits take precedence over
// legacy recents, and an unavailable legacy listing should not block opening.
func seedNativeHistory(ctx context.Context, options workspace.Options, legacyState, socket string) {
	if !filepath.IsAbs(os.Getenv("ST_ENTRYPOINT")) {
		return
	}
	if _, err := os.Stat(filepath.Join(options.StateDir, "recent-buffers")); !os.IsNotExist(err) {
		return
	}
	if info, err := os.Stat(filepath.Join(legacyState, "recent")); err != nil || info.Size() == 0 {
		return
	}
	if err := importNativeTrees(ctx, options, legacyState, socket, io.Discard); err != nil {
		fmt.Fprintf(os.Stderr, "st native: cannot import recent worktrees: %v\n", err)
	}
}

// The shell knows how to disambiguate session names. Only the native daemon
// can resolve the corresponding paths to durable IDs (including moved trees).
func importNativeTrees(ctx context.Context, options workspace.Options, legacyState, socket string, out io.Writer) error {
	entry := os.Getenv("ST_ENTRYPOINT")
	if !filepath.IsAbs(entry) {
		return fmt.Errorf("st native import must be run through st")
	}
	recent, err := os.ReadFile(filepath.Join(legacyState, "recent"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	cmd := exec.CommandContext(ctx, entry, "_native-trees")
	cmd.Env = append(os.Environ(), "ST_WORKTREE_ROOT="+options.WorktreeRoot)
	cmd.Stderr = os.Stderr
	rows, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("list legacy worktrees: %w", err)
	}
	paths := map[string]string{}
	var snapshot workspace.Snapshot
	known := map[string]bool{}
	for _, row := range strings.Split(string(rows), "\n") {
		if row == "" {
			continue
		}
		fields := strings.Split(row, "\t")
		if len(fields) != 4 || !filepath.IsAbs(fields[2]) {
			return fmt.Errorf("invalid legacy worktree listing")
		}
		path, session := workspace.CanonicalPath(fields[2]), fields[3]
		paths[session] = path
		// One inspect discovers the whole repository. Subsequent inspections
		// automatically include repositories already remembered by this core.
		if known[path] {
			continue
		}
		options.Directory = path
		data, err := rpc.Call(ctx, socket, "workspace.inspect", json.RawMessage(`{}`), clientMeta(options))
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &snapshot); err != nil {
			return err
		}
		for _, w := range snapshot.Workspaces {
			known[w.Path] = true
		}
	}
	ids := map[string]string{}
	for _, w := range snapshot.Workspaces {
		if w.Managed && w.State == "available" && w.Kind != "bare" {
			ids[w.Path] = w.ID
		}
	}
	var order []string
	for _, session := range strings.Split(string(recent), "\n") {
		path := paths[session]
		if id := ids[path]; id != "" {
			order = append(order, id)
			delete(ids, path)
		}
	}
	if err := muxui.ImportRecent(options.StateDir, order); err != nil {
		return err
	}
	if len(order) == 0 {
		_, err = fmt.Fprintln(out, "No matching recent worktrees. Native history is unchanged.")
		return err
	}
	_, err = fmt.Fprintf(out, "Matched %d recent worktrees. Run st native to continue in the latest one.\n", len(order))
	return err
}
