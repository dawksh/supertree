package terminal

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
	_ "modernc.org/sqlite"
)

// The ledger stores bounded current definitions separately from indexed compact
// outcomes. Old request fingerprints and retired terminal identities are never
// evicted to make room. Full historical argv/environment are not retained.
type receiptLedger struct {
	db       *sql.DB
	capacity Capacity
}

func (l *receiptLedger) count() (int, error) {
	var n int
	err := l.db.QueryRow("SELECT count(*) FROM receipts").Scan(&n)
	return n, err
}

func (l *receiptLedger) hasTerminal(id string) (bool, error) {
	var exists bool
	err := l.db.QueryRow("SELECT EXISTS(SELECT 1 FROM terminals WHERE id=?)", id).Scan(&exists)
	return exists, err
}

func (l *receiptLedger) commits() (uint64, error) {
	var n uint64
	err := l.db.QueryRow("SELECT value FROM metadata WHERE key='commits'").Scan(&n)
	return n, err
}
func (l *receiptLedger) isRetired(id string, generation int64) (bool, error) {
	query := "SELECT retired FROM terminals WHERE id=?"
	args := []any{id}
	if generation > 0 {
		query += " AND generation=?"
		args = append(args, generation)
	}
	var retired bool
	err := l.db.QueryRow(query, args...).Scan(&retired)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return retired, err
}

func receiptMarker(dir string) ([]byte, error) {
	f, err := openPrivate(filepath.Join(dir, "receipts.json"), unix.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxMessage+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxMessage {
		return nil, failure("invalid_state", "receipt marker exceeds bound")
	}
	return b, nil
}

// Reads only bounded current definitions for indexed state. It never advances
// an epoch, creates a database, replays a launch, or loads historical secrets.
func readJournal(dir string) (journal, error) { return readJournalFor(dir, nil) }

func readJournalFor(dir string, proposed *Capacity) (journal, error) {
	b, err := receiptMarker(dir)
	if err != nil {
		return journal{}, err
	}
	var j journal
	if b == nil {
		return j, nil
	}
	if err = decodePrivateJSON(bytes.NewReader(b), &j, MaxMessage); err != nil {
		return j, err
	}
	if j.Version != 2 {
		return readLegacyJournal(dir)
	}
	if !identifier(j.Epoch) || j.Receipts == nil || len(j.Receipts) != 0 {
		return j, failure("invalid_state", "invalid indexed receipt marker")
	}
	c := DefaultCapacity()
	if proposed != nil {
		c = *proposed
	} else {
		c, err = readCapacity(dir)
		if err != nil {
			return j, err
		}
	}
	l, err := connectLedger(dir, false, c)
	if err != nil {
		return j, err
	}
	defer l.db.Close()
	return l.current()
}

func decodePrivateJSON(r io.Reader, v any, bound int64) error {
	b, err := io.ReadAll(io.LimitReader(r, bound+1))
	if err != nil || int64(len(b)) > bound {
		return failure("invalid_state", "private JSON exceeds bound")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		return failure("invalid_state", "invalid private JSON")
	}
	return nil
}

func atomicPrivateFile(dir, name string, b []byte) error {
	if existing, err := openPrivate(filepath.Join(dir, name), unix.O_RDONLY); err == nil {
		existing.Close()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(dir, ".state-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if err == nil {
		err = f.Close()
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(dir, name))
	}
	if err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func connectLedger(dir string, writable bool, c Capacity) (*receiptLedger, error) {
	path := filepath.Join(dir, "receipts.db")
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		if f, err := openPrivate(path+suffix, unix.O_RDONLY); err == nil {
			f.Close()
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	flags, mode := unix.O_RDONLY, "ro"
	if writable {
		flags, mode = unix.O_RDWR, "rw"
	}
	f, err := openPrivate(path, flags)
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err != nil || info.Size() > c.LedgerMiB<<20 {
		f.Close()
		return nil, failure("resource_limit", "receipt ledger exceeds disk quota")
	}
	var header [64]byte
	if _, err = f.ReadAt(header[:], 0); err != nil || string(header[:16]) != "SQLite format 3\x00" || binary.BigEndian.Uint32(header[60:]) != 2 {
		f.Close()
		return nil, failure("invalid_state", "unsupported or damaged indexed receipt header")
	}
	f.Close()
	u := &url.URL{Scheme: "file", Path: path}
	q := u.Query()
	q.Set("mode", mode)
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "synchronous(FULL)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	l := &receiptLedger{db: db, capacity: c}
	var version int
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 2 {
		db.Close()
		return nil, failure("invalid_state", "unsupported or damaged indexed receipt ledger; preserve private state")
	}
	var check string
	if err = db.QueryRow("PRAGMA quick_check").Scan(&check); err != nil || check != "ok" {
		db.Close()
		return nil, failure("invalid_state", "indexed receipt ledger integrity check failed")
	}
	var broken, count int
	if err = db.QueryRow(`SELECT count(*) FROM terminals t LEFT JOIN receipts r ON r.id=t.request WHERE r.id IS NULL OR r.terminal!=t.id OR r.generation!=t.generation OR (t.retired=0 AND t.definition IS NULL) OR (t.retired=1 AND t.definition IS NOT NULL)`).Scan(&broken); err != nil || broken != 0 {
		db.Close()
		return nil, failure("invalid_state", "receipt index identity mismatch")
	}
	if err = db.QueryRow("SELECT count(*) FROM receipts").Scan(&count); err != nil || count > c.Receipts {
		db.Close()
		return nil, failure("invalid_state", "receipt count exceeds quota")
	}
	return l, nil
}

func openReceiptLedger(dir string, c Capacity) (*receiptLedger, error) {
	marker, err := receiptMarker(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var header struct {
		Version int `json:"version"`
	}
	_ = json.Unmarshal(marker, &header)
	if header.Version == 2 {
		if _, err = readJournal(dir); err != nil {
			return nil, err
		}
		return connectLedger(dir, true, c)
	}
	old, err := readLegacyJournal(dir)
	if err != nil {
		return nil, err
	}
	if !identifier(old.Epoch) {
		old.Epoch = token()
	}
	source := sha256.Sum256(marker)
	path := filepath.Join(dir, "receipts.db")
	if _, err = os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		// Build a separate file. Before the version marker is committed there
		// can be no new launches; interrupted migration is resumable only when
		// the immutable source fingerprint still matches.
		f, err := os.CreateTemp(dir, ".ledger-migration-*")
		if err != nil {
			return nil, err
		}
		tmp := f.Name()
		f.Close()
		defer os.Remove(tmp)
		dsn := (&url.URL{Scheme: "file", Path: tmp}).String()
		db, err := sql.Open("sqlite", dsn)
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1)
		_, err = db.Exec(`PRAGMA synchronous=FULL;
CREATE TABLE metadata (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE receipts (id TEXT PRIMARY KEY, terminal TEXT NOT NULL, generation INTEGER NOT NULL, fingerprint BLOB NOT NULL CHECK(length(fingerprint)=32), info TEXT NOT NULL, UNIQUE(terminal,generation));
CREATE TABLE terminals (id TEXT PRIMARY KEY, request TEXT NOT NULL, generation INTEGER NOT NULL, retired INTEGER NOT NULL, definition TEXT);
PRAGMA user_version=2;`)
		l := &receiptLedger{db: db, capacity: c}
		if err == nil {
			_, err = db.Exec("INSERT INTO metadata VALUES('source',?)", hex.EncodeToString(source[:]))
		}
		if err == nil {
			err = l.snapshot(dir, old)
		}
		closeErr := db.Close()
		if err == nil {
			err = closeErr
		}
		if err != nil {
			return nil, failure("invalid_state", "could not migrate receipt ledger; original state preserved")
		}
		if err = os.Rename(tmp, path); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	l, err := connectLedger(dir, true, c)
	if err != nil {
		return nil, err
	}
	var stored string
	if err = l.db.QueryRow("SELECT value FROM metadata WHERE key='source'").Scan(&stored); err != nil || stored != hex.EncodeToString(source[:]) {
		l.db.Close()
		return nil, failure("invalid_state", "legacy receipts changed during interrupted migration; preserve both stores")
	}
	var migrated int
	if err = l.db.QueryRow("SELECT count(*) FROM receipts").Scan(&migrated); err != nil || migrated != len(old.Receipts) {
		l.db.Close()
		return nil, failure("invalid_state", "indexed history is newer than legacy source; preserve both stores")
	}
	if len(marker) > 0 {
		backup := filepath.Join(dir, "receipts-v1.json")
		if file, err := openPrivate(backup, unix.O_RDONLY); err == nil {
			b, readErr := io.ReadAll(io.LimitReader(file, MaxMessage+1))
			file.Close()
			if readErr != nil {
				l.db.Close()
				return nil, readErr
			}
			if !bytes.Equal(b, marker) {
				l.db.Close()
				return nil, failure("invalid_state", "receipt migration backup differs")
			}
		} else if errors.Is(err, os.ErrNotExist) {
			if err = atomicPrivateFile(dir, "receipts-v1.json", marker); err != nil {
				l.db.Close()
				return nil, err
			}
		} else {
			l.db.Close()
			return nil, err
		}
	}
	// Older hosts fail closed on version 2 rather than ignoring this ledger.
	b, _ := json.Marshal(journal{Version: 2, Epoch: token(), Receipts: map[string]receipt{}})
	if err = atomicPrivateFile(dir, "receipts.json", b); err != nil {
		l.db.Close()
		return nil, err
	}
	return l, nil
}

func (l *receiptLedger) snapshot(_ string, j journal) error {
	tx, err := l.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var count int
	if err = tx.QueryRow("SELECT count(*) FROM receipts").Scan(&count); err != nil {
		return err
	}
	for id, r := range j.Receipts {
		var existing []byte
		var oldInfo string
		var oldRetired bool
		err = tx.QueryRow("SELECT r.fingerprint,r.info,t.retired FROM receipts r LEFT JOIN terminals t ON t.id=r.terminal WHERE r.id=?", id).Scan(&existing, &oldInfo, &oldRetired)
		if errors.Is(err, sql.ErrNoRows) {
			if count >= l.capacity.Receipts {
				return failure("resource_limit", "receipt quota reached; existing programs remain usable")
			}
			count++
		} else if err != nil {
			return err
		} else if !bytes.Equal(existing, r.Fingerprint[:]) {
			return failure("conflict", "receipt fingerprint differs")
		}
		info, err := json.Marshal(r.Info)
		if err != nil {
			return err
		}
		if oldInfo == string(info) && oldRetired == r.Retired {
			continue
		}
		if _, err = tx.Exec("INSERT INTO receipts VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET info=excluded.info", id, r.Info.TerminalID, r.Info.Generation, r.Fingerprint[:], string(info)); err != nil {
			return err
		}
		var definition any
		if !r.Retired {
			b, err := json.Marshal(r.Launch.Definition)
			if err != nil {
				return err
			}
			definition = string(b)
		}
		if _, err = tx.Exec(`INSERT INTO terminals VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET request=excluded.request,generation=excluded.generation,retired=excluded.retired,definition=excluded.definition WHERE terminals.retired=0 AND excluded.generation>=terminals.generation`, r.Info.TerminalID, id, r.Info.Generation, r.Retired, definition); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("INSERT INTO metadata VALUES('epoch',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", j.Epoch); err != nil {
		return err
	}
	var pages, size int64
	if err = tx.QueryRow("PRAGMA page_count").Scan(&pages); err != nil {
		return err
	}
	if err = tx.QueryRow("PRAGMA page_size").Scan(&size); err != nil {
		return err
	}
	if pages*size > l.capacity.LedgerMiB<<20 {
		return failure("resource_limit", "receipt ledger disk quota reached")
	}
	if _, err = tx.Exec("INSERT INTO metadata VALUES('commits','1') ON CONFLICT(key) DO UPDATE SET value=CAST(value AS INTEGER)+1"); err != nil {
		return err
	}
	return tx.Commit()
}

func validReceiptInfo(r receipt, id string) bool {
	if r.Info.RequestID != id || !identifier(id) || !identifier(r.Info.TerminalID) || !identifier(r.Info.WorkspaceID) || !identifier(r.Info.HostEpoch) || r.Info.Generation < 1 {
		return false
	}
	switch r.Info.State {
	case "running", "starting", "exited", "failed-to-start", "lost":
		return true
	}
	return false
}

func (l *receiptLedger) lookup(id string) (receipt, bool, error) {
	var r receipt
	var fp []byte
	var info string
	var terminalID string
	var generation int64
	err := l.db.QueryRow(`SELECT r.fingerprint,r.info,t.retired,r.terminal,r.generation FROM receipts r LEFT JOIN terminals t ON t.id=r.terminal WHERE r.id=?`, id).Scan(&fp, &info, &r.Retired, &terminalID, &generation)
	if errors.Is(err, sql.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	if len(fp) != 32 || json.Unmarshal([]byte(info), &r.Info) != nil || !validReceiptInfo(r, id) || r.Info.TerminalID != terminalID || r.Info.Generation != generation {
		return r, false, failure("invalid_state", "invalid indexed receipt outcome")
	}
	copy(r.Fingerprint[:], fp)
	r.Launch = Launch{RequestID: id, TerminalID: r.Info.TerminalID, Generation: r.Info.Generation}
	return r, true, nil
}

func (l *receiptLedger) current() (journal, error) {
	j := journal{Version: 2, Receipts: map[string]receipt{}}
	if err := l.db.QueryRow("SELECT value FROM metadata WHERE key='epoch'").Scan(&j.Epoch); err != nil {
		return j, err
	}
	rows, err := l.db.Query(`SELECT r.id,r.fingerprint,r.info,t.definition FROM terminals t JOIN receipts r ON r.id=t.request WHERE t.retired=0 ORDER BY t.id`)
	if err != nil {
		return j, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, info, definition string
		var fp []byte
		if err = rows.Scan(&id, &fp, &info, &definition); err != nil {
			return j, err
		}
		var r receipt
		if len(fp) != 32 || json.Unmarshal([]byte(info), &r.Info) != nil || !validReceiptInfo(r, id) || json.Unmarshal([]byte(definition), &r.Launch.Definition) != nil {
			return j, failure("invalid_state", "invalid current receipt")
		}
		copy(r.Fingerprint[:], fp)
		r.Launch.RequestID, r.Launch.TerminalID, r.Launch.Generation = id, r.Info.TerminalID, r.Info.Generation
		if r.Launch.Definition.Validate() != nil || fingerprint(r.Launch) != r.Fingerprint || len(j.Receipts) >= l.capacity.Terminals {
			return j, failure("invalid_state", "current receipt definition or inventory differs")
		}
		j.Receipts[id] = r
	}
	return j, rows.Err()
}

func receiptCount(dir string) (int, error) { return receiptCountFor(dir, nil) }

func receiptCountFor(dir string, proposed *Capacity) (int, error) {
	b, err := os.ReadFile(filepath.Join(dir, "receipts.json"))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var marker struct {
		Version int `json:"version"`
	}
	_ = json.Unmarshal(b, &marker)
	if marker.Version != 2 {
		j, err := readLegacyJournal(dir)
		return len(j.Receipts), err
	}
	c := DefaultCapacity()
	if proposed != nil {
		c = *proposed
	} else {
		c, err = readCapacity(dir)
		if err != nil {
			return 0, err
		}
	}
	l, err := connectLedger(dir, false, c)
	if err != nil {
		return 0, err
	}
	defer l.db.Close()
	var n int
	err = l.db.QueryRow("SELECT count(*) FROM receipts").Scan(&n)
	return n, err
}
