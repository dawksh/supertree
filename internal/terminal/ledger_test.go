package terminal

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIndexedMigrationPreservesSourceAndRejectsOldHostAndCorruption(t *testing.T) {
	dir := privateTestDir(t)
	l := testLaunch(dir, "legacy", "printf SHOULD_NOT_RUN")
	r := receipt{Launch: l, Fingerprint: fingerprint(l), Info: Info{TerminalID: l.TerminalID, RequestID: l.RequestID, WorkspaceID: l.Definition.WorkspaceID, HostEpoch: "legacy_epoch", Generation: 1, State: "running", PID: 12345}}
	if err := atomicJournal(dir, journal{Version: 1, Epoch: "legacy_epoch", Receipts: map[string]receipt{l.RequestID: r}}); err != nil {
		t.Fatal(err)
	}
	original, _ := os.ReadFile(filepath.Join(dir, "receipts.json"))
	h, err := loadHost(dir)
	if err != nil {
		t.Fatal(err)
	}
	backup, _ := os.ReadFile(filepath.Join(dir, "receipts-v1.json"))
	if string(backup) != string(original) {
		t.Fatal("migration rewrote original source")
	}
	if _, err = readLegacyJournal(dir); err == nil {
		t.Fatal("old host could ignore indexed replay guards")
	}
	info, err := h.ensure(context.Background(), l, false)
	if err != nil || info.State != "lost" || info.PID != 0 || len(h.processes) != 0 {
		t.Fatal("migration adopted/replayed a process", info, err)
	}
	if got := h.inventory().ReservedBytes; got != ReservationBytes {
		t.Fatalf("lost retained definition reservation = %d, want %d", got, ReservationBytes)
	}
	h.close()
	if _, err = Diagnose(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "receipts.db")
	before, _ := os.ReadFile(file)
	f, err := os.OpenFile(file, os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteAt([]byte("not a sqlite header"), 0)
	f.Close()
	bad, _ := os.ReadFile(file)
	if string(before) == string(bad) {
		t.Fatal("corruption fixture failed")
	}
	if _, err = loadHost(dir); err == nil {
		t.Fatal("corrupt ledger was accepted")
	}
	after, _ := os.ReadFile(file)
	if string(after) != string(bad) {
		t.Fatal("failed startup rewrote corruption")
	}
}

func TestFutureLedgerAndInterruptedDowngradeFailWithoutRewriting(t *testing.T) {
	dir := privateTestDir(t)
	h, err := loadHost(dir)
	if err != nil {
		t.Fatal(err)
	}
	h.close()
	path := filepath.Join(dir, "receipts.db")
	f, err := os.OpenFile(path, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	var future [4]byte
	binary.BigEndian.PutUint32(future[:], 99)
	_, _ = f.WriteAt(future[:], 60)
	f.Close()
	before, _ := os.ReadFile(path)
	if _, err = loadHost(dir); err == nil {
		t.Fatal("future ledger accepted")
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(before) {
		t.Fatal("future ledger changed on rejection")
	}
	other := privateTestDir(t)
	h, err = loadHost(other)
	if err != nil {
		t.Fatal(err)
	}
	l := testLaunch(other, "new-history", "exec cat")
	h.mu.Lock()
	_, err = h.ensure(context.Background(), l, false)
	h.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	h.close()
	// An old binary cannot be allowed to treat a newer ledger as empty merely
	// because its marker went missing or an old source file was restored.
	if err = os.Remove(filepath.Join(other, "receipts.json")); err != nil {
		t.Fatal(err)
	}
	if _, err = loadHost(other); err == nil {
		t.Fatal("newer replay history ignored after missing marker")
	}
}

func TestReservationBudgetRejectsNewLaunchButKeepsExistingProgram(t *testing.T) {
	dir := privateTestDir(t)
	c := DefaultCapacity()
	c.Terminals = 4
	c.MemoryMiB = 64
	if err := ConfigureCapacity(context.Background(), dir, c); err != nil {
		t.Fatal(err)
	}
	h, err := loadHost(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	l := testLaunch(dir, "preserved", "exec cat")
	info, err := h.ensure(context.Background(), l, false)
	if err != nil {
		t.Fatal(err)
	}
	extra := testLaunch(dir, "over-budget", "exit 0")
	_, err = h.ensure(context.Background(), extra, false)
	assertCode(t, err, "resource_limit")
	if !strings.Contains(err.Error(), "64 MiB") || strings.Contains(err.Error(), "max_terminals") {
		t.Fatalf("wrong quota reported: %v", err)
	}
	if h.processes["preserved"].cmd.Process.Pid != info.PID {
		t.Fatal("budget denial replaced existing program")
	}
	if err = h.processes["preserved"].writeBytes([]byte("STILL_USABLE\n")); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { return strings.Contains(processText(h.processes["preserved"]), "STILL_USABLE") })
}

func TestIndexedHistoryIsCompactAndRetirementKeepsReplayGuards(t *testing.T) {
	dir := privateTestDir(t)
	h, err := loadHost(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	ctx := context.Background()
	var first Launch
	for i := 0; i < 140; i++ {
		l := testLaunch(dir, "one", "exit 0")
		l.RequestID = fmt.Sprintf("history_%d", i)
		l.Generation = int64(i + 1)
		l.Definition.Environment["PRIVATE_HISTORY_SECRET"] = strings.Repeat("secret", 100)
		if i == 0 {
			first = l
		}
		h.mu.Lock()
		_, err = h.ensure(ctx, l, i > 0)
		h.mu.Unlock()
		if err != nil {
			t.Fatal(i, err)
		}
		if err = h.processes["one"].stop(false); err != nil {
			t.Fatal(err)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.journal.Receipts) != 1 {
		t.Fatal("historical definitions remain in memory", len(h.journal.Receipts))
	}
	var definitions, receipts int
	_ = h.ledger.db.QueryRow("SELECT count(*) FROM terminals WHERE definition IS NOT NULL").Scan(&definitions)
	_ = h.ledger.db.QueryRow("SELECT count(*) FROM receipts").Scan(&receipts)
	if definitions != 1 || receipts != 140 {
		t.Fatal("lost history or retained historical definitions", definitions, receipts)
	}
	old, ok, err := h.ledger.lookup(first.RequestID)
	if err != nil || !ok || old.Launch.Definition.Environment != nil || old.Info.State != "exited" {
		t.Fatal("historical outcome differs", old.Info, err)
	}
	if err = h.retire(&Target{TerminalID: "one", Generation: 140}); err != nil {
		t.Fatal(err)
	}
	if _, err = h.ensure(ctx, first, false); err == nil {
		t.Fatal("retired request replayed")
	}
	changed := first
	changed.RequestID = "fresh_key"
	if _, err = h.ensure(ctx, changed, false); err == nil {
		t.Fatal("retired identity reused with new key")
	}
	var n int
	_ = h.ledger.db.QueryRow("SELECT count(*) FROM terminals WHERE definition IS NOT NULL").Scan(&n)
	if n != 0 || len(h.journal.Receipts) != 0 {
		t.Fatal("retirement did not release current definition")
	}
}

func TestCapacityFrozenWhileLoadedAndQuotaFailsBeforeSpawn(t *testing.T) {
	dir := privateTestDir(t)
	c := DefaultCapacity()
	c.Terminals = 64
	c.MemoryMiB = 4096
	c.Receipts = 128
	if err := ConfigureCapacity(context.Background(), dir, c); err != nil {
		t.Fatal(err)
	}
	h, err := loadHost(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	if h.capacity.Terminals != 64 {
		t.Fatal("configured capacity ignored")
	}
	// Fill indexed tombstones without retaining emulators or private definitions.
	j := journal{Version: 2, Epoch: h.journal.Epoch, Receipts: map[string]receipt{}}
	for i := 0; i < 128; i++ {
		l := testLaunch(dir, fmt.Sprintf("retired_%d", i), "exit 0")
		j.Receipts[l.RequestID] = receipt{Retired: true, Launch: l, Fingerprint: fingerprint(l), Info: Info{TerminalID: l.TerminalID, Generation: 1, RequestID: l.RequestID, WorkspaceID: l.Definition.WorkspaceID, HostEpoch: h.journal.Epoch, State: "exited"}}
	}
	if err = h.ledger.snapshot(dir, j); err != nil {
		t.Fatal(err)
	}
	l := testLaunch(dir, "over_quota", "printf DUPLICATED > forbidden")
	_, err = h.ensure(context.Background(), l, false)
	assertCode(t, err, "resource_limit")
	if _, err = os.Stat(filepath.Join(dir, "forbidden")); !os.IsNotExist(err) {
		t.Fatal("spawned over quota")
	}
	if _, ok, err := h.ledger.lookup("req_retired_0"); err != nil || !ok {
		t.Fatal("quota erased replay history", err)
	}
}

func TestConfigureCapacityRefusesLiveHostAndUnsafeFiles(t *testing.T) {
	dir, _ := testHost(t)
	c := DefaultCapacity()
	c.Terminals = 64
	c.MemoryMiB = 4096
	assertCode(t, ConfigureCapacity(context.Background(), dir, c), "host_busy")
	current, err := HostCapacity(context.Background(), dir)
	if err != nil || current.Terminals != MaxTerminals {
		t.Fatal(current, err)
	}
	other := privateTestDir(t)
	h, err := loadHost(other)
	if err != nil {
		t.Fatal(err)
	}
	h.close()
	if err = os.Symlink(filepath.Join(other, "capacity.json"), filepath.Join(other, "receipts.db-journal")); err != nil {
		t.Fatal(err)
	}
	if _, err = loadHost(other); err == nil {
		t.Fatal("unsafe SQLite sidecar accepted")
	}
	var marker journal
	b, _ := os.ReadFile(filepath.Join(other, "receipts.json"))
	_ = json.Unmarshal(b, &marker)
	if marker.Version != 2 {
		t.Fatal("unsafe startup rewrote marker")
	}
}

func TestDiskCapacityRejectsUnsafeShrinkAndCanRecoverInsufficientSetting(t *testing.T) {
	dir := privateTestDir(t)
	h, err := loadHost(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.ledger.db.Exec("CREATE TABLE padding(value BLOB); INSERT INTO padding VALUES(zeroblob(9437184))"); err != nil {
		t.Fatal(err)
	}
	h.close()
	large := DefaultCapacity()
	if err = ConfigureCapacity(context.Background(), dir, large); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, "capacity.json"))
	small := large
	small.LedgerMiB = 8
	if err = ConfigureCapacity(context.Background(), dir, small); err == nil {
		t.Fatal("accepted disk quota below existing ledger")
	}
	after, _ := os.ReadFile(filepath.Join(dir, "capacity.json"))
	if string(after) != string(before) {
		t.Fatal("failed shrink changed capacity")
	}
	// Model an old/manual setting that is already too small. Raising the quota
	// must inspect with the proposed limits instead of stranding private state.
	b, _ := json.Marshal(small)
	if err = os.WriteFile(filepath.Join(dir, "capacity.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	if err = ConfigureCapacity(context.Background(), dir, large); err != nil {
		t.Fatal("could not recover sufficient quota", err)
	}
	h, err = loadHost(dir)
	if err != nil {
		t.Fatal(err)
	}
	h.close()
}
