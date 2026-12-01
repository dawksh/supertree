package rpc_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dawksh/supertree/internal/rpc"
)

func TestAssemblyRejectsStateOutsideIsolatedRunnerBeforeWriting(t *testing.T) {
	sandbox := t.TempDir()
	outside := t.TempDir()
	t.Setenv("SUPERTREE_TEST_SANDBOX", sandbox)
	if err := rpc.CheckAssembly(outside, true, true); err == nil {
		t.Fatal("native assembly escaped test scope")
	}
	if e, err := rpc.Listen(outside, filepath.Join(sandbox, "core.sock")); err == nil {
		e.Close()
		t.Fatal("socket isolation allowed outside database")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatal("rejected assembly modified outside state")
	}
	root := filepath.Join(sandbox, "native")
	if err := rpc.CheckAssembly(root, true, true); err != nil {
		t.Fatal(err)
	}
	if err := rpc.CheckAssembly(root, false, false); err == nil {
		t.Fatal("legacy accepted native marker")
	}
}
