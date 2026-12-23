// Package nativeconfig reads the trusted user configuration once per client.
// Program arguments are literal argv; project files and shell text are not run.
package nativeconfig

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/dawksh/supertree/internal/terminal"
	"github.com/dawksh/supertree/internal/workflow"
)

type Program struct {
	Role       string            `toml:"role"`
	FreshArgv  []string          `toml:"fresh_argv"`
	ResumeArgv []string          `toml:"resume_argv,omitempty"`
	Cwd        string            `toml:"cwd"`
	Env        map[string]string `toml:"env,omitempty"`
}
type Keyboard struct {
	Prefix  string `toml:"prefix,omitempty"`
	Profile string `toml:"profile,omitempty"`
}
type Theme struct {
	Name   string `toml:"name,omitempty"`
	Motion string `toml:"motion,omitempty"`
}
type Sidebar struct {
	Visible *bool `toml:"visible,omitempty"`
	Width   int   `toml:"width,omitempty"`
}
type Footer struct {
	Activity bool `toml:"activity,omitempty"`
}

type Host struct {
	MaxTerminals TerminalLimit `toml:"max_terminals,omitempty"`
}

// Zero represents an omitted key. Decode explicit values here so TOML can
// report the source line for range and type errors.
type TerminalLimit int

func (n *TerminalLimit) UnmarshalTOML(value any) error {
	v, ok := value.(int64)
	if !ok || v < 1 || v > terminal.TerminalCeiling {
		return fmt.Errorf("host.max_terminals must be an integer from 1 through %d", terminal.TerminalCeiling)
	}
	*n = TerminalLimit(v)
	return nil
}

type Config struct {
	Host     Host                           `toml:"host,omitempty"`
	Macros   map[string]workflow.Definition `toml:"macros,omitempty"`
	Version  int                            `toml:"version"`
	Tabs     []string                       `toml:"tabs,omitempty"`
	Bindings map[string]string              `toml:"bindings,omitempty"`
	Keyboard Keyboard                       `toml:"keyboard,omitempty"`
	Theme    Theme                          `toml:"theme,omitempty"`
	Sidebar  Sidebar                        `toml:"sidebar,omitempty"`
	Footer   Footer                         `toml:"footer,omitempty"`
	Programs map[string]Program             `toml:"programs"`
	// Source is the file the values came from, or empty for built-in defaults.
	Source string `toml:"-"`
	// Defaulted lists top-level keys that were filled from built-in defaults.
	Defaulted []string `toml:"-"`
}

var themes = []string{"", "dark", "light", "green-soul", "ansi", "plain"}

func Path(override string) string {
	if override != "" {
		return override
	}
	if p := os.Getenv("ST_NATIVE_CONFIG"); p != "" {
		return p
	}
	root := os.Getenv("XDG_CONFIG_HOME")
	if root == "" {
		home, _ := os.UserHomeDir()
		root = filepath.Join(home, ".config")
	}
	return filepath.Join(root, "supertree", "config.toml")
}

// Init creates the starter config without replacing an existing file.
func Init(path string) error {
	info, err := os.Lstat(path)
	if err == nil {
		if info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		return fmt.Errorf("native config path is not a file: %s", path)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".config-*.toml")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = io.WriteString(f, `# Supertree native settings. Run st native config to see the effective settings.
version = 1

# Optional. Changes apply when the terminal host next starts.
# [host]
# max_terminals = 24

[theme]
# The default follows your terminal palette. Set name to dark, light, green-soul, ansi or plain.
# name = "ansi"
motion = "off"
`)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	// Install the complete file without clobbering a concurrent installer or edit.
	if err = os.Link(f.Name(), path); errors.Is(err, os.ErrExist) {
		return nil
	}
	return err
}

// Load selects one file: the override flag, then ST_NATIVE_CONFIG, then the
// user file. Only a missing user file falls back to built-in defaults.
func Load(override string) (Config, error) {
	path := Path(override)
	f, err := os.Open(path)
	if os.IsNotExist(err) && override == "" && os.Getenv("ST_NATIVE_CONFIG") == "" {
		return defaultConfig()
	}
	if err != nil {
		return Config{}, fmt.Errorf("open native config: %w", err)
	}
	defer f.Close()
	c, err := Decode(io.LimitReader(f, (64<<10)+1))
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	c.Source = path
	return c, nil
}
func defaultConfig() (Config, error) {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	return Config{Version: 1, Defaulted: []string{"programs", "tabs"}, Programs: map[string]Program{
		"agent":  builtinAgent("codex"),
		"editor": {Role: "editor", FreshArgv: []string{"nvim"}, Cwd: "."},
		"shell":  {Role: "shell", FreshArgv: []string{shell, "-l"}, Cwd: "."},
	}}, nil
}

func builtinAgent(bin string) Program {
	p := Program{Role: "agent", FreshArgv: []string{bin}, Cwd: "."}
	if bin == "codex" {
		p.FreshArgv = []string{bin, "--no-daemon"}
		p.ResumeArgv = []string{bin, "--no-daemon", "resume", "--last"}
	} else {
		p.ResumeArgv = []string{bin, "--continue"}
	}
	return p
}

// ExtraSplitAgents finds fresh, interactive choices without making them startup
// tabs or granting workflows access to programs outside the user's config.
func (c Config) ExtraSplitAgents() []Program {
	seen := map[string]bool{}
	for name, p := range c.Programs {
		seen[strings.ToLower(name)] = true
		if len(p.FreshArgv) > 0 {
			seen[filepath.Base(p.FreshArgv[0])] = true
		}
	}
	var agents []Program
	for _, bin := range []string{"codex", "claude", "opencode"} {
		if seen[bin] {
			continue
		}
		if _, err := exec.LookPath(bin); err == nil {
			p := builtinAgent(bin)
			p.ResumeArgv = nil
			agents = append(agents, p)
		}
	}
	return agents
}

func Decode(r io.Reader) (Config, error) {
	data, err := io.ReadAll(io.LimitReader(r, (64<<10)+1))
	if err != nil {
		return Config{}, err
	}
	if len(data) > 64<<10 {
		return Config{}, fmt.Errorf("native config exceeds 64 KiB")
	}
	var c Config
	meta, err := toml.Decode(string(data), &c)
	if err != nil {
		var parse toml.ParseError
		if errors.As(err, &parse) {
			return Config{}, fmt.Errorf("line %d: invalid TOML: %s", parse.Position.Line, parse.Message)
		}
		return Config{}, fmt.Errorf("invalid native TOML configuration: %v", err)
	}
	if undecoded := meta.Undecoded(); len(undecoded) != 0 {
		return Config{}, fmt.Errorf("unknown field %s", undecoded[0].String())
	}
	if c.Version != 1 || len(c.Programs) > 32 || len(c.Bindings) > 128 || len(c.Keyboard.Prefix) > 64 {
		return Config{}, fmt.Errorf("native config requires version 1, at most 32 programs/128 bindings and known fields")
	}
	if c.Keyboard.Profile != "" && c.Keyboard.Profile != "default" && c.Keyboard.Profile != "emacs" {
		return Config{}, fmt.Errorf("keyboard.profile: use default or emacs")
	}
	if len(c.Macros) > workflow.MaxMacros {
		return Config{}, fmt.Errorf("macros: at most 32 definitions")
	}
	for name, def := range c.Macros {
		if !workflow.ValidName(name) {
			return Config{}, fmt.Errorf("macros: invalid name %q", name)
		}
		if err := workflow.Validate(def); err != nil {
			return Config{}, fmt.Errorf("macros.%s: %w", name, err)
		}
	}
	if len(c.Programs) == 0 {
		defaults, err := defaultConfig()
		if err != nil {
			return Config{}, err
		}
		c.Programs = defaults.Programs
		c.Defaulted = append(c.Defaulted, "programs")
	}
	if len(c.Tabs) == 0 {
		c.Defaulted = append(c.Defaulted, "tabs")
	}
	if len(c.Tabs) > 32 {
		return Config{}, fmt.Errorf("tabs: at most 32 entries")
	}
	seen := map[string]bool{}
	for _, name := range c.Tabs {
		if _, ok := c.Programs[name]; !ok || seen[name] {
			return Config{}, fmt.Errorf("tabs: %q must name a distinct configured program", name)
		}
		seen[name] = true
	}
	for action, key := range c.Bindings {
		if action == "" || len(action) > 64 || len(key) > 64 {
			return Config{}, fmt.Errorf("bindings.%s: exceeds supported bounds", action)
		}
	}
	if !slices.Contains(themes, c.Theme.Name) {
		return Config{}, fmt.Errorf("theme.name: use dark, light, green-soul, ansi or plain")
	}
	if c.Theme.Motion != "" && c.Theme.Motion != "off" && c.Theme.Motion != "subtle" {
		return Config{}, fmt.Errorf("theme.motion: use off or subtle")
	}
	if c.Sidebar.Width != 0 && (c.Sidebar.Width < 16 || c.Sidebar.Width > 60) {
		return Config{}, fmt.Errorf("sidebar.width: use 16 through 60 columns")
	}
	for name, p := range c.Programs {
		if err := validProgram(name, p); err != nil {
			return Config{}, fmt.Errorf("programs.%s: %w", name, err)
		}
	}
	for name, def := range c.Macros {
		for _, program := range workflow.StaticPrograms(def) {
			if _, ok := c.Programs[program]; !ok {
				return Config{}, fmt.Errorf("macros.%s: unknown program recipe %q", name, program)
			}
		}
	}
	return c, nil
}

func validArgv(argv []string) bool {
	return len(argv) > 0 && len(argv) <= 256 && argv[0] != "" && !slices.ContainsFunc(argv, func(a string) bool { return strings.ContainsRune(a, 0) })
}

func validProgram(name string, p Program) error {
	if name == "" || len(name) > 64 || !validArgv(p.FreshArgv) || (p.ResumeArgv != nil && !validArgv(p.ResumeArgv)) {
		return fmt.Errorf("invalid name or argv")
	}
	if p.Role != "agent" && p.Role != "editor" && p.Role != "shell" && p.Role != "custom" {
		return fmt.Errorf("role must be agent, editor, shell or custom")
	}
	if p.Cwd == "" || filepath.IsAbs(p.Cwd) {
		return fmt.Errorf("cwd must be relative to the worktree")
	}
	if len(p.Env) > 64 {
		return fmt.Errorf("env allows at most 64 entries")
	}
	for key, value := range p.Env {
		if key == "" || strings.ContainsAny(key, "=\x00") || strings.ContainsRune(value, 0) {
			return fmt.Errorf("env %q is not a valid variable", key)
		}
	}
	return nil
}

func (c Config) Names() []string {
	names := []string{}
	for n := range c.Programs {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// TabOrder lists the programs a new buffer starts with, in tab order.
func (c Config) TabOrder() []string {
	if len(c.Tabs) > 0 {
		return slices.Clone(c.Tabs)
	}
	order := []string{}
	for _, name := range []string{"agent", "editor", "shell"} {
		if _, ok := c.Programs[name]; ok {
			order = append(order, name)
		}
	}
	for _, name := range c.Names() {
		if !slices.Contains(order, name) && len(order) < 32 {
			order = append(order, name)
		}
	}
	return order
}

// ThemeName applies the configured theme, then ST_THEME, else the terminal's
// own palette. Native defaults never change the legacy shell's theme.
func (c Config) ThemeName() string {
	if c.Theme.Name != "" {
		return c.Theme.Name
	}
	if name := os.Getenv("ST_THEME"); name != "" {
		return name
	}
	return "ansi"
}

func (c Config) SidebarVisible() bool { return c.Sidebar.Visible == nil || *c.Sidebar.Visible }

func (c Config) Resolve(name, workspace, root string) (terminal.Definition, error) {
	p, ok := c.Programs[name]
	if !ok {
		return terminal.Definition{}, fmt.Errorf("program recipe not found")
	}
	return p.Resolve(workspace, root, false)
}

// ResumeAgent selects one agent in tab order. Two agents resuming the same
// directory's last conversation could write to it concurrently.
func (c Config) ResumeAgent() string {
	for _, name := range c.TabOrder() {
		if p := c.Programs[name]; p.Role == "agent" && len(p.ResumeArgv) > 0 {
			return name
		}
	}
	return ""
}

// ResolveResume uses the recipe's resume argv to continue an agent.
func (c Config) ResolveResume(name, workspace, root string) (terminal.Definition, error) {
	return c.Programs[name].Resolve(workspace, root, true)
}

// Resolve checks the executable again at launch, even for an installed agent
// discovered when the split picker opened.
func (p Program) Resolve(workspace, root string, resume bool) (terminal.Definition, error) {
	argv := p.FreshArgv
	if resume {
		argv = p.ResumeArgv
		if len(argv) == 0 {
			return terminal.Definition{}, fmt.Errorf("program recipe has no resume_argv")
		}
	}
	if len(argv) == 0 {
		return terminal.Definition{}, fmt.Errorf("program recipe has no fresh_argv")
	}
	executable, err := exec.LookPath(argv[0])
	if err != nil {
		return terminal.Definition{}, fmt.Errorf("recipe executable is unavailable")
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return terminal.Definition{}, err
	}
	environment := map[string]string{}
	for _, entry := range os.Environ() {
		if key, value, found := strings.Cut(entry, "="); found {
			environment[key] = value
		}
	}
	for key, value := range p.Env {
		environment[key] = value
	}
	definition := terminal.Definition{WorkspaceID: workspace, Executable: executable, Args: slices.Clone(argv[1:]), Directory: filepath.Join(root, p.Cwd), Environment: environment, Columns: 80, Rows: 24}
	return definition, definition.Validate()
}

// Effective renders the active configuration as TOML with its source, marking
// keys that came from built-in defaults instead of the file.
func (c Config) Effective() (string, error) {
	var b strings.Builder
	source := c.Source
	if source == "" {
		source = "built-in defaults (no config file)"
	}
	fmt.Fprintf(&b, "# source: %s\n", source)
	if len(c.Defaulted) > 0 {
		fmt.Fprintf(&b, "# from built-in defaults: %s\n", strings.Join(c.Defaulted, ", "))
	}
	shown := c
	shown.Tabs = c.TabOrder()
	if shown.Theme.Name == "" {
		shown.Theme.Name = c.ThemeName()
		fmt.Fprintf(&b, "# theme.name follows ST_THEME when set, otherwise the terminal palette (ansi)\n")
	}
	if err := toml.NewEncoder(&b).Encode(shown); err != nil {
		return "", err
	}
	return b.String(), nil
}
