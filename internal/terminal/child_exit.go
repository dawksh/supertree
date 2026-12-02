package terminal

import (
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

// One lazy process-wide SIGCHLD observer wakes all owned leader watchers. It
// never waits/reaps any child: each process still verifies its exact pinned
// leader and owns its own Wait. Coalesced/unrelated signals are harmless because
// every awakened watcher rereads authoritative status. Register before checking
// status so even a child that exits during subscription cannot be missed.
// One ten-second safety tick also wakes the watchers if a notification was
// delayed or coalesced. Sharing it avoids a separately allocated idle timer for
// every terminal. The observer lives for the host's lifetime.
var childExits struct {
	once sync.Once
	mu   sync.Mutex
	wake chan struct{}
}

func childExitEvents() <-chan struct{} {
	childExits.once.Do(func() {
		childExits.wake = make(chan struct{})
		events := make(chan os.Signal, 1)
		signal.Notify(events, syscall.SIGCHLD)
		go func() {
			ticker := time.NewTicker(10 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-events:
				case <-ticker.C:
				}
				childExits.mu.Lock()
				close(childExits.wake)
				childExits.wake = make(chan struct{})
				childExits.mu.Unlock()
			}
		}()
	})
	childExits.mu.Lock()
	defer childExits.mu.Unlock()
	return childExits.wake
}
