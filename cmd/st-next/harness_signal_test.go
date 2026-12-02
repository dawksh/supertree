package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/term"
)

// This harness fixture keeps running after an interrupt and checks that its
// actual stdio MCP connection still works. It never calls an agent or model.
func TestHarnessSignalProviderHelper(t *testing.T) {
	dir := os.Getenv("SUPERTREE_HARNESS_SIGNAL_HELPER")
	if dir == "" {
		return
	}
	fail := func(err error) {
		_ = os.WriteFile(filepath.Join(dir, "fixture-error"), []byte(err.Error()), 0600)
		os.Exit(2)
	}
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	if os.Getenv("SUPERTREE_HARNESS_SIGNAL_RAW") == "1" {
		state, err := term.MakeRaw(int(os.Stdin.Fd()))
		if err != nil {
			fail(err)
		}
		defer term.Restore(int(os.Stdin.Fd()), state)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tool := exec.Command(os.Getenv("SUPERTREE_HARNESS_SIGNAL_BINARY"), "mcp", "--harness", "fixture")
	client := mcp.NewClient(&mcp.Implementation{Name: "signal-fixture", Version: "test"}, nil)
	connectCtx, end := context.WithTimeout(ctx, 10*time.Second)
	session, err := client.Connect(connectCtx, &mcp.CommandTransport{Command: tool}, nil)
	if err != nil {
		end()
		fail(err)
	}
	defer session.Close()
	if _, err := session.ListTools(connectCtx, nil); err != nil {
		end()
		fail(err)
	}
	end()
	if err := os.WriteFile(filepath.Join(dir, "tool-pid"), []byte(strconv.Itoa(tool.Process.Pid)), 0600); err != nil {
		fail(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "provider-pid"), []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
		fail(err)
	}
	bytes := make(chan byte, 1)
	go func() {
		var data [1]byte
		for {
			if _, err := io.ReadFull(os.Stdin, data[:]); err != nil {
				return
			}
			bytes <- data[0]
		}
	}()
	if err := os.WriteFile(filepath.Join(dir, "ready"), nil, 0600); err != nil {
		fail(err)
	}
	for {
		select {
		case <-interrupts:
		case b := <-bytes:
			if b != 3 {
				continue
			}
		}
		probe, done := context.WithTimeout(ctx, 3*time.Second)
		_, err := session.ListTools(probe, nil)
		done()
		if err != nil {
			fail(fmt.Errorf("tools disconnected after interrupt: %w", err))
		}
		file, err := os.OpenFile(filepath.Join(dir, "interrupted"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			fail(err)
		}
		_, err = file.WriteString("x")
		file.Close()
		if err != nil {
			fail(err)
		}
	}
}

func TestHarnessOwnsCookedAndRawInterruptsAndShutdownClosesTools(t *testing.T) {
	base := t.TempDir()
	binary := nativeWorkspaceBinary(t, base)
	testExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"cooked", "raw"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
			provider := "#!/bin/sh\nexec " + quote(testExe) + " -test.run '^TestHarnessSignalProviderHelper$' -- \"$@\"\n"
			if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(provider), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("ST_STATE", filepath.Join(dir, "state"))
			t.Setenv("ST_WORKTREE_ROOT", filepath.Join(dir, "trees"))
			t.Setenv("ST_NEXT_SOCKET", "")
			t.Setenv("SUPERTREE_HARNESS_SIGNAL_HELPER", dir)
			t.Setenv("SUPERTREE_HARNESS_SIGNAL_BINARY", binary)
			raw := "0"
			if mode == "raw" {
				raw = "1"
			}
			t.Setenv("SUPERTREE_HARNESS_SIGNAL_RAW", raw)
			if out, err := exec.Command("git", "-C", dir, "init", "-q", "-b", "main").CombinedOutput(); err != nil {
				t.Fatalf("git: %s %v", out, err)
			}
			t.Cleanup(func() {
				cmd := exec.Command(binary, "daemon", "stop")
				cmd.Dir = dir
				_ = cmd.Run()
			})
			cmd := exec.Command(binary, "harness", "codex")
			cmd.Dir = dir
			terminal, err := pty.Start(cmd)
			if err != nil {
				t.Fatal(err)
			}
			defer terminal.Close()
			defer syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			go io.Copy(io.Discard, terminal)
			exited := make(chan error, 1)
			go func() { exited <- cmd.Wait() }()
			waitFile := func(name string) []byte {
				t.Helper()
				deadline := time.Now().Add(12 * time.Second)
				for time.Now().Before(deadline) {
					if data, err := os.ReadFile(filepath.Join(dir, "fixture-error")); err == nil {
						t.Fatalf("harness fixture failed: %s", data)
					}
					if data, err := os.ReadFile(filepath.Join(dir, name)); err == nil && (name != "interrupted" || len(data) > 0) {
						return data
					}
					select {
					case err := <-exited:
						t.Fatalf("harness exited while waiting for %s: %v", name, err)
					case <-time.After(10 * time.Millisecond):
					}
				}
				t.Fatalf("harness did not produce %s", name)
				return nil
			}
			waitFile("ready")
			if _, err := terminal.Write([]byte{3}); err != nil {
				t.Fatal(err)
			}
			if got := string(waitFile("interrupted")); got != "x" {
				t.Fatalf("interrupt was duplicated: %q", got)
			}
			select {
			case err := <-exited:
				t.Fatalf("harness wrapper exited on Ctrl+C: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
			if data, err := os.ReadFile(filepath.Join(dir, "interrupted")); err != nil || string(data) != "x" {
				t.Fatalf("interrupt was duplicated: %q %v", data, err)
			}
			// SIGTERM cancels the wrapper context. Its provider must stop, and
			// closing the provider's stdio pipes must also terminate MCP.
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			select {
			case <-exited:
			case <-time.After(5 * time.Second):
				t.Fatal("harness wrapper ignored shutdown")
			}
			for _, name := range []string{"provider-pid", "tool-pid"} {
				data, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				pid, err := strconv.Atoi(string(data))
				if err != nil || pid <= 0 {
					t.Fatalf("invalid fixture PID: %q", data)
				}
				deadline := time.Now().Add(5 * time.Second)
				for {
					state, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "stat=").CombinedOutput()
					if strings.HasPrefix(strings.TrimSpace(string(state)), "Z") || (err != nil && len(state) == 0) {
						break
					}
					if err != nil || time.Now().After(deadline) {
						t.Fatalf("%s stayed running after shutdown: %q %v", name, state, err)
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
		})
	}
}
