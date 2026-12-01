package muxui

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
)

func decodedInput(t *testing.T, r io.Reader) []uv.Event {
	t.Helper()
	events := make(chan uv.Event, 256)
	if err := uv.NewTerminalReader(r, "xterm-256color").StreamEvents(context.Background(), events); err != nil {
		t.Fatal(err)
	}
	var result []uv.Event
	for len(events) > 0 {
		result = append(result, <-events)
	}
	return result
}

func TestFastMetaPreservesDecodedKeysAndLiteralPaste(t *testing.T) {
	var input strings.Builder
	for c := byte('0'); c <= '~'; c++ {
		if completeMetaFinal(c) {
			input.WriteByte(0x1b)
			input.WriteByte(c)
		}
	}
	input.WriteString("\x1b[200~literal \x1bq \x1bw \x1bH 界 é 👩‍💻\x1b[201~")
	want := decodedInput(t, strings.NewReader(input.String()))
	for _, size := range []int{1, 5, 4096} {
		got := decodedInput(t, &pasteReader{r: fragmented{strings.NewReader(input.String()), size}, fastMeta: true})
		if !reflect.DeepEqual(got, want) {
			if len(got) != len(want) {
				t.Fatalf("fragment size %d changed event count: got %d, want %d", size, len(got), len(want))
			}
			for i := range got {
				if !reflect.DeepEqual(got[i], want[i]) {
					t.Fatalf("fragment size %d changed event %d: got %#v, want %#v", size, i, got[i], want[i])
				}
			}
		}
	}
}

func TestFastMetaLeavesEscapeControlsAndFragmentsUntouched(t *testing.T) {
	for _, input := range []string{"\x1b", "\x1bOQ", "\x1b[1;3D", "\x1b[97;3u", "\x1b]0;literal \x1bq\a", "\x1bPpayload \x1bw\x1b\\", "\x1b(0", "\x1b界", "\x1b\t", "\x1b/"} {
		for _, size := range []int{1, 4096} {
			got, err := io.ReadAll(&pasteReader{r: fragmented{strings.NewReader(input), size}, fastMeta: true})
			if err != nil || string(got) != input {
				t.Fatalf("changed escape/control input %q/%d: %q %v", input, size, got, err)
			}
		}
	}
	got, err := io.ReadAll(&pasteReader{r: fragmented{strings.NewReader("\x1bw"), 1}, fastMeta: true})
	if err != nil || string(got) != "\x1bw" {
		t.Fatal("withheld or normalized a fragmented Meta key", string(got), err)
	}
}

func TestCompleteMetaDoesNotWaitForAmbiguityTimeout(t *testing.T) {
	input, writer := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	events, done := make(chan uv.Event, 2), make(chan error, 1)
	reader := uv.NewTerminalReader(&pasteReader{r: input, fastMeta: true}, "xterm-256color")
	reader.EscTimeout = time.Hour // completion must not depend on a timing budget.
	go func() { done <- reader.StreamEvents(ctx, events) }()
	t.Cleanup(func() {
		cancel()
		_ = writer.Close()
		_ = input.Close()
		<-done
	})
	if _, err := writer.Write([]byte("\x1bw")); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-events:
		key, ok := event.(uv.KeyPressEvent)
		if !ok || key.Code != 'w' || key.Mod != uv.ModAlt {
			t.Fatal("wrong fast Meta key", event)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("complete Meta key waited for the ambiguity timeout")
	}
}

type finalInput struct{ sent bool }

func (r *finalInput) Read(b []byte) (int, error) {
	if r.sent {
		return 0, io.EOF
	}
	r.sent = true
	return copy(b, "\x1bw"), io.EOF
}

func TestFastMetaDeliversFinalPacketBeforeEOF(t *testing.T) {
	got := decodedInput(t, &pasteReader{r: &finalInput{}, fastMeta: true})
	if len(got) != 1 {
		t.Fatal("lost final key packet", got)
	}
	key, ok := got[0].(uv.KeyPressEvent)
	if !ok || key.Code != 'w' || key.Mod != uv.ModAlt {
		t.Fatal("wrong final key", got)
	}
}

func TestFastMetaRetainsPasteAndControlGuards(t *testing.T) {
	for _, sample := range []struct {
		data  string
		err   error
		limit int
	}{
		{"\x1b[200~" + strings.Repeat("\x1bw", 1<<20) + "\x1b[201~", errPasteLimit, (64 << 10) + 12},
		{"\x1bP" + strings.Repeat("\x1bw", 8192) + "\x1b\\", errEscapeLimit, 4096},
		{"\x1b[" + strings.Repeat("1;", 8192) + "m", errEscapeLimit, 4096},
	} {
		source := strings.NewReader(sample.data)
		data, err := io.ReadAll(&pasteReader{r: source, fastMeta: true})
		if !errors.Is(err, sample.err) || len(data) > sample.limit || source.Len() != 0 {
			t.Fatalf("guard lost after normalization: bytes=%d remaining=%d err=%v", len(data), source.Len(), err)
		}
	}
}
