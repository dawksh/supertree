package nativeconfig

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInitCreatesAStarterConfigAndPreservesEdits(t *testing.T) {
	t.Setenv("ST_NATIVE_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "config root"))
	path := Path("")
	if err := Init(path); err != nil {
		t.Fatal(err)
	}
	config, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if config.Source != path || config.Theme.Motion != "off" || len(config.TabOrder()) != 3 {
		t.Fatalf("unexpected initialized config: %+v", config)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("starter config permissions: %v, %v", info, err)
	}
	if err := os.WriteFile(path, []byte("version = 1\n[theme]\nname = 'light'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Init(path); err != nil {
		t.Fatal(err)
	}
	config, err = Load("")
	if err != nil || config.Theme.Name != "light" {
		t.Fatalf("init replaced user theme: %+v, %v", config.Theme, err)
	}
	if err := Init(filepath.Dir(path)); err == nil {
		t.Fatal("init accepted a directory as the config file")
	}
}

func TestStrictNativeRecipes(t *testing.T) {
	good := "version=1\n[programs.shell]\nrole='shell'\nfresh_argv=['/bin/sh','-c','printf literal']\ncwd='.'\n"
	c, err := Decode(strings.NewReader(good))
	if err != nil {
		t.Fatal(err)
	}
	d, err := c.Resolve("shell", "workspace", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Args) != 2 || d.Args[1] != "printf literal" {
		t.Fatal("argv was shell-split")
	}
	for _, bad := range []string{strings.Replace(good, "version=1", "version=2", 1), good + "unknown=true\n", good + "cwd='nested'\n", strings.Replace(good, "cwd='.'", "cwd='/'", 1), strings.Repeat("x", (64<<10)+1)} {
		if _, err = Decode(strings.NewReader(bad)); err == nil {
			t.Fatal("invalid config accepted")
		}
	}
}

func TestExtraSplitAgentsUseFreshCommandsAndRespectConfiguredPrograms(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	c, err := Decode(strings.NewReader("version=1\n"))
	if err != nil {
		t.Fatal(err)
	}
	if agents := c.ExtraSplitAgents(); len(agents) != 0 {
		t.Fatalf("offered missing agents: %v", agents)
	}
	for _, bin := range []string{"codex", "claude", "opencode"} {
		if err := os.WriteFile(filepath.Join(dir, bin), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	agents := c.ExtraSplitAgents()
	if len(agents) != 2 || agents[0].FreshArgv[0] != "claude" || agents[1].FreshArgv[0] != "opencode" {
		t.Fatalf("expected alternatives to default Codex, got %v", agents)
	}
	if len(c.Programs) != 3 || strings.Join(c.TabOrder(), ",") != "agent,editor,shell" {
		t.Fatal("agent discovery changed startup programs")
	}
	c.Programs["agent"] = Program{Role: "agent", FreshArgv: []string{filepath.Join(dir, "claude"), "--custom"}, Cwd: "."}
	c.Programs["OpenCode"] = Program{Role: "custom", FreshArgv: []string{"wrapper"}, Cwd: "."}
	alternatives := c.ExtraSplitAgents()
	if len(alternatives) != 1 {
		t.Fatalf("configured agents duplicated: %v", alternatives)
	}
	root := t.TempDir()
	for _, p := range append(agents, alternatives...) {
		def, err := p.Resolve("ws", root, false)
		if err != nil {
			t.Fatal(err)
		}
		wantArgs := ""
		if p.FreshArgv[0] == "codex" {
			wantArgs = "--no-daemon"
		}
		if def.Directory != root || def.Executable != filepath.Join(dir, p.FreshArgv[0]) || strings.Join(def.Args, " ") != wantArgs || len(p.ResumeArgv) != 0 {
			t.Fatalf("unexpected split command %q %q in %q", def.Executable, def.Args, def.Directory)
		}
	}
}

func TestBindingsOnlyConfigInheritsRecipesAndRejectsUnknownKeyboardFields(t *testing.T) {
	c, err := Decode(strings.NewReader("version=1\n[bindings]\n'buffer.pick'='ctrl+b'\n[keyboard]\nprefix='ctrl+x'\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Programs) != 3 || c.Bindings["buffer.pick"] != "ctrl+b" || c.Keyboard.Prefix != "ctrl+x" {
		t.Fatal("key-only config lost defaults")
	}
	if _, err = Decode(strings.NewReader("version=1\n[keyboard]\nunknown=true\n")); err == nil {
		t.Fatal("unknown keyboard field accepted")
	}
}

func TestTabOrderFollowsConfiguredTabsOrDefaults(t *testing.T) {
	c, err := Decode(strings.NewReader("version=1\n[programs.zz]\nrole='custom'\nfresh_argv=['/bin/sh']\ncwd='.'\n[programs.shell]\nrole='shell'\nfresh_argv=['/bin/sh']\ncwd='.'\n[programs.agent]\nrole='agent'\nfresh_argv=['/bin/sh']\ncwd='.'\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.TabOrder(), ","); got != "agent,shell,zz" {
		t.Fatalf("default order = %s", got)
	}
	c, err = Decode(strings.NewReader("version=1\ntabs=['shell','editor']\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.TabOrder(), ","); got != "shell,editor" {
		t.Fatalf("configured order = %s", got)
	}
	for _, bad := range []string{"version=1\ntabs=['missing']\n", "version=1\ntabs=['shell','shell']\n"} {
		if _, err = Decode(strings.NewReader(bad)); err == nil {
			t.Fatal("invalid tabs accepted")
		}
	}
}

func TestResumeEnvThemeAndSidebarAreValidatedWithLocations(t *testing.T) {
	good := "version=1\n[theme]\nname='light'\nmotion='subtle'\n[sidebar]\nvisible=false\nwidth=30\n[programs.agent]\nrole='agent'\nfresh_argv=['/bin/sh','-c','fresh']\nresume_argv=['/bin/sh','-c','resume']\ncwd='.'\nenv={ AGENT_MODE='x' }\n"
	c, err := Decode(strings.NewReader(good))
	if err != nil {
		t.Fatal(err)
	}
	if c.ThemeName() != "light" || c.Theme.Motion != "subtle" || c.SidebarVisible() || c.Sidebar.Width != 30 {
		t.Fatalf("theme/sidebar lost: %+v", c)
	}
	root := t.TempDir()
	fresh, err := c.Resolve("agent", "ws", root)
	if err != nil {
		t.Fatal(err)
	}
	resume, err := c.ResolveResume("agent", "ws", root)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Args[1] != "fresh" || resume.Args[1] != "resume" || resume.Environment["AGENT_MODE"] != "x" || resume.Directory != fresh.Directory {
		t.Fatalf("resume definition: %+v", resume)
	}
	if _, err = Config.ResolveResume(Config{Programs: map[string]Program{"shell": {FreshArgv: []string{"/bin/sh"}, Cwd: "."}}}, "shell", "ws", root); err == nil {
		t.Fatal("resolved resume without resume_argv")
	}
	for bad, want := range map[string]string{
		"version=1\n[theme]\nname='neon'\n":                                               "theme.name",
		"version=1\n[theme]\nmotion='animate'\n":                                          "theme.motion",
		"version=1\n[sidebar]\nwidth=3\n":                                                 "sidebar.width",
		"version=1\n[sidebar]\ncolor=1\n":                                                 "unknown field sidebar.color",
		"version=1\n\nversion=2\n":                                                        "line 3",
		strings.Replace(good, "resume_argv=['/bin/sh'", "resume_argv=['']+['/bin/sh'", 1): "line",
		strings.Replace(good, "AGENT_MODE='x'", "'A=B'='x'", 1):                           "programs.agent",
	} {
		if _, err = Decode(strings.NewReader(bad)); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%q: err %v; want %q", bad, err, want)
		}
	}
}

func TestEffectiveShowsSourceAndDefaults(t *testing.T) {
	t.Setenv("ST_THEME", "ansi")
	c, err := Decode(strings.NewReader("version=1\n[bindings]\n'buffer.pick'='ctrl+b'\n"))
	if err != nil {
		t.Fatal(err)
	}
	c.Source = "/tmp/config.toml"
	text, err := c.Effective()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# source: /tmp/config.toml", "from built-in defaults: programs, tabs", `tabs = ["agent", "editor", "shell"]`, `name = "ansi"`, `"buffer.pick" = "ctrl+b"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("effective config lacks %q:\n%s", want, text)
		}
	}
	if _, err = Decode(strings.NewReader(strings.SplitN(text, "\n", 4)[3])); err != nil {
		t.Fatalf("effective config does not round-trip: %v\n%s", err, text)
	}
}

func TestNativeThemeDefaultsToTerminalAndPreservesOverrides(t *testing.T) {
	t.Setenv("ST_THEME", "")
	c, err := Decode(strings.NewReader("version=1\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.ThemeName(); got != "ansi" {
		t.Fatalf("native default must use the terminal palette, got %q", got)
	}
	effective, err := c.Effective()
	if err != nil || !strings.Contains(effective, `name = "ansi"`) {
		t.Fatalf("effective config must expose the terminal default: %v\n%s", err, effective)
	}
	t.Setenv("ST_THEME", "light")
	if got := c.ThemeName(); got != "light" {
		t.Fatalf("environment override lost: %q", got)
	}
	c.Theme.Name = "dark"
	if got := c.ThemeName(); got != "dark" {
		t.Fatalf("explicit native theme must take precedence: %q", got)
	}
}

func TestFromLegacyKeepsOrderAndShellStrings(t *testing.T) {
	text, err := FromLegacy(map[string]string{"ST_WINDOWS": "shell agent logs", "ST_HARNESS": "custom", "ST_HARNESS_COMMAND": "my-agent --flag 'a b'", "ST_HARNESS_RESUME_COMMAND": "my-agent --resume", "ST_SHELL": "/bin/zsh", "ST_TAB_logs": "tail -f log | grep x"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := Decode(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.TabOrder(), ","); got != "shell,agent,logs" {
		t.Fatalf("order = %s", got)
	}
	a := c.Programs["agent"]
	if a.FreshArgv[0] != "bash" || a.FreshArgv[2] != "my-agent --flag 'a b'" || a.ResumeArgv[4] != "my-agent --resume" || a.ResumeArgv[5] != a.FreshArgv[2] {
		t.Fatalf("agent = %+v", a)
	}
	// Like the legacy launcher, a failed resume falls back to a fresh start.
	out, err := exec.Command(a.ResumeArgv[0], append(a.ResumeArgv[1:4], "printf resumed; false", "printf fresh")...).Output()
	if err != nil || string(out) != "resumedfresh" {
		t.Fatalf("resume fallback ran %q: %v", out, err)
	}
	if c.Programs["logs"].FreshArgv[2] != "tail -f log | grep x" || c.Programs["shell"].FreshArgv[0] != "/bin/zsh" {
		t.Fatalf("programs = %+v", c.Programs)
	}
	text, err = FromLegacy(map[string]string{"ST_HARNESS": "codex", "ST_EDITOR_THEME": "/lib/program-theme.lua", "ST_THEME": "light"})
	if err == nil {
		c, err = Decode(strings.NewReader(text))
	}
	if e := c.Programs["editor"]; err != nil || len(e.FreshArgv) != 3 || !strings.Contains(e.FreshArgv[2], "pcall") || e.Env["ST_EDITOR_THEME"] != "/lib/program-theme.lua" || e.Env["ST_THEME"] != "light" || e.Env["ST_PROGRAM_THEME"] != "workspace" {
		t.Fatalf("editor theme not imported: %v %+v", err, c.Programs["editor"])
	}
	if !strings.Contains(text, "does not drop into a shell") {
		t.Fatal("import hides the exit-behavior difference")
	}
	if err != nil || !strings.Contains(text, `resume_argv = ["codex", "--no-daemon", "resume", "--last"]`) || !strings.Contains(text, `tabs = ["agent", "editor", "shell"]`) {
		t.Fatalf("codex import: %v\n%s", err, text)
	}
	if _, err = FromLegacy(map[string]string{"ST_WINDOWS": "missing"}); err == nil {
		t.Fatal("imported a window without its ST_TAB command")
	}
}

func TestHostTerminalLimit(t *testing.T) {
	for _, value := range []string{"0", "-1", "129", "1.5", "'24'", "false"} {
		_, err := Decode(strings.NewReader("version=1\n[host]\nmax_terminals=" + value + "\n"))
		if err == nil || !strings.Contains(err.Error(), "line 3") || !strings.Contains(err.Error(), "host.max_terminals") {
			t.Errorf("%s: %v", value, err)
		}
	}
	for _, suffix := range []string{"", "[host]\nmax_terminals=1", "host.max_terminals=128"} {
		cfg, err := Decode(strings.NewReader("version=1\n" + suffix))
		if err != nil {
			t.Fatal(err)
		}
		text, err := cfg.Effective()
		if err != nil {
			t.Fatal(err)
		}
		if suffix == "" && strings.Contains(text, "[host]") {
			t.Fatal("unset host settings emitted for older clients")
		}
		parsed, err := Decode(strings.NewReader(text))
		if err != nil || parsed.Host != cfg.Host || (suffix != "") != (cfg.Host.MaxTerminals != 0) {
			t.Fatalf("limit did not round trip: %s %v", text, err)
		}
	}
}
