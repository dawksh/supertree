package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const TerminalCeiling = 128

// Capacity is frozen when a host starts. Reservations bound admission, not OS
// RSS or child memory. Existing loaded hosts retain their original capacity.
type Capacity struct {
	Version   int   `json:"version"`
	Terminals int   `json:"terminals"`
	MemoryMiB int64 `json:"memory_mib"`
	Receipts  int   `json:"receipts"`
	LedgerMiB int64 `json:"ledger_mib"`
}

func DefaultCapacity() Capacity {
	return Capacity{Version: 1, Terminals: MaxTerminals, MemoryMiB: int64(MaxTerminals) * ReservationBytes >> 20, Receipts: MaxReceipts, LedgerMiB: 128}
}

func HostCapacity(ctx context.Context, dir string) (Capacity, error) {
	if running, err := Running(dir); err != nil {
		return Capacity{}, err
	} else if running {
		hello, err := Call(ctx, dir, Request{Op: "hello"})
		if err != nil {
			return Capacity{}, err
		}
		r, err := Call(ctx, dir, Request{Op: "capacity", Epoch: hello.Status.Epoch})
		if err != nil {
			return Capacity{}, err
		}
		if r.Capacity == nil {
			return Capacity{}, failure("protocol_mismatch", "loaded host does not expose capacity")
		}
		return *r.Capacity, nil
	}
	dir, err := privateDir(dir, false)
	if err != nil {
		return Capacity{}, err
	}
	return readCapacity(dir)
}

func (c Capacity) validate() error {
	if c.Version != 1 || c.Terminals < 1 || c.Terminals > TerminalCeiling || c.MemoryMiB < 64 || c.MemoryMiB > 8192 || c.Receipts < 128 || c.Receipts > MaxReceipts || c.LedgerMiB < 8 || c.LedgerMiB > 512 {
		return failure("invalid_arguments", "capacity requires version 1, 1..128 terminals, 64..8192 memory MiB, 128..4096 receipts and 8..512 ledger MiB")
	}
	return nil
}

func readCapacity(dir string) (Capacity, error) {
	c := DefaultCapacity()
	f, err := openPrivate(filepath.Join(dir, "capacity.json"), unix.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	defer f.Close()
	if err = decodePrivateJSON(f, &c, 4096); err != nil {
		return c, failure("invalid_state", "invalid host capacity file")
	}
	return c, c.validate()
}

// StartupCapacity applies a native client's optional override only for this
// startup. Low-level host commands continue to use the saved namespace quotas.
func StartupCapacity(dir string, limit int) (Capacity, error) {
	dir, err := privateDir(dir, false)
	if err != nil {
		return Capacity{}, err
	}
	if err = testScope(dir); err != nil {
		return Capacity{}, err
	}
	c, err := readCapacity(dir)
	if err != nil {
		return Capacity{}, err
	}
	if limit != 0 {
		c.Terminals = limit
		c.MemoryMiB = int64(limit) * ReservationBytes >> 20
	}
	return c, c.validate()
}

// CheckNewTerminal is shared by client preflight and authoritative admission.
// Restarts reuse an existing reservation.
func (c Capacity) CheckNewTerminal(retained int) error {
	if retained >= c.Terminals {
		msg := fmt.Sprintf("terminal limit reached (%d, including stopped programs); release a hidden stopped terminal", c.Terminals)
		if c.Terminals < TerminalCeiling {
			msg += " or raise [host] max_terminals and restart the terminal host"
		}
		return failure("resource_limit", msg)
	}
	if int64(retained+1)*ReservationBytes > c.MemoryMiB<<20 {
		return failure("resource_limit", fmt.Sprintf("terminal memory reservation limit reached (%d MiB); release a hidden stopped terminal or increase the host memory budget", c.MemoryMiB))
	}
	return nil
}

// ConfigureCapacity never changes a loaded host or stops programs. Both host
// lifecycle locks must be available, and existing retained state must still fit.
func ConfigureCapacity(ctx context.Context, dir string, c Capacity) error {
	if err := c.validate(); err != nil {
		return err
	}
	dir, err := privateDir(dir, true)
	if err != nil {
		return err
	}
	if err = testScope(dir); err != nil {
		return err
	}
	var locks []*os.File
	defer func() {
		for _, f := range locks {
			_ = f.Close()
		}
	}()
	for _, name := range []string{"startup.lock", "host.lock"} {
		f, err := openPrivate(filepath.Join(dir, name), unix.O_CREAT|unix.O_RDWR)
		if err != nil {
			return err
		}
		locks = append(locks, f)
		if unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
			return failure("host_busy", "capacity changes require a stopped host; drain and stop its programs explicitly first")
		}
	}
	if err = checkInventory(dir, c); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	b, _ := json.Marshal(c)
	return atomicPrivateFile(dir, "capacity.json", b)
}

func checkInventory(dir string, c Capacity) error {
	j, err := readJournalFor(dir, &c)
	if err != nil {
		return err
	}
	retained := map[string]bool{}
	for _, r := range j.Receipts {
		if !r.Retired {
			retained[r.Info.TerminalID] = true
		}
	}
	if len(retained) > c.Terminals || int64(len(retained))*ReservationBytes > c.MemoryMiB<<20 {
		return failure("resource_limit", fmt.Sprintf("%d terminals, including stopped ones, are still kept; set the terminal limit ([host] max_terminals) to at least %d, start the host, then release stopped terminals before lowering it", len(retained), len(retained)))
	}
	// For indexed journals connectLedger already checked the entire history.
	// Legacy journals hold the full history in memory.
	if len(j.Receipts) > c.Receipts {
		return failure("resource_limit", "receipt quota is smaller than existing replay history")
	}
	return nil
}
