package terminal

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
)

func TestLegacyKeysFromOuterDecoderReachRealChildPTY(t *testing.T) {
	for _, tc := range []struct{ name, input, mode, want string }{
		{"normal cursor", "\x1b[A", "", "\x1b[A"},
		{"application cursor", "\x1b[A", "\x1b[?1h", "\x1bOA"},
		{"control cursor", "\x1b[1;5D", "\x1b[?1h", "\x1b[1;5D"},
		{"shift cursor", "\x1b[1;2C", "", "\x1b[1;2C"},
		{"control delete", "\x1b[3;5~", "", "\x1b[3;5~"},
		{"modified function", "\x1b[15;2~", "", "\x1b[15;2~"},
		{"backtab", "\x1b[Z", "", "\x1b[Z"},
		{"control and multiline", "\x03\x1a\x0a\r", "", "\x03\x1a\x0a\r"},
		{"shifted printables", "A!界", "", "A!界"},
		{"paste", "\x1b[200~界\n\x1bq\x1b[201~", "\x1b[?2004h", "\x1b[200~界\n\x1bq\x1b[201~"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := privateTestDir(t)
			// Mode output is trusted fixture data, encoded as octal for sh printf.
			var mode strings.Builder
			for _, c := range []byte(tc.mode) {
				fmt.Fprintf(&mode, "\\%03o", c)
			}
			script := fmt.Sprintf("stty raw -echo; printf '%sPROFILE_READY'; dd bs=1 count=%d 2>/dev/null > captured; printf DONE; exec sleep 30", mode.String(), len(tc.want))
			p, err := startProcess(testLaunch(dir, "keys", script).Definition)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = p.stop(true); p.dispose() }()
			await(t, func() bool { return strings.Contains(processText(p), "PROFILE_READY") })
			events := make(chan uv.Event, 32)
			// Missing outer terminfo must not change the advertised child profile.
			if err := uv.NewTerminalReader(strings.NewReader(tc.input), "st-no-such-outer-entry").StreamEvents(context.Background(), events); err != nil {
				t.Fatal(err)
			}
			for len(events) > 0 {
				input := &Input{Lease: "fixture", Number: 1}
				switch e := (<-events).(type) {
				case uv.PasteStartEvent, uv.PasteEndEvent:
					continue
				case uv.KeyPressEvent:
					k := e.Key()
					input.Key = &k
				case uv.PasteEvent:
					input.Paste = true
					input.Text = e.Content
				default:
					t.Fatalf("unexpected input %T", e)
				}
				if err := p.input(input); err != nil {
					t.Fatal(err)
				}
			}
			await(t, func() bool { b, _ := os.ReadFile(filepath.Join(dir, "captured")); return len(b) >= len(tc.want) })
			got, _ := os.ReadFile(filepath.Join(dir, "captured"))
			if string(got) != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestFocusReportsFollowChildModeAndDisconnect(t *testing.T) {
	dir, _, l, _ := attachFixture(t, `stty raw -echo; printf '\033[?1004hFOCUS_READY'; dd bs=1 count=6 2>/dev/null > focus; printf FOCUS_DONE; exec sleep 30`)
	a := attachWriter(t, dir, Target{l.TerminalID, 1})
	nextSnapshot(t, a, func(s Snapshot) bool { return strings.Contains(screenText(s.Screen), "FOCUS_READY") })
	if err := a.SendFocus(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	a.Close() // host must blur a lost writer, not only an orderly UI.
	await(t, func() bool { b, _ := os.ReadFile(filepath.Join(dir, "focus")); return string(b) == "\x1b[I\x1b[O" })
	for _, in := range []*Input{{Lease: "l", Number: 1, Focus: new(bool), Text: "text"}, {Lease: "l", Number: 1, Focus: new(bool), Key: &uv.Key{Code: 'x'}}, {Lease: "l", Number: 1, Focus: new(bool), Paste: true}} {
		assertCode(t, validateInput(in), "invalid_arguments")
	}
}

func TestTerminalProfileQueriesAndUnsupportedNegotiation(t *testing.T) {
	e := vt.NewEmulator(80, 24)
	defer e.Close()
	var replies bytes.Buffer
	done := make(chan struct{})
	go func() { _, _ = io.Copy(&replies, e); close(done) }()
	_, _ = e.WriteString("\x1b[6n\x1b[?2004$p\x1b[?2004h\x1b[?2004$p\x1b[?u\x1b[>1u\x1b[>4;2m\x1b[?999999h\x1b[?999999$p\x1b[?999998$p")
	_ = e.InputPipe().(io.Closer).Close()
	<-done
	want := "\x1b[1;1R\x1b[?2004;2$y\x1b[?2004;1$y\x1b[?999999;0$y\x1b[?999998;0$y"
	if replies.String() != want {
		t.Fatalf("advertised unsupported mode/negotiation: %q", replies.String())
	}
}

func TestWindowTitleDoesNotLeakIntoPrompt(t *testing.T) {
	// Claude Code sets the title with the cursor in the prompt. The middle
	// byte of ✳ (E2 9C B3) is also the standalone string terminator (ST).
	for _, end := range []string{"\a", "\x1b\\", "\x9c"} {
		t.Run(fmt.Sprintf("%q", end), func(t *testing.T) {
			e := vt.NewEmulator(40, 1)
			defer e.Close()
			e.RegisterOscHandler(0, func([]byte) bool { return true })
			_, _ = e.WriteString("❯ old request\r\x1b[2C\x1b[K")
			title := "\x1b]0;✳ old request" + end
			for i := range len(title) {
				_, _ = e.WriteString(title[i : i+1])
			}
			_, _ = e.WriteString("new")
			if got := e.String(); got != "❯ new" {
				t.Fatalf("prompt after title update = %q", got)
			}
		})
	}
}

func TestAgentQuestionAndCommandPartialRedraws(t *testing.T) {
	// Claude redraws only changed cells. It skips the space before the option
	// number and leaves the rest of the command line untouched after /model.
	dir, _, launch, _ := attachFixture(t, `stty -echo
		printf '\033[?1049h\033[?25l\033[20;3H\033]0;✳ Claude Code\007'
		printf '\033[17;3HAsk \033[1;7m Layout \033[0m Colors'
		printf '\033[20;1H   \033[5G4. Type something else\033[21;3Henter to select'
		read -r answer
		printf '\033[20;1H\033[2K❯ \033]0;✳ Claude Code\007\033[20;3H/model'
		printf '\033[21;3HSelect model\033[K'
		exec sleep 30`)
	a := attachWriter(t, dir, Target{launch.TerminalID, launch.Generation})
	waitForMenu := func(hint string) Screen {
		t.Helper()
		return nextSnapshot(t, a, func(s Snapshot) bool {
			return strings.Contains(screenText(s.Screen), hint)
		}).Screen
	}
	menu := waitForMenu("enter to select")
	if got := strings.TrimRight(strings.Split(screenText(menu), "\n")[19], " "); got != "    4. Type something else" {
		t.Fatalf("question option = %q", got)
	}
	if !menu.AltScreen || !menu.CursorHidden || menu.Cells[16*menu.Columns+7].Attrs&uv.AttrReverse == 0 {
		t.Fatal("lost question tab highlight or cursor visibility")
	}
	if err := a.SendInput(context.Background(), nil, "\r", false); err != nil {
		t.Fatal(err)
	}
	command := waitForMenu("Select model")
	if got := strings.TrimRight(strings.Split(screenText(command), "\n")[19], " "); got != "❯ /model" {
		t.Fatalf("command prompt = %q", got)
	}
}

func TestOversizeAndTruncatedChildControlsRecoverWithoutOuterEffects(t *testing.T) {
	for _, start := range []string{"\x1b]52;c;", "\x1bP", "\x1b_", "\x1b^", "\x1bX"} {
		t.Run(fmt.Sprintf("%q", start), func(t *testing.T) {
			e := vt.NewEmulator(24, 4)
			defer e.Close()
			_, _ = e.WriteString(start)
			block := []byte(strings.Repeat("a", 8192))
			for range 600 {
				_, _ = e.Write(block)
			} // exceeds the 4 MiB parser buffer
			_, _ = e.WriteString("\x1b\\\x1b[2J\x1b[HRECOVERED 界é")
			if !strings.Contains(e.String(), "RECOVERED 界é") {
				t.Fatal("oversize string held parser or contaminated screen")
			}
			_, _ = e.WriteString("\x1b[2J\x1b[H\x1b]unfinished\x18AFTER_CANCEL")
			if !strings.Contains(e.String(), "AFTER_CANCEL") {
				t.Fatal("truncated control did not cancel")
			}
		})
	}
}

func TestTerminalFramesRejectOversizeTruncationAndTrailingObjects(t *testing.T) {
	for _, raw := range [][]byte{{0, 0, 0}, {0, 0, 0, 0}, {0, 8, 0, 1}, {0, 0, 0, 5, '{'}} {
		var req Request
		if err := readFrame(bytes.NewReader(raw), &req, MaxRequest); err == nil {
			t.Fatal("invalid frame accepted")
		}
	}
	body := []byte(`{} {}`)
	var h [4]byte
	binary.BigEndian.PutUint32(h[:], uint32(len(body)))
	var req Request
	assertCode(t, readFrame(io.MultiReader(bytes.NewReader(h[:]), bytes.NewReader(body)), &req, MaxRequest), "invalid_frame")
}

func TestChildXtermTerminfoDoesNotRequireOuterEntry(t *testing.T) {
	tool, err := exec.LookPath("infocmp")
	if err != nil {
		t.Skip("system infocmp unavailable")
	}
	cmd := exec.Command(tool, "xterm-256color")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "TERM=st-missing-outer-entry", "TERMINFO=" + t.TempDir()}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("standard child terminfo unavailable: %v %s", err, out)
	}
	if !bytes.Contains(out, []byte("colors#256")) && !bytes.Contains(out, []byte("colors#0x100")) {
		t.Fatal("incorrect terminfo colour profile")
	}
}

func TestRealVimRetainsUnsavedWideAndCombiningText(t *testing.T) {
	vim, err := exec.LookPath("vim")
	if err != nil {
		t.Skip("Vim unavailable")
	}
	d := testLaunch(privateTestDir(t), "vim", "").Definition
	d.Executable, d.Args = vim, []string{"-Nu", "NONE", "-i", "NONE", "-n", "-N", "--cmd", "set encoding=utf-8"}
	d.Environment["HOME"] = t.TempDir()
	d.Environment["LC_ALL"] = "C.UTF-8"
	if runtime.GOOS == "darwin" {
		d.Environment["LC_ALL"] = "en_US.UTF-8"
	}
	p, err := startProcess(d)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.stop(true); p.dispose() }()
	await(t, func() bool { return strings.Contains(processText(p), "~") })
	if err = p.writeBytes([]byte("iVIM_UNSAVED 界é")); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { return strings.Contains(processText(p), "VIM_UNSAVED 界é") })
	if _, err = p.resize(100, 30); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { return strings.Contains(processText(p), "VIM_UNSAVED 界é") })
}

func TestRealZshForegroundSuspendResumeAndInterrupt(t *testing.T) {
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("Zsh unavailable")
	}
	d := testLaunch(privateTestDir(t), "zsh", "").Definition
	d.Executable, d.Args = zsh, []string{"-f", "-i"}
	d.Environment["HOME"] = t.TempDir()
	d.Environment["PS1"] = "ZSH_READY> "
	p, err := startProcess(d)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.stop(true); p.dispose() }()
	await(t, func() bool { return strings.Contains(processText(p), "ZSH_READY>") && fgGroup(p) == p.cmd.Process.Pid })
	if err = p.writeBytes([]byte("sleep 30\r")); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { return fgGroup(p) > 0 && fgGroup(p) != p.cmd.Process.Pid })
	if err = p.writeBytes([]byte{26}); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { return fgGroup(p) == p.cmd.Process.Pid })
	if err = p.writeBytes([]byte("fg\r")); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { return fgGroup(p) > 0 && fgGroup(p) != p.cmd.Process.Pid })
	if err = p.writeBytes([]byte{3}); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { return fgGroup(p) == p.cmd.Process.Pid })
	if err = p.writeBytes([]byte("printf 'ZSH_STATUS_%s\\n' \"$?\"\r")); err != nil {
		t.Fatal(err)
	}
	await(t, func() bool { return strings.Contains(processText(p), "ZSH_STATUS_130") })
}

func TestOutOfRangeScrollMarginsDoNotEscapeLiveGrid(t *testing.T) {
	for _, margins := range []string{
		"\x1b[1;4r", "\x1b[2;99999r", "\x1b[99998;99999r",
		"\x1b[?69h\x1b[1;9s", "\x1b[?69h\x1b[2;99999s",
	} {
		for _, scroll := range []string{"\x1b[S", "\x1b[T", "\x1b[L", "\x1b[M", "\n", "\x1bM"} {
			t.Run(fmt.Sprintf("%q/%q", margins, scroll), func(t *testing.T) {
				e := vt.NewEmulator(8, 3)
				defer e.Close()
				e.SetScrollbackSize(ScrollbackLines)
				_, _ = e.WriteString("a\r\nb\r\nc\x1b[H" + margins + scroll)
				pos := e.CursorPosition()
				if pos.X < 0 || pos.X >= 8 || pos.Y < 0 || pos.Y >= 3 || e.RetainedScrollbackLen() > ScrollbackLines {
					t.Fatal("invalid margins escaped bounded grid", pos)
				}
			})
		}
	}
}
