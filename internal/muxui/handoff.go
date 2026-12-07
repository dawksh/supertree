package muxui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/dawksh/supertree/internal/core"
)

func (u *workspaceUI) openAgentHandoff() {
	u.openAgentHandoffFor(u.workspace, nil)
}

func (u *workspaceUI) openAgentHandoffFor(id string, back func()) {
	u.loadPicker("Agent handoff", func(ctx context.Context) (func(), error) {
		var handoff core.AgentHandoff
		err := nativeUICall(ctx, u.socket, "agent.handoff.inspect", core.InspectArgs{WorkspaceID: id}, &handoff)
		return func() { u.showAgentHandoff(handoff, back) }, err
	})
}

func (u *workspaceUI) showAgentHandoff(result core.AgentHandoff, back func()) {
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
	if h.Scratchpad != nil {
		items = append(items, menuItem{label: "Read context scratchpad", run: func() {
			u.readHandoffScratchpad(*h.Scratchpad, func() { u.showAgentHandoff(result, back) })
		}})
	}
	if result.WorkspaceID != "" && result.WorkspaceID != u.workspace {
		items = append(items, menuItem{label: "Open worktree", run: func() {
			entries := u.worktreeEntries()
			if i := slices.IndexFunc(entries, func(e bufferEntry) bool { return e.ID == result.WorkspaceID }); i >= 0 {
				u.openWorktree(entries[i])
			} else {
				u.message = "Worktree unavailable"
			}
		}})
	}
	u.menu = &picker{title: "Agent handoff", items: items, inspect: true, back: back}
}

func (u *workspaceUI) reviewAgentWork() {
	u.loadPicker("Review agent work", func(ctx context.Context) (func(), error) {
		var reviews []core.AgentReview
		err := nativeUICall(ctx, u.socket, "agent.handoff.list", struct{}{}, &reviews)
		slices.SortFunc(reviews, func(a, b core.AgentReview) int { return strings.Compare(a.Path, b.Path) })
		return func() {
			items := make([]menuItem, 0, len(reviews))
			for _, review := range reviews {
				items = append(items, menuItem{label: review.Label, detail: review.Path, run: func() {
					u.openAgentHandoffFor(review.WorkspaceID, u.reviewAgentWork)
				}})
			}
			u.menu = &picker{title: "Review agent work", items: items, empty: "No saved handoffs"}
		}, err
	})
}

func (u *workspaceUI) readHandoffScratchpad(ref core.HandoffScratchpad, back func()) {
	u.loadPicker("Context scratchpad", func(ctx context.Context) (func(), error) {
		var note core.Scratchpad
		err := nativeUICall(ctx, u.socket, "scratchpad.read", core.ScratchpadArgs{WorkspaceID: ref.WorkspaceID, ID: ref.ID}, &note)
		return func() {
			var summary []string
			if note.Revision != ref.Revision {
				summary = []string{fmt.Sprintf("Revision %d now · handoff referenced %d", note.Revision, ref.Revision)}
			}
			u.menu = &picker{title: "Context scratchpad", items: []menuItem{{label: note.Title, detail: note.Text}}, summary: summary, inspect: true, back: back}
		}, err
	})
}
