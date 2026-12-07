package muxui

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/rpc"
)

func (u *workspaceUI) openAgentHandoff() {
	id := u.workspace
	u.loadPicker("Agent handoff", func(ctx context.Context) (func(), error) {
		args, _ := json.Marshal(core.InspectArgs{WorkspaceID: id})
		raw, err := rpc.Call(ctx, u.socket, "agent.handoff.inspect", args, rpc.Meta{Actor: "native-ui"})
		var handoff core.AgentHandoff
		if err == nil {
			err = json.Unmarshal(raw, &handoff)
		}
		return func() { u.showAgentHandoff(handoff, nil) }, err
	})
}

func (u *workspaceUI) showAgentHandoff(result core.AgentHandoff, err error) {
	if err != nil {
		u.message = err.Error()
		return
	}
	h := result.Handoff
	if h == nil {
		u.message = "No agent handoff for this worktree"
		return
	}
	u.message = ""
	items := []menuItem{
		{label: "Summary", detail: h.Summary},
		{label: "Task", detail: h.Intent},
		{label: "Continue", detail: h.Continue},
	}
	switch h.Mode {
	case "provider_subagent":
		items = append(items, menuItem{label: "Run mode", detail: "Provider subagent"})
	case "independent_terminal":
		items = append(items, menuItem{label: "Run mode", detail: "Independent terminal"}, menuItem{label: "Launch request", detail: h.LaunchRequestID})
	case "direct":
		items = append(items, menuItem{label: "Run mode", detail: "Direct work"})
	}
	for _, group := range []struct {
		label string
		lines []string
	}{
		{"Changed files", h.ChangedFiles}, {"Commits", h.Commits},
		{"Checks", h.Checks}, {"Blockers", h.Blockers},
	} {
		if len(group.lines) > 0 {
			items = append(items, menuItem{label: group.label, detail: strings.Join(group.lines, "\n")})
		}
	}
	if h.Provider != "" {
		detail := h.Provider
		if h.ContinuationID != "" {
			detail += "\n" + h.ContinuationID
		}
		items = append(items, menuItem{label: "Provider", detail: detail})
	}
	u.menu = &picker{title: "Agent handoff", items: items, inspect: true}
}
