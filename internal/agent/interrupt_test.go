package agent

import (
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/workspace"
)

type interruptProviderInput struct{ write func([]byte) }

func (i interruptProviderInput) Write(b []byte) (int, error) { i.write(b); return len(b), nil }
func (i interruptProviderInput) Close() error                { return nil }

func TestLateInterruptReplyPreservesNewActiveTurn(t *testing.T) {
	pendingInterrupt := make(chan string, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	p := &provider{pending: map[string]chan providerMessage{}, done: make(chan struct{})}
	reply := func(id string, raw string) {
		p.mu.Lock()
		ch := p.pending[id]
		p.mu.Unlock()
		select {
		case ch <- providerMessage{Result: json.RawMessage(raw)}:
		case <-ctx.Done():
		}
	}
	p.input = interruptProviderInput{write: func(data []byte) {
		var msg providerMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			panic(err)
		}
		if msg.Method == "turn/interrupt" {
			pendingInterrupt <- string(msg.ID)
		}
		if msg.Method == "turn/start" {
			reply(string(msg.ID), `{"turn":{"id":"turn-new"}}`)
		}
	}}
	w := &worker{provider: p, ctx: ctx, output: io.Discard, questions: map[string]pendingQuestion{}, options: WorkerOptions{StateFile: filepath.Join(t.TempDir(), "state.json")}, state: workerFile{Agent: workspace.Agent{ID: "agent-audit", ThreadID: "thread-audit", TurnID: "turn-old", State: "running", Capabilities: []string{"send"}}, Receipts: map[string]receipt{}}}
	interrupted := make(chan workerResponse, 1)
	go func() {
		interrupted <- w.handle(workerRequest{Method: "interrupt", ExpectedTurnID: "turn-old", Actor: "human"})
	}()
	var oldID string
	select {
	case oldID = <-pendingInterrupt:
	case <-ctx.Done():
		t.Fatal("provider never received the interrupt")
	}
	w.notification(providerMessage{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"thread-audit","turn":{"id":"turn-old","status":"interrupted"}}`)})
	sent := w.handle(workerRequest{Method: "send", DeliveryID: "delivery-new", Text: "new work", Actor: "human"})
	if sent.Error != nil {
		t.Fatal(sent.Error)
	}
	if a := w.snapshot(); a.TurnID != "turn-new" || a.State != "running" {
		t.Fatalf("new turn not started: %#v", a)
	}
	reply(oldID, `{}`)
	select {
	case got := <-interrupted:
		if got.Error != nil {
			t.Fatal(got.Error)
		}
	case <-ctx.Done():
		t.Fatal("worker never acknowledged the interrupt")
	}
	if a := w.snapshot(); a.TurnID != "turn-new" || a.State != "running" {
		t.Fatalf("old interrupt reply changed newer active turn to %s (turn=%s)", a.State, a.TurnID)
	}
}
