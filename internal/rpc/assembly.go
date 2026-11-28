package rpc

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// CheckAssembly prevents either daemon from interpreting the other's database.
// Unmarked nonempty roots require an explicit migration rather than adoption.
func CheckAssembly(root string, native, create bool) error {
	if err := testScope(root); err != nil {
		return err
	}
	marker := filepath.Join(root, "native-v1")
	if !native {
		if _, err := os.Lstat(marker); err == nil {
			return fmt.Errorf("native state requires the native daemon")
		} else if !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if create {
		if err := PrivateDir(root); err != nil {
			return err
		}
	}
	lockFD, err := unix.Open(filepath.Join(root, ".assembly.lock"), unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	defer unix.Close(lockFD)
	if err = unix.Flock(lockFD, unix.LOCK_EX); err != nil {
		return err
	}
	fd, err := unix.Open(marker, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err == nil {
		f := os.NewFile(uintptr(fd), marker)
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() != 3 {
			return fmt.Errorf("invalid native state marker")
		}
		var b [4]byte
		n, _ := f.Read(b[:])
		if !bytes.Equal(b[:n], []byte("v1\n")) {
			return fmt.Errorf("unknown native state version")
		}
		return PrivateDir(root)
	}
	if !os.IsNotExist(err) {
		return err
	}
	if !create {
		return fmt.Errorf("native state is not initialized; start its daemon explicitly")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	if len(entries) != 1 || entries[0].Name() != ".assembly.lock" {
		return fmt.Errorf("refusing to convert an unmarked nonempty state root; select a new native root")
	}
	fd, err = unix.Open(marker, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), marker)
	defer f.Close()
	if _, err = f.WriteString("v1\n"); err != nil {
		return err
	}
	return f.Sync()
}
