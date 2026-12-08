package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/workspace"
	"golang.org/x/sys/unix"
)

type nativeLatency struct {
	Samples []float64 `json:"samples_ms"`
	P50     float64   `json:"p50_ms"`
	P95     float64   `json:"p95_ms"`
	Maximum float64   `json:"max_ms"`
}

func latencySamples(values []time.Duration) nativeLatency {
	r := nativeLatency{}
	for _, v := range values {
		r.Samples = append(r.Samples, float64(v)/float64(time.Millisecond))
	}
	ordered := slices.Clone(r.Samples)
	slices.Sort(ordered)
	if len(ordered) > 0 {
		r.P50 = ordered[int(math.Ceil(.50*float64(len(ordered))))-1]
		r.P95 = ordered[int(math.Ceil(.95*float64(len(ordered))))-1]
		r.Maximum = ordered[len(ordered)-1]
	}
	return r
}

type nativeResource struct {
	RSSKiB     int64   `json:"rss_kib"`
	CPUSeconds float64 `json:"cpu_seconds"`
}

// ps time is cumulative process CPU (not lifetime-average %CPU). Both BSD and
// procps support these fields. No command line, argv or environment is collected.
func nativeResourceAt(pid int) (nativeResource, error) {
	raw, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "rss=", "-o", "time=").Output()
	if err != nil {
		return nativeResource{}, err
	}
	fields := strings.Fields(string(raw))
	if len(fields) != 2 {
		return nativeResource{}, fmt.Errorf("unexpected ps resource columns")
	}
	rss, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return nativeResource{}, err
	}
	cpu, err := nativeCPUTime(fields[1])
	if err == nil && runtime.GOOS == "linux" {
		// procps prints whole seconds; use kernel ticks for short idle samples.
		stat, statErr := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		ticksRaw, ticksErr := exec.Command("getconf", "CLK_TCK").Output()
		if statErr != nil || ticksErr != nil {
			return nativeResource{}, fmt.Errorf("Linux resource sample unavailable")
		}
		closeParen := strings.LastIndexByte(string(stat), ')')
		if closeParen < 0 {
			return nativeResource{}, fmt.Errorf("invalid Linux process sample")
		}
		values := strings.Fields(string(stat)[closeParen+1:])
		hz, hzErr := strconv.ParseFloat(strings.TrimSpace(string(ticksRaw)), 64)
		if len(values) < 13 || hzErr != nil || hz <= 0 {
			return nativeResource{}, fmt.Errorf("invalid Linux CPU sample")
		}
		user, userErr := strconv.ParseUint(values[11], 10, 64)
		system, systemErr := strconv.ParseUint(values[12], 10, 64)
		if userErr != nil || systemErr != nil {
			return nativeResource{}, fmt.Errorf("invalid Linux CPU ticks")
		}
		cpu = (float64(user) + float64(system)) / hz
	}
	return nativeResource{RSSKiB: rss, CPUSeconds: cpu}, err
}

func nativeCPUTime(text string) (float64, error) {
	days := 0.0
	if prefix, tail, ok := strings.Cut(text, "-"); ok {
		n, err := strconv.ParseUint(prefix, 10, 32)
		if err != nil {
			return 0, err
		}
		days, text = float64(n), tail
	}
	fields := strings.Split(text, ":")
	if len(fields) < 2 || len(fields) > 3 {
		return 0, fmt.Errorf("unsupported CPU time")
	}
	seconds := 0.0
	for _, field := range fields {
		n, err := strconv.ParseFloat(field, 64)
		if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, fmt.Errorf("invalid CPU time")
		}
		seconds = seconds*60 + n
	}
	return days*86400 + seconds, nil
}

type nativePerformance struct {
	ActiveMetrics                *terminal.Metrics                    `json:"active_host_metrics,omitempty"`
	Version                      int                                  `json:"version"`
	Complete                     bool                                 `json:"complete"`
	OS                           string                               `json:"os"`
	Architecture                 string                               `json:"architecture"`
	LogicalCPUs                  int                                  `json:"logical_cpus"`
	GoVersion                    string                               `json:"go_version"`
	Machine                      string                               `json:"machine"`
	Revision                     string                               `json:"revision"`
	Dirty                        bool                                 `json:"dirty"`
	TimeUTC                      string                               `json:"time_utc"`
	Trees                        int                                  `json:"trees"`
	Terminals                    int                                  `json:"terminals"`
	Columns                      int                                  `json:"columns"`
	Rows                         int                                  `json:"rows"`
	TerminalLimit                int                                  `json:"terminal_limit"`
	ReceiptLimit                 int                                  `json:"receipt_limit"`
	Latencies                    map[string]nativeLatency             `json:"latencies"`
	Resources                    map[string]map[string]nativeResource `json:"resources"`
	IdleCPUPercent               map[string]float64                   `json:"idle_cpu_percent_one_core"`
	IdleSeconds                  float64                              `json:"idle_seconds"`
	IdleReceiptCommits           uint64                               `json:"idle_receipt_commits"`
	OutputReceiptCommits         uint64                               `json:"output_receipt_commits"`
	IncrementalRSSPerTerminalKiB float64                              `json:"incremental_rss_per_terminal_kib"`
	IdleOutputBytes              uint64                               `json:"idle_outer_output_bytes"`
	NoiseBytes                   uint64                               `json:"noise_parsed_bytes"`
	NoiseSeconds                 float64                              `json:"noise_seconds"`
	OuterBytes                   uint64                               `json:"outer_output_bytes"`
	Soak                         *nativeSoak                          `json:"soak,omitempty"`
	Metrics                      *terminal.Metrics                    `json:"host_metrics,omitempty"`
	Notes                        []string                             `json:"notes"`
}

// Opt-in, separate from normal correctness checks. Uses a release-mode binary,
// real Git worktrees and PTYs, with explicit model-free cat/output fixtures.
func TestNativePerformanceWorkload(t *testing.T) {
	if os.Getenv("ST_NATIVE_PERF") != "1" {
		t.Skip("run scripts/benchmark-native.sh for the native performance workload")
	}
	if os.Getenv("SUPERTREE_TEST_SANDBOX") == "" || os.Getenv("ST_TEST_NATIVE_BINARY") == "" {
		t.Fatal("performance workload requires the isolated runner and an explicitly built release binary")
	}
	setting := func(name string, fallback, lo, hi int) int {
		t.Helper()
		if value := os.Getenv(name); value != "" {
			n, err := strconv.Atoi(value)
			if err != nil || n < lo || n > hi {
				t.Fatalf("%s must be %d..%d", name, lo, hi)
			}
			return n
		}
		return fallback
	}
	trees := setting("ST_NATIVE_PERF_TREES", 6, 1, 20)
	samples := setting("ST_NATIVE_PERF_SAMPLES", 40, 10, 200)
	soakSeconds := setting("ST_NATIVE_PERF_SOAK_SECONDS", 0, 0, 1800)
	if soakSeconds > 0 && trees < 3 {
		t.Fatal("soak requires at least three worktrees")
	}
	idleSeconds := setting("ST_NATIVE_PERF_IDLE_SECONDS", 3, 2, 300)
	motion := os.Getenv("ST_NATIVE_PERF_MOTION")
	if motion == "" {
		motion = "off"
	}
	if motion != "off" && motion != "subtle" {
		t.Fatal("ST_NATIVE_PERF_MOTION must be off or subtle")
	}
	r := nativePerformance{Version: 2, OS: runtime.GOOS, Architecture: runtime.GOARCH, LogicalCPUs: runtime.NumCPU(), GoVersion: runtime.Version(), Revision: os.Getenv("ST_NATIVE_PERF_REVISION"), Dirty: os.Getenv("ST_NATIVE_PERF_DIRTY") == "1", TimeUTC: time.Now().UTC().Format(time.RFC3339), Trees: trees, Terminals: trees*3 + 1, Columns: 120, Rows: 36, TerminalLimit: terminal.MaxTerminals, ReceiptLimit: terminal.MaxReceipts, Latencies: map[string]nativeLatency{}, Resources: map[string]map[string]nativeResource{}, IdleCPUPercent: map[string]float64{}, Notes: []string{
		"Warm local Unix sockets; 120x36 emulated outer xterm-256color; three tabs per worktree plus one hidden producer.",
		"Echo/reconnect and *_to_frame end at parsed outer-PTY ANSI, including observer parsing/polling, not physical terminal pixels or network RTT.",
		"Version 2 *_to_output pairs the confirmed current frame with its source PTY read time, an upper bound on completed composition/ANSI generation including local delivery and reader scheduling. It excludes parsing that read and later polling, without subtracting estimated overhead.",
		"Single-character echo uses raw cat with kernel echo disabled; no Codex/model/editor computation is included.",
		"CPU is cumulative process time delta / wall interval, expressed as percent of one core; BSD ps hundredths or Linux /proc ticks, with getconf CLK_TCK.",
		"RSS is sampled process residency, not a hard memory cap or peak; fixture children and the measuring process are excluded.",
		"Capacity is explicit for this disposable namespace; it never changes a loaded user host.",
		"Idle output bytes detect terminal writes, not compositor invocations. Host notification/snapshot counters are recorded separately.",
		"Pane motion: " + motion + ".",
	}}
	machine, _ := exec.Command("uname", "-srm").Output()
	r.Machine = strings.TrimSpace(string(machine))
	t.Cleanup(func() {
		// Register before the fixture cleanups so this report runs last. A body
		// that passed but failed to stop its owned host is not a complete run.
		r.Complete = r.Complete && !t.Failed()
		if path := os.Getenv("ST_NATIVE_PERF_OUTPUT"); path != "" {
			raw, err := json.MarshalIndent(r, "", "  ")
			if err == nil {
				err = os.WriteFile(path, append(raw, '\n'), 0600)
			}
			if err != nil {
				t.Error(err)
			}
		}
	})
	base := workspace.CanonicalPath(t.TempDir())
	binary := nativeWorkspaceBinary(t, base)
	repo, treeRoot, root := filepath.Join(base, "repo"), filepath.Join(base, "trees"), filepath.Join(base, "native")
	t.Setenv("ST_NATIVE_CONFIG", filepath.Join(base, "native.toml"))
	config := "version=1\n[theme]\nmotion=" + strconv.Quote(motion) + "\n[bindings]\n'config.reload'='f9'\n'sidebar.toggle'='f10'\n"
	if err := os.WriteFile(os.Getenv("ST_NATIVE_CONFIG"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
	runGit("init", "-q", "-b", "main", repo)
	runGit("-C", repo, "-c", "user.name=Performance fixture", "-c", "user.email=perf@example.invalid", "commit", "--allow-empty", "-qm", "initial")
	paths := []string{repo}
	for i := 1; i < trees; i++ {
		path := filepath.Join(treeRoot, fmt.Sprintf("tree-%02d", i))
		runGit("-C", repo, "worktree", "add", "-q", "-b", fmt.Sprintf("fixture-%02d", i), path, "main")
		paths = append(paths, path)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
	defer cancel()
	dir, socket := filepath.Join(root, "native-host"), rpc.SocketPath(root)
	command := func(action string) ([]byte, error) {
		return exec.Command(binary, "native", "daemon", action, "--native-state", root, "--directory", repo, "--worktree-root", treeRoot).CombinedOutput()
	}
	if out, err := command("start"); err != nil {
		t.Fatal(err, string(out))
	}
	t.Cleanup(func() { _, _ = command("stop") })
	capacity := terminal.DefaultCapacity()
	if trees*3+4 > capacity.Terminals {
		capacity.Terminals = trees*3 + 4
		capacity.MemoryMiB = int64(capacity.Terminals) * terminal.ReservationBytes >> 20
	}
	if err := terminal.ConfigureCapacity(ctx, dir, capacity); err != nil {
		t.Fatal(err)
	}
	r.TerminalLimit = capacity.Terminals
	if _, err := terminal.StartHost(ctx, dir, binary); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		hello, err := terminal.Call(context.Background(), dir, terminal.Request{Op: "hello"})
		if err == nil {
			_, err = terminal.Call(context.Background(), dir, terminal.Request{Op: "shutdown", Epoch: hello.Status.Epoch, Force: true})
		}
		if err != nil {
			t.Error(err)
		}
		// Stopping many owned sessions is sequential and can exceed the UI's
		// eight-second frame wait on a loaded VM. Match the runner's bounded
		// host cleanup budget; this wait is excluded from latency samples.
		deadline := time.Now().Add(30 * time.Second)
		for {
			running, err := terminal.Running(dir)
			if err == nil && !running {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("performance fixture host did not finish stopping")
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
	invoke := func(method string, args any, result any) {
		t.Helper()
		raw, _ := json.Marshal(args)
		out, err := rpc.Call(ctx, socket, method, raw, rpc.Meta{})
		if err != nil {
			t.Fatal(method, err)
		}
		if err = json.Unmarshal(out, result); err != nil {
			t.Fatal(err)
		}
	}
	var daemon rpc.Status
	invoke("daemon.status", struct{}{}, &daemon)
	hello, err := terminal.Call(ctx, dir, terminal.Request{Op: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	pids := map[string]int{"host": hello.Status.PID, "control": daemon.PID}
	resources := func(name string) {
		t.Helper()
		r.Resources[name] = map[string]nativeResource{}
		for label, pid := range pids {
			resource, err := nativeResourceAt(pid)
			if err != nil {
				t.Fatal(label, err)
			}
			r.Resources[name][label] = resource
		}
	}
	resources("empty_host")
	var inventory workspace.Snapshot
	invoke("workspace.inspect", struct{}{}, &inventory)
	infos := []terminal.Info{}
	ids := []string{}
	fifo := filepath.Join(base, "noise-control")
	if err = unix.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	var noise terminal.Info
	for i, path := range paths {
		var w workspace.Workspace
		for _, candidate := range inventory.Workspaces {
			if candidate.Path == path {
				w = candidate
			}
		}
		if w.ID == "" {
			t.Fatal("fixture worktree not discovered")
		}
		ids = append(ids, w.ID)
		doc := buffer.Document{Version: 1, WorkspaceID: w.ID, Terminals: []buffer.Terminal{}, Tabs: []buffer.Tab{}, Loans: []buffer.Loan{}}
		for j := 0; j < 3; j++ {
			var info terminal.Info
			def := terminal.Definition{WorkspaceID: w.ID, Executable: "/bin/sh", Args: []string{"-c", fmt.Sprintf("stty -echo -icanon min 1 time 0; printf 'PERF_TREE_%02d_TAB_%d\\n'; exec cat", i, j)}, Directory: path, Environment: map[string]string{"PATH": "/usr/bin:/bin"}, Columns: 80, Rows: 24}
			invoke("terminal.launch", core.TerminalLaunchArgs{RequestID: fmt.Sprintf("perf-%d-%d", i, j), Definition: def}, &info)
			infos = append(infos, info)
			tabID := fmt.Sprintf("tab-%d", j)
			doc.Terminals = append(doc.Terminals, buffer.Terminal{ID: info.TerminalID})
			doc.Tabs = append(doc.Tabs, buffer.Tab{ID: tabID, Name: fmt.Sprintf("Fixture %d", j), Root: tabID, Nodes: []buffer.Node{{ID: tabID, Kind: "pane", TerminalID: info.TerminalID}}})
		}
		if i == 0 {
			// Block in a private FIFO until the quiet baseline is complete.
			burst := strings.Repeat("printf 'NOISY_BACKGROUND_0123456789012345678901234567890123456789\\n'; ", 40)
			def := terminal.Definition{WorkspaceID: w.ID, Executable: "/bin/sh", Args: []string{"-c", "read -r trigger < \"$1\"; while :; do " + burst + "sleep .02; done", "perf-noise", fifo}, Directory: path, Environment: map[string]string{"PATH": "/usr/bin:/bin"}, Columns: 80, Rows: 24}
			invoke("terminal.launch", core.TerminalLaunchArgs{RequestID: "perf-noise", Definition: def}, &noise)
			doc.Terminals = append(doc.Terminals, buffer.Terminal{ID: noise.TerminalID})
		}
		var saved core.Buffers
		invoke("buffer.save", core.BufferSave{Edits: []core.BufferEdit{{Buffer: doc}}}, &saved)
	}
	args := []string{"native", "workspace", "--native-state", root, "--workspace", ids[0], "--directory", repo}
	outer := startNativeClientPTY(t, binary, args, r.Columns, r.Rows)
	await := func(label string, predicate func() bool) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for !predicate() {
			if code, done := outer.clientCode(); done && !predicate() {
				t.Fatalf("%s: client exited %d", label, code)
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: no observed frame before deadline", label)
			}
			time.Sleep(200 * time.Microsecond)
		}
	}
	send := func(keys string) {
		t.Helper()
		if err := outer.write([]byte(keys)); err != nil {
			t.Fatal(err)
		}
	}
	observe := func(start time.Time) (time.Duration, time.Duration) {
		t.Helper()
		// Match these endpoints only after the VT confirms the requested
		// current screen. The same lock ties its cells to the source read.
		outer.mu.Lock()
		readAt, observedAt := outer.lastOutputRead, time.Now()
		outer.mu.Unlock()
		if readAt.Before(start) {
			t.Fatal("matched screen did not require fresh terminal output")
		}
		return observedAt.Sub(start), readAt.Sub(start)
	}
	marker := func(i, j int) string { return fmt.Sprintf("PERF_TREE_%02d_TAB_%d", i, j) }
	await("warm first frame", func() bool { return strings.Contains(outer.text(), marker(0, 0)) })
	// Find only the direct child of our terminal's wrapper; never inspect argv.
	raw, err := exec.Command("ps", "-axo", "pid=,ppid=").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		var pid, parent int
		if _, err := fmt.Sscan(line, &pid, &parent); err == nil && parent == outer.cmd.Process.Pid {
			pids["client"] = pid
		}
	}
	if pids["client"] == 0 {
		t.Fatal("could not identify fixture client process")
	}
	// Let initial attachment/resizing and one control refresh settle first.
	time.Sleep(5200 * time.Millisecond)
	resources("idle_start")
	journalBefore, err := os.Stat(filepath.Join(dir, "receipts.db"))
	if err != nil {
		t.Fatal(err)
	}
	idleMetrics, err := terminal.Call(ctx, dir, terminal.Request{Op: "metrics", Epoch: hello.Status.Epoch})
	if err != nil {
		t.Fatal(err)
	}
	bytesBefore, idleStart := outer.outputBytes.Load(), time.Now()
	time.Sleep(time.Duration(idleSeconds) * time.Second)
	r.IdleSeconds = time.Since(idleStart).Seconds()
	r.IdleOutputBytes = outer.outputBytes.Load() - bytesBefore
	resources("idle_end")
	endIdle, err := terminal.Call(ctx, dir, terminal.Request{Op: "metrics", Epoch: hello.Status.Epoch})
	if err != nil {
		t.Fatal(err)
	}
	r.IdleReceiptCommits = endIdle.Metrics.ReceiptCommits - idleMetrics.Metrics.ReceiptCommits
	r.IncrementalRSSPerTerminalKiB = float64(r.Resources["idle_end"]["host"].RSSKiB-r.Resources["empty_host"]["host"].RSSKiB) / float64(r.Terminals)
	for label := range pids {
		r.IdleCPUPercent[label] = (r.Resources["idle_end"][label].CPUSeconds - r.Resources["idle_start"][label].CPUSeconds) / r.IdleSeconds * 100
	}
	journalAfter, err := os.Stat(filepath.Join(dir, "receipts.db"))
	if err != nil || !journalBefore.ModTime().Equal(journalAfter.ModTime()) || r.IdleOutputBytes != 0 || r.IdleReceiptCommits != 0 {
		t.Fatal("quiet workspace rewrote launch receipts or emitted terminal output", err, r.IdleOutputBytes)
	}
	echo := func(phase string) {
		values := []time.Duration{}
		prefix := ""
		for i := 0; i < samples; i++ {
			if i%24 == 0 {
				prefix = fmt.Sprintf("~%s_%d~", phase, i)
				send("\n" + prefix)
				await("echo warmup", func() bool { return strings.Contains(outer.text(), prefix) })
			}
			ch := string(rune('a' + i%26))
			prefix += ch
			start := time.Now()
			send(ch)
			await("single-character echo", func() bool { return strings.Contains(outer.text(), prefix) })
			values = append(values, time.Since(start))
		}
		r.Latencies[phase] = latencySamples(values)
	}
	echo("quiet_echo")
	var tabs, tabOutput []time.Duration
	for i := 0; i < samples; i++ {
		j := (i + 1) % 3
		start := time.Now()
		send(fmt.Sprintf("\x1b%d", j+1))
		await("tab frame", func() bool { return strings.Contains(outer.text(), marker(0, j)) })
		observed, output := observe(start)
		tabs, tabOutput = append(tabs, observed), append(tabOutput, output)
	}
	r.Latencies["tab_switch_to_frame"] = latencySamples(tabs)
	r.Latencies["tab_switch_to_output"] = latencySamples(tabOutput)
	send("\x1b1")
	await("return first tab", func() bool { return strings.Contains(outer.text(), marker(0, 0)) })
	// Check the current child at its new column as well as the chrome. Seeing
	// only the sidebar disappear would accept an intermediate connecting frame.
	markerAt := func(column int) bool {
		outer.mu.Lock()
		defer outer.mu.Unlock()
		for y := 0; y < r.Rows; y++ {
			found := true
			for x, ch := range marker(0, 0) {
				cell := outer.vt.CellAt(column+x, y)
				if cell == nil || cell.Content != string(ch) {
					found = false
					break
				}
			}
			if found {
				return true
			}
		}
		return false
	}
	var sidebar, sidebarOutput []time.Duration
	for i := 0; i < samples; i++ {
		column := 1 // The pane frame reserves the first column.
		if i%2 != 0 {
			column += 28 // The default sidebar and its separator.
		}
		start := time.Now()
		send("\x1b[21~") // F10, explicitly configured by this fixture.
		await("sidebar current frame", func() bool { return markerAt(column) })
		observed, output := observe(start)
		sidebar, sidebarOutput = append(sidebar, observed), append(sidebarOutput, output)
	}
	if samples%2 != 0 {
		send("\x1b[21~")
		await("restore sidebar", func() bool { return markerAt(29) })
	}
	r.Latencies["sidebar_toggle_to_frame"] = latencySamples(sidebar)
	r.Latencies["sidebar_toggle_to_output"] = latencySamples(sidebarOutput)
	f, err := os.OpenFile(fifo, os.O_WRONLY|unix.O_NONBLOCK, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("start\n")
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	noiseStart := time.Now()
	time.Sleep(250 * time.Millisecond)
	echo("noisy_echo")
	var switches, firstVisits, cachedSwitches, switchOutput, firstOutput, cachedOutput []time.Duration
	for i := 0; i < samples && trees > 1; i++ {
		j := (i + 1) % trees
		start := time.Now()
		send("\x1bj")
		await("tree frame", func() bool { return strings.Contains(outer.text(), marker(j, 0)) })
		elapsed, output := observe(start)
		switches = append(switches, elapsed)
		switchOutput = append(switchOutput, output)
		if i < trees-1 {
			firstVisits = append(firstVisits, elapsed)
			firstOutput = append(firstOutput, output)
		} else {
			cachedSwitches = append(cachedSwitches, elapsed)
			cachedOutput = append(cachedOutput, output)
		}
	}
	r.Latencies["tree_switch_to_frame"] = latencySamples(switches)
	r.Latencies["tree_switch_to_output"] = latencySamples(switchOutput)
	// The one-frame budget applies to cached returns. Keep the combined and
	// first-visit samples too: a first visit can resize its never-viewed PTY.
	r.Latencies["tree_first_visit_to_frame"] = latencySamples(firstVisits)
	r.Latencies["tree_first_visit_to_output"] = latencySamples(firstOutput)
	r.Latencies["tree_cached_switch_to_frame"] = latencySamples(cachedSwitches)
	r.Latencies["tree_cached_switch_to_output"] = latencySamples(cachedOutput)
	// Return via the same stable cached order, then merge the three existing
	// terminals so reconnect really waits for three current screens.
	current := 0
	if trees > 1 {
		current = samples % trees
	}
	for current != 0 {
		current = (current + 1) % trees
		send("\x1bj")
		await("return first tree", func() bool { return strings.Contains(outer.text(), marker(current, 0)) })
	}
	for i := 1; i < 3; i++ {
		send("\x1bm")
		await("merge choice", func() bool { return strings.Contains(outer.text(), "Merge a program") })
		send("\r")
		await("merged current screen", func() bool {
			return strings.Contains(outer.text(), marker(0, i)) && strings.Contains(outer.text(), marker(0, 0))
		})
	}
	var reconnect []time.Duration
	for i := 0; i < 8; i++ {
		send("\x1bq")
		await("detach", func() bool { _, done := outer.clientCode(); return done })
		r.OuterBytes += outer.outputBytes.Load()
		outer.close()
		start := time.Now()
		outer = startNativeClientPTY(t, binary, args, r.Columns, r.Rows)
		await("three current screens", func() bool {
			text := outer.text()
			return strings.Contains(text, marker(0, 0)) && strings.Contains(text, marker(0, 1)) && strings.Contains(text, marker(0, 2))
		})
		reconnect = append(reconnect, time.Since(start))
	}
	r.Latencies["reconnect_three_screens"] = latencySamples(reconnect)
	delete(pids, "client") // old client exited; no PID-based sampling after exit.
	resources("after_workload")
	beforeSoakMetrics, err := terminal.Call(ctx, dir, terminal.Request{Op: "metrics", Epoch: hello.Status.Epoch})
	if err != nil {
		t.Fatal(err)
	}
	r.ActiveMetrics = beforeSoakMetrics.Metrics
	r.OutputReceiptCommits = beforeSoakMetrics.Metrics.ReceiptCommits - endIdle.Metrics.ReceiptCommits
	if r.OutputReceiptCommits != 0 {
		t.Fatal("screen/input workload committed launch receipts")
	}
	if soakSeconds > 0 {
		if err := outer.write([]byte("\x1bq")); err != nil {
			t.Fatal(err)
		}
		await("detach before structured soak", func() bool { _, done := outer.clientCode(); return done })
		outer.close()
		soak := nativeSoakWorkload(t, ctx, binary, root, repo, infos, soakSeconds, command)
		r.Soak = &soak
	}
	target := terminal.Target{TerminalID: noise.TerminalID, Generation: noise.Generation}
	frame, err := terminal.Call(ctx, dir, terminal.Request{Op: "screen", Epoch: noise.HostEpoch, Target: &target, Rows: 1})
	if err != nil || frame.Screen == nil {
		t.Fatal("noise inspection", err)
	}
	r.NoiseBytes, r.NoiseSeconds = frame.Screen.OutputBytes, time.Since(noiseStart).Seconds()
	if r.NoiseBytes == 0 {
		t.Fatal("background producer did not produce output")
	}
	var after core.NativeSession
	invoke("native.session", struct{}{}, &after)
	if len(after.Host.Terminals) != r.Terminals {
		t.Fatal("terminal count drifted during workload")
	}
	for _, original := range infos {
		if !slices.ContainsFunc(after.Host.Terminals, func(current terminal.Info) bool {
			return current.TerminalID == original.TerminalID && current.Generation == original.Generation && current.PID == original.PID
		}) {
			t.Fatal("workload replaced an original program")
		}
	}
	r.OuterBytes += outer.outputBytes.Load()
	metrics, err := terminal.Call(ctx, dir, terminal.Request{Op: "metrics", Epoch: after.Host.Epoch})
	if err != nil {
		t.Fatal(err)
	}
	r.Metrics = metrics.Metrics
	r.Complete = true
	for name, values := range r.Latencies {
		t.Logf("%s: n=%d p50=%.3f ms p95=%.3f ms max=%.3f ms", name, len(values.Samples), values.P50, values.P95, values.Maximum)
	}
}

func TestNativePerformanceCPUTimeAndPercentiles(t *testing.T) {
	for text, want := range map[string]float64{"0:01.50": 1.5, "01:02:03": 3723, "2-01:02:03": 176523} {
		got, err := nativeCPUTime(text)
		if err != nil || got != want {
			t.Fatal(text, got, err)
		}
	}
	for _, text := range []string{"bad", "NaN:00", "0:-1", "Inf:00"} {
		if _, err := nativeCPUTime(text); err == nil {
			t.Fatal("accepted invalid CPU sample", text)
		}
	}
	r := latencySamples([]time.Duration{5 * time.Millisecond, time.Millisecond, 3 * time.Millisecond})
	if r.P50 != 3 || r.P95 != 5 || r.Samples[0] != 5 || r.Maximum != 5 {
		t.Fatal("incorrect measurement summary", r)
	}
}
