package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/rpc"
)

const nativeHookPayloadLimit = 1 << 20

type nativeHookEvent struct {
	Name         string `json:"hook_event_name"`
	SessionID    string `json:"session_id"`
	Directory    string `json:"cwd"`
	Notification string `json:"notification_type"`
	AgentID      string `json:"agent_id"`
}

func nativeHookEnvironment(executable, root, credential, provider string) []string {
	return append(withoutNativeHookEnvironment(),
		"ST_NATIVE_HOOK_BIN="+executable,
		"ST_NATIVE_HOOK_STATE="+root,
		"ST_NATIVE_HOOK_GRANT="+credential,
		"ST_NATIVE_HOOK_PROVIDER="+provider,
		"ST_NATIVE_HOOK_RUN="+rand.Text(),
	)
}

func withoutNativeHookEnvironment() []string {
	return slices.DeleteFunc(os.Environ(), func(entry string) bool { return strings.HasPrefix(entry, "ST_NATIVE_HOOK_") })
}

func nativeHookConfig(args []string, out io.Writer) error {
	if len(args) != 1 || (args[0] != "codex" && args[0] != "claude") {
		return fmt.Errorf("usage: st native agent hook-config <codex|claude>")
	}
	type handler struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	type group struct {
		Matcher string    `json:"matcher,omitempty"`
		Hooks   []handler `json:"hooks"`
	}
	hooks := make(map[string][]group)
	command := `if [ -n "${ST_NATIVE_HOOK_BIN:-}" ]; then exec "$ST_NATIVE_HOOK_BIN" native agent hook; fi`
	events := []string{"SessionStart", "UserPromptSubmit", "PermissionRequest", "PostToolUse", "Stop", "SessionEnd"}
	if args[0] == "codex" {
		events = append(events, "Interrupt")
	} else {
		events = append(events, "Notification", "PostToolUseFailure")
	}
	for _, event := range events {
		entry := group{Hooks: []handler{{Type: "command", Command: command, Timeout: 1}}}
		if event == "Notification" {
			entry.Matcher = "permission_prompt|elicitation_dialog|elicitation_url_dialog"
		}
		hooks[event] = []group{entry}
	}
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(map[string]any{"hooks": hooks})
}

func nativeHookState(provider string, event nativeHookEvent) string {
	if event.SessionID == "" || event.Directory == "" || event.AgentID != "" || (provider != "codex" && provider != "claude") {
		return ""
	}
	switch event.Name {
	case "UserPromptSubmit", "PostToolUse", "PostToolUseFailure":
		return core.ActivityRunning
	case "PermissionRequest":
		return core.ActivityInput
	case "Notification":
		if provider == "claude" {
			switch event.Notification {
			case "permission_prompt", "elicitation_dialog", "elicitation_url_dialog":
				return core.ActivityInput
			}
		}
	case "Stop":
		return core.ActivityDone
	case "SessionStart", "SessionEnd", "Interrupt":
		return core.ActivityUnknown
	}
	return ""
}

// Observation is best effort. The hook emits no provider decision or context,
// even if the daemon is stopped, the grant was revoked or input is malformed.
func reportNativeHook(ctx context.Context, input io.Reader) {
	root, file, run := os.Getenv("ST_NATIVE_HOOK_STATE"), os.Getenv("ST_NATIVE_HOOK_GRANT"), os.Getenv("ST_NATIVE_HOOK_RUN")
	if root == "" || file == "" || run == "" {
		return
	}
	payload, err := io.ReadAll(io.LimitReader(input, nativeHookPayloadLimit+1))
	if err != nil || len(payload) > nativeHookPayloadLimit {
		return
	}
	var event nativeHookEvent
	if json.Unmarshal(payload, &event) != nil {
		return
	}
	provider := os.Getenv("ST_NATIVE_HOOK_PROVIDER")
	state := nativeHookState(provider, event)
	if state == "" {
		return
	}
	token, err := readNativeCredential(file)
	if err != nil {
		return
	}
	sum := sha256.Sum256([]byte(run + "\x00" + event.SessionID))
	args, _ := json.Marshal(core.AgentActivityArgs{Source: fmt.Sprintf("%x", sum[:]), State: state, Directory: event.Directory})
	call, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	_, _ = rpc.CallNativeAgent(call, rpc.SocketPath(root), token, "agent.activity.report", args)
}
