package terminal

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestSlowSnapshotConsumerCoalescesWithoutDroppingProgramBytes(t *testing.T) {
	dir, status := testHost(t)
	l := testLaunch(dir, "coalescing", `stty -echo; printf 'READY\n'; while IFS= read -r line; do printf '%s\n' "$line"; done`)
	info := mustCall(t, dir, Request{Op: "ensure", Epoch: status.Epoch, Launch: &l}).Info
	a, err := DialAttachment(context.Background(), dir, Target{TerminalID: info.TerminalID, Generation: 1}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	nextSnapshot(t, a, func(s Snapshot) bool { return strings.Contains(screenText(s.Screen), "READY") })
	for i := 0; i < 8; i++ {
		if err = a.SendInput(context.Background(), nil, fmt.Sprintf("LINE_%02d\r", i), false); err != nil {
			t.Fatal(err)
		}
		// Deliberately leave the bounded screen queue unread while frames arrive.
		time.Sleep(25 * time.Millisecond)
	}
	await(t, func() bool { _, c := a.SnapshotCounts(); return c > 0 })
	s := nextSnapshot(t, a, func(s Snapshot) bool { return strings.Contains(screenText(s.Screen), "LINE_07") })
	for i := 0; i < 8; i++ {
		if !strings.Contains(screenText(s.Screen), fmt.Sprintf("LINE_%02d", i)) {
			t.Fatal("authoritative output bytes were lost", i)
		}
	}
	m := mustCall(t, dir, Request{Op: "metrics", Epoch: status.Epoch}).Metrics
	if m == nil || m.ParsedBytes == 0 || m.Snapshots < 2 || m.CurrentDefinitions != 1 || m.Receipts != 1 {
		t.Fatal("missing bounded counters", m)
	}
}
