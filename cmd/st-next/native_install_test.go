package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestNativeInstallationInventory(t *testing.T) {
	base := t.TempDir()
	legacy := filepath.Join(base, "legacy")
	selected := filepath.Join(base, "selected")
	custom := filepath.Join(legacy, "nested native")
	if err := rememberNativeRoot(legacy, custom); err != nil {
		t.Fatal(err)
	}
	check := func(wantSafe bool) string {
		t.Helper()
		var out bytes.Buffer
		err := nativeInstallation(context.Background(), legacy, selected, true, &out)
		if (err == nil) != wantSafe {
			t.Fatalf("safe=%v: %v %s", wantSafe, err, &out)
		}
		var report struct {
			Version     int                      `json:"version"`
			SafeRemoval bool                     `json:"safe_removal"`
			Roots       []nativeInstallationRoot `json:"roots"`
		}
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Version != 1 || report.SafeRemoval != wantSafe || len(report.Roots) != 3 {
			t.Fatalf("invalid report: %v %s", err, &out)
		}
		return out.String()
	}
	check(true)
	if _, err := os.Stat(selected); !os.IsNotExist(err) {
		t.Fatal("inspection created a missing namespace")
	}
	// An explicit selected root must not hide the default, registered or nested root.
	for _, root := range []string{legacy + "-native", selected, custom} {
		for _, name := range []string{"next/daemon.lock", "next/startup.lock", "native-host/startup.lock", "native-host/host.lock"} {
			path := filepath.Join(root, name)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
			if err != nil {
				t.Fatal(err)
			}
			if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
				t.Fatal(err)
			}
			check(false)
			f.Close()
			check(true)
		}
	}
	// No matching client may authorize removing corrupt or future replay state.
	host := filepath.Join(custom, "native-host")
	if err := os.WriteFile(filepath.Join(host, "receipts.json"), []byte(`{"version":999,"secret":"never-print-this"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(check(false), "never-print-this") {
		t.Fatal("inventory exposed private receipt contents")
	}
	if err := os.Remove(filepath.Join(host, "receipts.json")); err != nil {
		t.Fatal(err)
	}
	// Symlinked locks fail closed, even with no running process.
	if err := os.Remove(filepath.Join(host, "startup.lock")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(host, "host.lock"), filepath.Join(host, "startup.lock")); err != nil {
		t.Fatal(err)
	}
	check(false)
}

func TestNativeInstallationMalformedRegistry(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(nativeRootsFile(base), []byte("relative-root\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := nativeInstallation(context.Background(), base, base+"-native", true, &out); err == nil || out.Len() != 0 {
		t.Fatal("invalid registry was treated as an empty inventory")
	}
}
