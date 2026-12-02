package muxui

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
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
