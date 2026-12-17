package terminal

import (
	"context"
	"encoding/json"
	"image/color"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestScreenRunsRoundTripPreservesEveryCellAndSnapshotIdentity(t *testing.T) {
	frame := Screen{Binding: 8, HostEpoch: "epoch", TerminalID: "terminal", Generation: 3, Sequence: 42, Geometry: 5, Columns: 12, Height: 18, CursorX: 5, CursorY: 6, CursorHidden: true, CursorShape: 2, CursorBlink: true, AltScreen: true, MouseTracking: true, OutputBytes: 8192, GraphemeOverflows: 7, InputError: "retained input error"}
	frame.Cells = make([]Cell, frame.Columns*frame.Height)
	for i := range frame.Cells {
		frame.Cells[i] = Cell{Text: " ", Width: 1, BG: &color.RGBA{R: 4, G: 5, B: 6, A: 255}}
	}
	frame.Cells[0] = Cell{Text: "👩‍💻", Width: 2, FG: &color.RGBA{R: 1, G: 2, B: 3, A: 255}, Attrs: 255, Underline: 3, UnderlineColor: &color.RGBA{R: 9, A: 255}}
	frame.Cells[1] = Cell{}
	frame.Cells[2] = Cell{Text: "é", Width: 1}
	frame.Cells[3] = Cell{Text: "界", Width: 2}
	frame.Cells[4] = Cell{}
	frame.Cells[5] = Cell{Text: " ", Width: 1, FG: &color.RGBA{}}
	frame.Cells[6] = Cell{Text: " ", Width: 1, FG: &color.RGBA{}}
	frame.Cells[7] = Cell{Text: " ", Width: 1, BGIndex: 1}
	frame.Cells[8] = Cell{Text: " ", Width: 1, BGIndex: firstBasicColor}
	frame.Cells[9] = Cell{Text: " ", Width: 1, BGIndex: firstBasicColor, UnderlineIndex: 256}
	info := Info{TerminalID: frame.TerminalID, Generation: frame.Generation, HostEpoch: frame.HostEpoch}
	rebuilt := make([]Cell, len(frame.Cells))
	chunks := 0
	err := sendSnapshotEncoded(func(packet Response) error {
		// Exercise the actual JSON representation, not just in-memory values.
		wire, err := json.Marshal(packet)
		if err != nil {
			return err
		}
		var received Response
		if err = json.Unmarshal(wire, &received); err != nil {
			return err
		}
		f := received.Screen
		if f.Binding != frame.Binding || f.HostEpoch != frame.HostEpoch || f.TerminalID != frame.TerminalID || f.Generation != frame.Generation || f.Sequence != frame.Sequence || f.Geometry != frame.Geometry || f.CursorX != frame.CursorX || f.CursorY != frame.CursorY || f.CursorHidden != frame.CursorHidden || f.CursorShape != frame.CursorShape || f.CursorBlink != frame.CursorBlink || f.AltScreen != frame.AltScreen || f.OutputBytes != frame.OutputBytes || f.GraphemeOverflows != frame.GraphemeOverflows || f.InputError != frame.InputError {
			t.Fatal("screen encoding changed authoritative snapshot metadata")
		}
		if !f.MouseTracking {
			t.Fatal("screen encoding lost mouse tracking")
		}
		if received.Event != "snapshot_chunk" {
			if f.Runs != nil || len(f.Cells) != 0 {
				t.Fatal("snapshot metadata unexpectedly included cell data")
			}
			return nil
		}
		chunks++
		if f.Runs == nil || len(f.Cells) != 0 {
			t.Fatal("sparse grid did not use negotiated runs")
		}
		return copyScreenChunk(rebuilt[f.Row*f.Columns:(f.Row+f.Rows)*f.Columns], f, true)
	}, frame, info, true)
	if err != nil || chunks != 2 || !reflect.DeepEqual(rebuilt, frame.Cells) {
		t.Fatal("compressed snapshot changed cells or chunk coverage", chunks, err)
	}
	// Equal values in distinct optional color pointers may share a run. Nil
	// colors, explicit black/transparent colors and styled blanks stay distinct.
	if !sameCell(frame.Cells[5], frame.Cells[6]) || sameCell(Cell{Text: " ", Width: 1}, frame.Cells[5]) || sameCell(Cell{Text: " ", Width: 1}, frame.Cells[10]) {
		t.Fatal("optional color distinctions were lost")
	}
}

func TestScreenRunsRejectMalformedBeforeChangingDestination(t *testing.T) {
	valid := Cell{Text: "x", Width: 1}
	tests := []struct {
		name    string
		frame   Screen
		allowed bool
	}{
		{"unnegotiated", Screen{Runs: []CellRun{{Count: 4, Cell: valid}}}, false},
		{"mixed", Screen{Cells: []Cell{valid}, Runs: []CellRun{{Count: 4, Cell: valid}}}, true},
		{"empty", Screen{Runs: []CellRun{}}, true},
		{"zero", Screen{Runs: []CellRun{{Count: 0, Cell: valid}}}, true},
		{"negative", Screen{Runs: []CellRun{{Count: -1, Cell: valid}}}, true},
		{"overflow", Screen{Runs: []CellRun{{Count: math.MaxInt, Cell: valid}}}, true},
		{"short", Screen{Runs: []CellRun{{Count: 3, Cell: valid}}}, true},
		{"long", Screen{Runs: []CellRun{{Count: 3, Cell: valid}, {Count: 2, Cell: valid}}}, true},
		{"many", Screen{Runs: []CellRun{{Count: 1}, {Count: 1}, {Count: 1}, {Count: 1}, {Count: 1}}}, true},
		{"wide", Screen{Runs: []CellRun{{Count: 4, Cell: Cell{Width: 3}}}}, true},
		{"negative width", Screen{Runs: []CellRun{{Count: 4, Cell: Cell{Width: -1}}}}, true},
		{"invalid palette index", Screen{Runs: []CellRun{{Count: 4, Cell: Cell{BGIndex: lastBasicColor + 1}}}}, true},
		{"oversized text", Screen{Runs: []CellRun{{Count: 4, Cell: Cell{Text: strings.Repeat("x", 257)}}}}, true},
		{"plain count", Screen{Cells: []Cell{valid}}, true},
		{"plain width", Screen{Cells: []Cell{valid, valid, valid, {Width: 3}}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			destination := []Cell{{Text: "keep"}, {Text: "all"}, {Text: "old"}, {Text: "cells"}}
			before := append([]Cell(nil), destination...)
			err := copyScreenChunk(destination, &tt.frame, tt.allowed)
			assertCode(t, err, "protocol_mismatch")
			if !reflect.DeepEqual(destination, before) {
				t.Fatal("invalid chunk changed a pending frame before full validation")
			}
		})
	}
	for _, n := range []int{0, MaxColumns*16 + 1} {
		err := copyScreenChunk(make([]Cell, n), &Screen{Runs: []CellRun{{Count: n, Cell: valid}}}, true)
		assertCode(t, err, "protocol_mismatch")
	}
}

func TestScreenRunsDenseChunksKeepOriginalCells(t *testing.T) {
	cells := make([]Cell, 8)
	for i := range cells {
		cells[i] = Cell{Text: string(rune('a' + i)), Width: 1}
	}
	if runs := encodeCellRuns(cells); runs != nil {
		t.Fatal("dense chunk unexpectedly expanded into runs")
	}
	destination := make([]Cell, len(cells))
	if err := copyScreenChunk(destination, &Screen{Cells: cells}, true); err != nil || !reflect.DeepEqual(destination, cells) {
		t.Fatal("negotiated client could not read original dense cells", err)
	}
}

func TestScreenRunsRemainAbsentForUnnegotiatedClient(t *testing.T) {
	dir, _, launch, _ := attachFixture(t, "exec cat")
	conn, status, err := dialHost(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	request := Request{Version: ProtocolVersion, Namespace: status.Namespace, Epoch: status.Epoch, Op: "attach", Target: &Target{launch.TerminalID, launch.Generation}, ReadOnly: true}
	if err := writeFrame(conn, request); err != nil {
		t.Fatal(err)
	}
	chunks := 0
	for {
		var response map[string]json.RawMessage
		if err := readFrame(conn, &response, MaxMessage); err != nil {
			t.Fatal(err)
		}
		var event string
		_ = json.Unmarshal(response["event"], &event)
		if wire, ok := response["screen"]; ok {
			var screen map[string]json.RawMessage
			if err := json.Unmarshal(wire, &screen); err != nil {
				t.Fatal(err)
			}
			if _, exists := screen["runs"]; exists {
				t.Fatal("new host sent unknown screen field to an unnegotiated client")
			}
			if event == "snapshot_chunk" {
				chunks++
				var cells []Cell
				if err := json.Unmarshal(screen["cells"], &cells); err != nil || len(cells) == 0 {
					t.Fatal("original screen cells were not provided", err)
				}
			}
		}
		if event == "snapshot_end" {
			break
		}
	}
	if chunks == 0 {
		t.Fatal("no original snapshot chunks received")
	}
}

func TestMalformedScreenRunsNeverPublishPartialSnapshot(t *testing.T) {
	for _, kind := range []string{"overflow", "metadata", "unnegotiated"} {
		t.Run(kind, func(t *testing.T) {
			dir := privateTestDir(t)
			canonical, _ := privateDir(dir, false)
			endpoint, err := listen(canonical)
			if err != nil {
				t.Fatal(err)
			}
			defer endpoint.Close()
			done := make(chan struct{})
			go func() {
				defer close(done)
				conn, err := endpoint.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
				var request Request
				if readFrame(conn, &request, MaxRequest) != nil {
					return
				}
				status := Status{Version: ProtocolVersion, Namespace: namespace(canonical), Epoch: "fixture", Capabilities: []string{"screen-stream-v1"}}
				if kind != "unnegotiated" {
					status.Capabilities = append(status.Capabilities, "screen-runs-v1")
				}
				if writeFrame(conn, Response{Status: &status}) != nil || readFrame(conn, &request, MaxRequest) != nil {
					return
				}
				info := Info{TerminalID: "fixture", Generation: 1, HostEpoch: status.Epoch, State: "running"}
				if writeFrame(conn, Response{Event: "attached", Attached: &Attached{Info: info, ReadOnly: true}}) != nil {
					return
				}
				frame := Screen{HostEpoch: status.Epoch, TerminalID: info.TerminalID, Generation: 1, Sequence: 1, Geometry: 1, Columns: 4, Height: 4, Rows: 4}
				if kind == "metadata" {
					frame.Runs = []CellRun{{Count: 16, Cell: Cell{Text: "x", Width: 1}}}
				}
				if writeFrame(conn, Response{Event: "snapshot_begin", Screen: &frame, Info: &info}) != nil {
					return
				}
				frame.Runs = []CellRun{{Count: math.MaxInt, Cell: Cell{Text: "x", Width: 1}}}
				_ = writeFrame(conn, Response{Event: "snapshot_chunk", Screen: &frame})
				frame.Runs = nil
				_ = writeFrame(conn, Response{Event: "snapshot_end", Screen: &frame})
				var closed Request
				_ = readFrame(conn, &closed, MaxRequest)
			}()
			a, err := DialAttachment(context.Background(), dir, Target{"fixture", 1}, true)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			select {
			case _, ok := <-a.Snapshots():
				if ok {
					t.Fatal("malformed run data published a partial snapshot")
				}
			case <-a.Done():
			case <-time.After(4 * time.Second):
				t.Fatal("malformed screen stream was not rejected")
			}
			assertCode(t, a.Err(), "protocol_mismatch")
			a.Close()
			select {
			case <-done:
			case <-time.After(4 * time.Second):
				t.Fatal("malformed stream fixture did not close")
			}
		})
	}
}
