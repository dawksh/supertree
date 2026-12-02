package tui

import (
	"context"
	"encoding/json"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/dawksh/supertree/internal/process"
	"github.com/dawksh/supertree/internal/workspace"
)

func TestMoveKeepsSelectedDestinationIdentityThroughRefresh(t *testing.T) {
	for _, removed := range []string{"observed", "destination", "source"} {
		t.Run(removed, func(t *testing.T) {
			m, _ := fixture(t)
			m.state.Processes = []workspace.Process{
				{ID: "source", WorkspaceID: "ws_one", Name: "source", State: "running", Revision: 7},
				{ID: "observed", WorkspaceID: "ws_one", Name: "observed", Source: "observed"},
				{ID: "destination", WorkspaceID: "ws_one", Name: "destination", State: "running", Revision: 9},
			}
			m.processID = "source"
			moves := []process.MoveArgs{}
			m.options.Invoke = func(_ context.Context, name string, args any) (json.RawMessage, error) {
				if name == "process.move" {
					moves = append(moves, args.(process.MoveArgs))
				}
				return json.RawMessage(`{}`), nil
			}
			m, _ = key(m, runeKey("m"))
			m, _ = key(m, tea.KeyMsg{Type: tea.KeyDown})
			m, _ = key(m, tea.KeyMsg{Type: tea.KeyDown})
			if m.moveTargetID != "destination" {
				t.Fatal("did not select destination")
			}
			state := m.state
			state.Sequence++
			state.Processes = nil
			for _, p := range m.state.Processes {
				if p.ID != removed {
					state.Processes = append(state.Processes, p)
				}
			}
			next, _ := m.Update(stateMsg{State: state})
			m = next.(Model)
			if removed == "source" {
				if m.mode != "browse" || len(moves) != 0 {
					t.Fatal("source disappearance did not cancel move")
				}
				return
			}
			m, cmd := key(m, tea.KeyMsg{Type: tea.KeyEnter})
			if removed == "destination" {
				if cmd != nil || m.mode != "move" || len(moves) != 0 || !m.moveTargetMissing {
					t.Fatal("missing destination silently selected another target")
				}
				m, _ = key(m, tea.KeyMsg{Type: tea.KeyDown})
				m, cmd = key(m, tea.KeyMsg{Type: tea.KeyEnter})
			}
			if cmd == nil || m.mode != "working" {
				t.Fatal("valid destination did not schedule a move")
			}
			cmd()
			want := "destination"
			if removed == "destination" {
				want = "observed"
			}
			if len(moves) != 1 || moves[0].ProcessID != "source" || moves[0].TargetID != want || moves[0].ExpectedRevision != 7 {
				t.Fatal("move changed source/destination after refresh", moves)
			}
		})
	}
}
