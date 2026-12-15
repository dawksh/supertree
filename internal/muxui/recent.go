package muxui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/dawksh/supertree/internal/workspace"
)

// Only the UI event loop submits snapshots. Keep one latest pending order while
// a previous write finishes; filesystem latency must not block key routing.
type recentWriter struct {
	updates chan []string
	errors  chan error
	done    chan struct{}
	once    sync.Once
}

func newRecentWriter(write func([]string) error) *recentWriter {
	w := &recentWriter{updates: make(chan []string, 1), errors: make(chan error, 1), done: make(chan struct{})}
	go func() {
		defer close(w.done)
		for ids := range w.updates {
			if err := write(ids); err != nil {
				select {
				case w.errors <- err:
				default:
				}
			}
		}
	}()
	return w
}

func (w *recentWriter) save(ids []string) {
	select {
	case w.updates <- ids:
		return
	default:
	}
	select {
	case <-w.updates:
	default:
	}
	// There is one producer. Either it removed the pending value above, or
	// the consumer already took it, so this send always has room.
	w.updates <- ids
}

func (w *recentWriter) close() {
	w.once.Do(func() { close(w.updates) })
	<-w.done // graceful detach persists the final submitted order.
}

func writeRecent(path string, ids []string) error {
	// A private temp file per write keeps two clients from mixing their lists.
	temp, err := os.CreateTemp(filepath.Dir(path), ".recent-buffers-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.WriteString(strings.Join(ids, "\n") + "\n")
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(temp.Name(), path)
	}
	return err
}

// ImportRecent brings newest-first legacy entries to the front without losing
// native-only visits. Native history stores the newest entry last.
func ImportRecent(root string, newest []string) error {
	if len(newest) == 0 {
		return nil
	}
	path := filepath.Join(root, "recent-buffers")
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	newest = newest[:min(len(newest), 65)]
	ids := slices.DeleteFunc(strings.Fields(string(data)), func(id string) bool { return slices.Contains(newest, id) })
	for i := len(newest) - 1; i >= 0; i-- {
		ids = append(ids, newest[i])
	}
	return writeRecent(path, ids[max(0, len(ids)-65):])
}

// WasRecent also covers imported trees that have never had a native buffer.
func WasRecent(root, id string) bool {
	data, _ := os.ReadFile(filepath.Join(root, "recent-buffers"))
	return slices.Contains(strings.Fields(string(data)), id)
}

// LastWorktree skips stale history and never selects an unmanaged checkout.
func LastWorktree(root string, trees []workspace.Workspace) string {
	data, _ := os.ReadFile(filepath.Join(root, "recent-buffers"))
	ids := strings.Fields(string(data))
	for i := len(ids) - 1; i >= 0; i-- {
		for _, w := range trees {
			if w.ID == ids[i] && w.Managed && w.State == "available" && w.Kind != "bare" {
				return w.ID
			}
		}
	}
	return ""
}

// Keep focus separate from the worktree order for compatibility with older
// clients. chooseTab validates both IDs against the current saved layout.
func (u *workspaceUI) lastSelection() string {
	data, _ := os.ReadFile(filepath.Join(filepath.Dir(u.hostDir), "last-selection"))
	ids := strings.Fields(string(data))
	if len(ids) != 3 || ids[0] != u.workspace {
		return ""
	}
	u.selections = map[string]*selection{u.workspace: {Tab: ids[1], Focus: map[string]string{ids[1]: ids[2]}}}
	return ids[1]
}

func (u *workspaceUI) saveSelection() {
	if u.readOnly || u.view == nil || u.view.Claim.WorkspaceID != u.workspace || u.tab == "" || u.focus == "" {
		return
	}
	_ = writeRecent(filepath.Join(filepath.Dir(u.hostDir), "last-selection"), []string{u.workspace, u.tab, u.focus})
}
