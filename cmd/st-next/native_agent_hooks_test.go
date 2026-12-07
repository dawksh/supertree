package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dawksh/supertree/internal/core"
)

func testProviderStatusHooks(t *testing.T, ctx context.Context, binary, root, credential, repo, unrelated string, check func(string)) {
	t.Helper()
	bin := t.TempDir()
	for _, provider := range []string{"codex", "claude"} {
		config := exec.CommandContext(ctx, binary, "native", "agent", "hook-config", provider)
		cfg, err := config.Output()
		if err != nil {
			t.Fatal(err)
		}
		var loaded struct {
			Hooks map[string][]struct {
				Hooks []struct {
					Command string
				}
			}
		}
		if err := json.Unmarshal(cfg, &loaded); err != nil {
			t.Fatal(err)
		}
		env := nativeHookEnvironment(binary, root, credential, provider)
		runHook := func(event string, env []string, payload []byte) {
			t.Helper()
			groups := loaded.Hooks[event]
			if len(groups) != 1 || len(groups[0].Hooks) != 1 {
				t.Fatalf("%s missing %s handler", provider, event)
			}
			cmd := exec.CommandContext(ctx, "/bin/sh", "-c", groups[0].Hooks[0].Command)
			cmd.Env, cmd.Stdin = env, bytes.NewReader(payload)
			if out, err := cmd.CombinedOutput(); err != nil || len(out) != 0 {
				t.Fatalf("%s %s hook must exit silently: %q %v", provider, event, out, err)
			}
		}
		fire := func(event, kind, cwd string) {
			t.Helper()
			payload, err := json.Marshal(map[string]any{
				"hook_event_name": event, "session_id": "test-session",
				"notification_type": kind, "cwd": cwd, "prompt": "private fixture text",
			})
			if err != nil {
				t.Fatal(err)
			}
			runHook(event, env, payload)
		}
		fire("SessionStart", "", repo)
		check(core.ActivityUnknown)
		fire("UserPromptSubmit", "", unrelated)
		check(core.ActivityUnknown)
		fire("UserPromptSubmit", "", repo)
		check(core.ActivityRunning)
		if provider == "claude" {
			fire("Notification", "idle_prompt", repo)
			check(core.ActivityRunning)
			fire("Notification", "permission_prompt", repo)
		} else {
			fire("PermissionRequest", "", repo)
		}
		check(core.ActivityInput)
		fire("PostToolUse", "", repo)
		check(core.ActivityRunning)
		fire("Stop", "", repo)
		check(core.ActivityDone)
		fire("SessionEnd", "", repo)
		check(core.ActivityUnknown)
		runHook("Stop", env, []byte("{malformed"))
		runHook("Stop", env, []byte(strings.Repeat("a", nativeHookPayloadLimit+1)))
		runHook("Stop", append(env, "ST_NATIVE_HOOK_STATE="+t.TempDir()), []byte(`{"session_id":"test-session","hook_event_name":"Stop","cwd":"/tmp"}`))
		check(core.ActivityUnknown)

		// Exercise the wrapper's separate opt-in without touching an installed
		// provider or requiring a model request in CI.
		if err := os.WriteFile(filepath.Join(bin, provider), []byte("#!/bin/sh\nprintf '%s' \"${ST_NATIVE_HOOK_PROVIDER-}\"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		for _, optIn := range []bool{false, true} {
			args := []string{"native", "agent", "harness", "--grant-file", credential}
			want := ""
			if optIn {
				args = append(args, "--status-hooks")
				want = provider
			}
			cmd := exec.CommandContext(ctx, binary, append(args, "--", provider)...)
			cmd.Dir = repo
			cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "ST_NATIVE_HOOK_PROVIDER=inherited")
			if out, err := cmd.CombinedOutput(); err != nil || string(out) != want {
				t.Fatalf("%s opt-in %t: %q %v", provider, optIn, out, err)
			}
		}
	}
}
