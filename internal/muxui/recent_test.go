package muxui

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/workspace"
)

func TestRecentWriterKeepsLatestOrderWithoutBlockingNavigation(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	writes := make(chan []string, 1001)
	first := true
	w := newRecentWriter(func(ids []string) error {
		if first {
			first = false
			close(started)
			<-release
		}
		writes <- append([]string(nil), ids...)
		return nil
	})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(func() { unblock(); w.close() })
	w.save([]string{"first"})
	<-started
	submitted := make(chan struct{})
	go func() {
		for i := 0; i < 1000; i++ {
			w.save([]string{strconv.Itoa(i)})
		}
		close(submitted)
	}()
	select {
	case <-submitted:
	case <-time.After(time.Second):
		t.Fatal("recent-order persistence blocked navigation")
	}
	unblock()
	w.close()
	if first, last := <-writes, <-writes; !reflect.DeepEqual(first, []string{"first"}) || !reflect.DeepEqual(last, []string{"999"}) {
		t.Fatal("pending updates were not bounded to the final order", first, last)
	}
	if len(writes) != 0 {
		t.Fatal("intermediate orders were not coalesced")
	}
}

func TestRecentWriterFlushesPrivateFinalOrderOnDetach(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "recent-buffers")
	w := newRecentWriter(func(ids []string) error { return writeRecent(path, ids) })
	w.save([]string{"old", "first"})
	w.save([]string{"first", "last"})
	w.close()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "first\nlast\n" {
		t.Fatal("detach did not persist the final order", string(data), err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("recent order is not private", err)
	}
	leftovers, err := filepath.Glob(filepath.Join(dir, ".recent-buffers-*"))
	if err != nil || len(leftovers) != 0 {
		t.Fatal("temporary order file survived persistence", leftovers, err)
	}
}

func TestRecentWriterReportsFailureWithoutBlockingShutdown(t *testing.T) {
	failure := errors.New("fixture write failed")
	w := newRecentWriter(func([]string) error { return failure })
	w.save([]string{"tree"})
	w.close()
	select {
	case err := <-w.errors:
		if !errors.Is(err, failure) {
			t.Fatal("write error was lost", err)
		}
	default:
		t.Fatal("write error was not reported")
	}
}

func TestImportRecentPreservesNativeVisitsAndSkipsUnavailableTrees(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "recent-buffers")
	if err := writeRecent(path, []string{"legacy", "native-only"}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := ImportRecent(root, []string{"missing", "unmanaged", "legacy"}); err != nil {
			t.Fatal(err)
		}
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "native-only\nlegacy\nunmanaged\nmissing\n" {
		t.Fatalf("merged recent order: %q, %v", data, err)
	}
	trees := []workspace.Workspace{
		{ID: "native-only", Managed: true, State: "available"},
		{ID: "legacy", Managed: true, State: "available"},
		{ID: "unmanaged", State: "available"},
		{ID: "missing", Managed: true, State: "missing"},
	}
	if got := LastWorktree(root, trees); got != "legacy" {
		t.Fatal("wrong last worktree", got)
	}
}
