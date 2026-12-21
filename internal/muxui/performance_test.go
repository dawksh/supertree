package muxui

import (
	"io"
	"slices"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
)

// These measure local routing/composition, excluding PTY delivery, attachment,
// physical terminal rendering and network latency. The real-PTY workload in
// cmd/st-next measures the separate end-to-end path.
func BenchmarkNativeDispatch(b *testing.B) {
	u := navigationFixture()
	nativeBenchmark(b, func(i int) {
		id := actionID("tab.1")
		if i%2 == 0 {
			id = "tab.2"
		}
		u.dispatch(id)
	})
}

func BenchmarkNativeCompose(b *testing.B) {
	u, _ := visualFixture(b, 120, 36, "terminal")
	u.outer.screen = uv.NewTerminalScreen(io.Discard, uv.Environ{"TERM=xterm-256color", "COLORTERM=truecolor"})
	if err := u.outer.screen.Resize(120, 36); err != nil {
		b.Fatal(err)
	}
	if err := u.paint(); err != nil {
		b.Fatal(err)
	}
	nativeBenchmark(b, func(i int) {
		u.focus = "left"
		if i%2 == 0 {
			u.focus = "right"
		}
		if err := u.paint(); err != nil {
			b.Fatal(err)
		}
	})
}

func nativeBenchmark(b *testing.B, action func(int)) {
	// Bound instrumentation memory even when run with adaptive -benchtime.
	samples := make([]time.Duration, min(b.N, 10000))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		start := time.Now()
		action(i)
		samples[i%len(samples)] = time.Since(start)
	}
	b.StopTimer()
	slices.Sort(samples)
	b.ReportMetric(float64(samples[(len(samples)*95+99)/100-1].Nanoseconds())/1e6, "p95-ms")
}

func BenchmarkPickerVisible(b *testing.B) {
	p := picker{query: "repo feature"}
	for range 200 {
		p.items = append(p.items, menuItem{label: "feature", search: "/projects/repo", meta: "running"})
	}
	for b.Loop() {
		if len(p.visible()) != len(p.items) {
			b.Fatal("unexpected picker result")
		}
	}
}
