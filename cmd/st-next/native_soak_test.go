package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/core"
	"github.com/dawksh/supertree/internal/rpc"
	"github.com/dawksh/supertree/internal/terminal"
)

type nativeSoak struct {
	TestJobs           int                         `json:"completed_test_jobs"`
	BackgroundServers  int                         `json:"background_server_lifecycles"`
	Seconds            float64                     `json:"seconds"`
	Iterations         int                         `json:"iterations"`
	ControlRestarts    int                         `json:"control_restarts"`
	ConfigReloads      int                         `json:"config_reloads"`
	RejectedStaleEdits int                         `json:"rejected_stale_edits"`
	Samples            []map[string]nativeResource `json:"resource_samples"`
	Metrics            *terminal.Metrics           `json:"host_metrics"`
}

// Reuses the measured host and its real worktrees/programs. Each cycle uses
// fresh revisions and request IDs; no terminal is relaunched or adopted by PID.
func nativeSoakWorkload(t *testing.T, ctx context.Context, binary, root, repo string, infos []terminal.Info, seconds int, command func(string) ([]byte, error)) nativeSoak {
	t.Helper()
	r := nativeSoak{}
	dir, socket := filepath.Join(root, "native-host"), rpc.SocketPath(root)
	invoke := func(method string, args any) json.RawMessage {
		t.Helper()
		raw, _ := json.Marshal(args)
		out, err := rpc.Call(ctx, socket, method, raw, rpc.Meta{})
		if err != nil {
			t.Fatal(method, err)
		}
		return out
	}
	session := func() core.NativeSession {
		var s core.NativeSession
		if err := json.Unmarshal(invoke("native.session", struct{}{}), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	revs := func(s core.NativeSession, ids ...string) map[string]int64 {
		out := map[string]int64{}
		for _, b := range s.Buffers.Buffers {
			for _, id := range ids {
				if b.Buffer.WorkspaceID == id {
					out[id] = b.Revision
				}
			}
		}
		return out
	}
	resources := func() {
		var d rpc.Status
		if err := json.Unmarshal(invoke("daemon.status", struct{}{}), &d); err != nil {
			t.Fatal(err)
		}
		s := session()
		row := map[string]nativeResource{}
		for label, pid := range map[string]int{"host": s.Host.PID, "control": d.PID} {
			v, err := nativeResourceAt(pid)
			if err != nil {
				t.Fatal(err)
			}
			row[label] = v
		}
		r.Samples = append(r.Samples, row)
	}
	dest, source := infos[3].WorkspaceID, infos[7].WorkspaceID
	var epoch string
	checkIdentity := func(s core.NativeSession) {
		if epoch == "" {
			epoch = s.Host.Epoch
		} else if epoch != s.Host.Epoch {
			t.Fatal("soak replaced terminal host")
		}
		for _, old := range infos {
			found := false
			for _, now := range s.Host.Terminals {
				if old.TerminalID == now.TerminalID {
					found = now.PID == old.PID && now.Generation == old.Generation && now.WorkspaceID == old.WorkspaceID
				}
			}
			if !found {
				t.Fatal("soak changed a program identity")
			}
		}
	}
	attach := func(s core.NativeSession, view *terminal.View, id string) *terminal.Attachment {
		var target terminal.Target
		var binding int64
		for _, i := range s.Host.Terminals {
			if i.TerminalID == id {
				target = terminal.Target{TerminalID: id, Generation: i.Generation}
			}
		}
		for _, b := range s.Bindings {
			if b.TerminalID == id {
				binding = b.Version
			}
		}
		a, err := terminal.DialManagedAttachment(ctx, dir, target, false, view.Claim.Token, binding)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	echo := func(a *terminal.Attachment, text string) {
		if err := a.SendInput(ctx, nil, "\n"+text+"\n", false); err != nil {
			t.Fatal(err)
		}
		deadline := time.NewTimer(8 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case s, ok := <-a.Snapshots():
				if !ok {
					t.Fatal("soak stream disconnected")
				}
				if strings.Contains(soakScreenText(s.Screen), text) {
					return
				}
			case <-deadline.C:
				t.Fatal("soak input did not appear")
			}
		}
	}
	resources()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal("soak requires runner's python3", err)
	}
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	httpTransport := &http.Transport{Proxy: nil}
	defer httpTransport.CloseIdleConnections()
	httpClient := &http.Client{Transport: httpTransport, Timeout: 3 * time.Second}
	jobs := func(i int) {
		s := session()
		wid := infos[0].WorkspaceID
		launch := func(name string, d terminal.Definition) terminal.Info {
			d.WorkspaceID = wid
			d.Directory = repo
			d.Environment = map[string]string{"PATH": "/usr/bin:/bin", "HOME": os.Getenv("HOME")}
			d.Columns, d.Rows = 80, 24
			var info terminal.Info
			if err := json.Unmarshal(invoke("terminal.launch", core.TerminalLaunchArgs{RequestID: fmt.Sprintf("soak-%s-%d", name, i), Definition: d}), &info); err != nil {
				t.Fatal(err)
			}
			return info
		}
		call := func(op string, info terminal.Info) (terminal.Response, error) {
			target := terminal.Target{TerminalID: info.TerminalID, Generation: info.Generation}
			return terminal.Call(ctx, dir, terminal.Request{Op: op, Epoch: s.Host.Epoch, Target: &target})
		}
		job := launch("tests", terminal.Definition{Executable: gitPath, Args: []string{"diff", "--check"}})
		nativeAwait(t, func() bool {
			v, e := call("inspect", job)
			return e == nil && v.Info.ExitCode != nil && *v.Info.ExitCode == 0
		})
		if _, err = call("retire", job); err != nil {
			t.Fatal(err)
		}
		r.TestJobs++
		portFile := filepath.Join(root, fmt.Sprintf("server-%d.port", i))
		serverCode := "import http.server, pathlib, signal, sys\nsignal.signal(signal.SIGHUP, signal.SIG_IGN)\nclass Handler(http.server.BaseHTTPRequestHandler):\n def do_GET(self):\n  self.send_response(200); self.end_headers(); self.wfile.write(b'SOAK_SERVER')\n def log_message(self, *args): pass\nserver=http.server.HTTPServer(('127.0.0.1',0),Handler)\npathlib.Path(sys.argv[1]).write_text(str(server.server_address[1]))\nserver.serve_forever()\n"
		server := launch("server", terminal.Definition{Executable: "/bin/sh", Args: []string{"-c", `trap '' HUP; "$1" -u -c "$2" "$3" & while [ ! -s "$3" ]; do sleep .01; done; exit 7`, "soak-server", python, serverCode, portFile}})
		nativeAwait(t, func() bool {
			v, e := call("inspect", server)
			return e == nil && v.Info.ExitCode != nil && *v.Info.ExitCode == 7
		})
		data, e := os.ReadFile(portFile)
		if e != nil {
			t.Fatal(e)
		}
		port, e := strconv.Atoi(string(data))
		if e != nil || port < 1 || port > 65535 {
			t.Fatal("invalid fixture port")
		}
		endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
		response, e := httpClient.Get(endpoint)
		if e != nil {
			t.Fatal("background server died with its leader", e)
		}
		body, e := io.ReadAll(io.LimitReader(response.Body, 64))
		response.Body.Close()
		if e != nil || string(body) != "SOAK_SERVER" {
			t.Fatal("server response differs", e)
		}
		if _, e = call("retire", server); e == nil {
			t.Fatal("retired live background server after leader exit")
		}
		if _, e = call("stop", server); e != nil {
			t.Fatal(e)
		}
		if response, e = httpClient.Get(endpoint); e == nil {
			response.Body.Close()
			t.Fatal("owned server survived session stop")
		}
		if _, e = call("retire", server); e != nil {
			t.Fatal(e)
		}
		r.BackgroundServers++
	}
	started := time.Now()
	for time.Since(started) < time.Duration(seconds)*time.Second {
		iterationStart := time.Now()
		i := r.Iterations
		s := session()
		checkIdentity(s)
		view, err := terminal.OpenView(ctx, dir, dest)
		if err != nil {
			t.Fatal(err)
		}
		a := attach(s, view, infos[3].TerminalID)
		// Each iteration's cleanup stays scoped even on an assertion failure.
		func() {
			defer view.Close()
			defer a.Close()
			echo(a, fmt.Sprintf("SOAK_DEST_%d", i))
			width := 80
			if i%2 == 0 {
				width = 96
			}
			if _, err = a.Resize(ctx, width, 28); err != nil {
				t.Fatal(err)
			}
			borrow := core.PaneArgs{RequestID: fmt.Sprintf("soak-borrow-%d", i), WorkspaceID: dest, ExpectedRevisions: revs(s, dest, source), View: view.Claim.Token, Source: buffer.Location{WorkspaceID: source, TabID: "tab-1", PaneID: "tab-1"}, Destination: buffer.Location{WorkspaceID: dest, TabID: "tab-0", PaneID: fmt.Sprintf("borrowed-%d", i)}, Change: buffer.Change{TargetPaneID: "tab-0", SplitID: fmt.Sprintf("split-%d", i), Axis: "columns", Ratio: 50}}
			invoke("terminal.borrow", borrow)
			s = session()
			borrowed := attach(s, view, infos[7].TerminalID)
			func() {
				defer borrowed.Close()
				echo(borrowed, fmt.Sprintf("SOAK_BORROW_%d", i))
				if _, err = borrowed.Resize(ctx, 72, 26); err != nil {
					t.Fatal(err)
				}
			}()
			loan := ""
			for _, b := range s.Buffers.Buffers {
				for _, l := range b.Buffer.Loans {
					if l.TerminalID == infos[7].TerminalID {
						loan = l.ID
					}
				}
			}
			if loan == "" {
				t.Fatal("soak lost its loan")
			}
			invoke("terminal.return", core.PaneArgs{RequestID: fmt.Sprintf("soak-return-%d", i), WorkspaceID: dest, ExpectedRevisions: revs(s, dest, source), View: view.Claim.Token, LoanID: loan})
			s = session()
			invoke("pane.edit", core.PaneArgs{RequestID: fmt.Sprintf("soak-hide-%d", i), WorkspaceID: dest, ExpectedRevisions: revs(s, dest), View: view.Claim.Token, Change: buffer.Change{Operation: "hide", TabID: "tab-2", PaneID: "tab-2"}})
			s = session()
			invoke("pane.edit", core.PaneArgs{RequestID: fmt.Sprintf("soak-place-%d", i), WorkspaceID: dest, ExpectedRevisions: revs(s, dest), View: view.Claim.Token, Change: buffer.Change{Operation: "place", TabID: "tab-2", PaneID: "tab-2", TerminalID: infos[5].TerminalID}})
			s = session()
			bad := core.PaneArgs{RequestID: fmt.Sprintf("soak-stale-%d", i), WorkspaceID: dest, ExpectedRevisions: map[string]int64{dest: 1}, View: view.Claim.Token, Change: buffer.Change{Operation: "hide", TabID: "tab-0", PaneID: "tab-0"}}
			raw, _ := json.Marshal(bad)
			if _, err = rpc.Call(ctx, socket, "pane.edit", raw, rpc.Meta{}); err == nil {
				t.Fatal("stale soak mutation was applied")
			}
			r.RejectedStaleEdits++
		}()
		if i%10 == 0 {
			jobs(i)
			// A real keyboard client reloads config and keeps typing while the
			// control daemon is stopped. Only this disposable root is addressed.
			outer := startNativeClientPTY(t, binary, []string{"native", "workspace", "--native-state", root, "--workspace", dest, "--directory", repo}, 120, 36)
			func() {
				defer outer.close()
				nativeAwait(t, func() bool { return strings.Contains(outer.text(), fmt.Sprintf("SOAK_DEST_%d", i)) })
				if err = os.WriteFile(os.Getenv("ST_NATIVE_CONFIG"), []byte("version=1\n[bindings]\n'config.reload'='f9'\n[theme]\nname='ansi'\n"), 0600); err != nil {
					t.Fatal(err)
				}
				if err = outer.write([]byte("\x1b[20~")); err != nil {
					t.Fatal(err)
				}
				nativeAwait(t, func() bool { return strings.Contains(outer.text(), "Config reloaded") })
				r.ConfigReloads++
				if out, e := command("stop"); e != nil {
					t.Fatal(e, string(out))
				}
				token := fmt.Sprintf("SOAK_OFFLINE_%d", i)
				if err = outer.write([]byte("\n" + token + "\n")); err != nil {
					t.Fatal(err)
				}
				nativeAwait(t, func() bool { return strings.Contains(outer.text(), token) })
				if out, e := command("start"); e != nil {
					t.Fatal(e, string(out))
				}
				r.ControlRestarts++
				if err = outer.write([]byte("\x1bq")); err != nil {
					t.Fatal(err)
				}
				nativeAwait(t, func() bool { _, done := outer.clientCode(); return done })
			}()
			resources()
		}
		r.Iterations++
		if delay := 2*time.Second - time.Since(iterationStart); delay > 0 {
			time.Sleep(delay)
		}
	}
	s := session()
	checkIdentity(s)
	resources()
	r.Seconds = time.Since(started).Seconds()
	m, err := terminal.Call(ctx, dir, terminal.Request{Op: "metrics", Epoch: s.Host.Epoch})
	if err != nil {
		t.Fatal(err)
	}
	r.Metrics = m.Metrics
	if r.Iterations < 1 || r.Metrics == nil || r.Metrics.CurrentDefinitions != len(s.Host.Terminals) {
		t.Fatal("soak failed to preserve bounded definition cache")
	}
	return r
}

func soakScreenText(s terminal.Screen) string {
	var b strings.Builder
	for i, c := range s.Cells {
		b.WriteString(c.Text)
		if (i+1)%s.Columns == 0 {
			b.WriteByte('\n')
		}
	}
	return b.String()
}
