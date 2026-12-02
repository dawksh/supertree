package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/terminal"
	"golang.org/x/sys/unix"
)

// Installation inventory is read-only and independent of control availability.
// Keep private definitions, environments, tokens and screens out of this report.
type nativeInstallationRoot struct {
	Root           string                `json:"root"`
	Present        bool                  `json:"present"`
	ControlRunning bool                  `json:"control_running"`
	Starting       bool                  `json:"starting"`
	Host           *terminal.Diagnostics `json:"host,omitempty"`
	Problem        string                `json:"problem,omitempty"`
}

func nativeInstallation(ctx context.Context, legacy, selected string, check bool, out io.Writer) error {
	registered, err := readNativeRoots(legacy)
	if err != nil {
		return fmt.Errorf("cannot inventory native roots; preserve the installation and its registry")
	}
	// An explicit override never hides the default namespace.
	roots := []string{filepath.Clean(legacy) + "-native"}
	for _, root := range append([]string{selected}, registered...) {
		root = filepath.Clean(root)
		if !slices.Contains(roots, root) {
			roots = append(roots, root)
		}
	}
	report := struct {
		Version     int                      `json:"version"`
		SafeRemoval bool                     `json:"safe_removal"`
		Roots       []nativeInstallationRoot `json:"roots"`
	}{Version: 1, SafeRemoval: true, Roots: []nativeInstallationRoot{}}
	for _, root := range roots {
		r := nativeInstallationRoot{Root: root}
		if err := nativeRegistryScope(root); err != nil {
			r.Problem = "Native root is outside the isolated runner."
		} else if info, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
			// Missing roots are not created by inspection.
		} else if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			r.Problem = "Native root cannot be inspected safely."
		} else if stat, ok := info.Sys().(*syscall.Stat_t); !ok || stat.Uid != uint32(os.Getuid()) || info.Mode().Perm()&0077 != 0 {
			r.Problem = "Native root must be private and owned by you."
		} else {
			r.Present = true
			for _, lock := range []string{filepath.Join(root, "next", "startup.lock"), filepath.Join(root, "native-host", "startup.lock")} {
				held, e := nativeInstallationLock(lock)
				if e != nil {
					r.Problem = "Startup lock cannot be inspected safely."
				}
				r.Starting = r.Starting || held
			}
			r.ControlRunning, err = rpc.Running(root)
			if err != nil {
				r.Problem = "Control lock cannot be inspected safely."
			}
			hostDir := filepath.Join(root, "native-host")
			if _, err := os.Lstat(hostDir); err == nil {
				d, err := terminal.Diagnose(ctx, hostDir)
				if err != nil {
					r.Problem = "Host cannot be inspected safely; preserve its matching client."
				} else {
					r.Host = &d
					if d.Journal == "invalid" {
						r.Problem = "Receipt state needs investigation; preserve its matching client."
					}
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				r.Problem = "Host directory cannot be inspected safely."
			}
		}
		if r.Starting || r.ControlRunning || r.Problem != "" || (r.Host != nil && (r.Host.Running || r.Host.Reachable || len(r.Host.Pending) > 0)) {
			report.SafeRemoval = false
		}
		report.Roots = append(report.Roots, r)
	}
	if err := json.NewEncoder(out).Encode(report); err != nil {
		return err
	}
	if check && !report.SafeRemoval {
		return fmt.Errorf("native hosts are running or uncertain; preserve clients/state, stop programs and native control explicitly before opting out or uninstalling")
	}
	return nil
}

// Only probe an existing lock. No creation, process signalling or PID inference.
func nativeInstallationLock(path string) (bool, error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	f := os.NewFile(uintptr(fd), "installation-lock")
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	s, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || s.Uid != uint32(os.Getuid()) || info.Mode().Perm()&0077 != 0 || s.Nlink != 1 {
		return false, fmt.Errorf("unsafe lifecycle lock")
	}
	err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
		return true, nil
	}
	return false, err
}
