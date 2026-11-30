// Package nativeconfig reads the trusted user configuration once per client.
// Program arguments are literal argv; project files and shell text are not run.
package nativeconfig

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"

	"github.com/BurntSushi/toml"
	"github.com/dawksh/supertree/internal/terminal"
)

type Program struct {
	Role      string   `toml:"role"`
	FreshArgv []string `toml:"fresh_argv"`
	Cwd       string   `toml:"cwd"`
}
type Keyboard struct {
	Prefix string `toml:"prefix"`
}

type Config struct {
	Bindings map[string]string  `toml:"bindings"`
	Keyboard Keyboard           `toml:"keyboard"`
	Version  int                `toml:"version"`
	Programs map[string]Program `toml:"programs"`
	Tabs     []string           `toml:"tabs"`
}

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
	return Decode(io.LimitReader(f, (64<<10)+1))
}
func defaultConfig() (Config, error) {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	return Config{Version: 1, Programs: map[string]Program{"agent": {Role: "agent", FreshArgv: []string{"codex", "--no-daemon"}, Cwd: "."}, "editor": {Role: "editor", FreshArgv: []string{"nvim"}, Cwd: "."}, "shell": {Role: "shell", FreshArgv: []string{shell, "-l"}, Cwd: "."}}}, nil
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
		return Config{}, fmt.Errorf("invalid native TOML configuration")
	}
	if len(meta.Undecoded()) != 0 || c.Version != 1 || len(c.Programs) > 32 || len(c.Bindings) > 128 || len(c.Keyboard.Prefix) > 64 {
		return Config{}, fmt.Errorf("native config requires version 1, at most 32 programs/128 bindings and known fields")
	}
	if len(c.Programs) == 0 {
		defaults, err := defaultConfig()
		if err != nil {
			return Config{}, err
		}
		c.Programs = defaults.Programs
	}
	if len(c.Tabs) > 32 {
		return Config{}, fmt.Errorf("native config allows at most 32 tabs")
	}
	seen := map[string]bool{}
	for _, name := range c.Tabs {
		if _, ok := c.Programs[name]; !ok || seen[name] {
			return Config{}, fmt.Errorf("native tabs must name distinct configured programs")
		}
		seen[name] = true
	}
	for action, key := range c.Bindings {
		if action == "" || len(action) > 64 || len(key) > 64 {
			return Config{}, fmt.Errorf("native binding exceeds supported bounds")
		}
	}
	for name, p := range c.Programs {
		if name == "" || len(name) > 64 || len(p.FreshArgv) == 0 || len(p.FreshArgv) > 256 || p.FreshArgv[0] == "" || (p.Role != "agent" && p.Role != "editor" && p.Role != "shell" && p.Role != "custom") || p.Cwd == "" || filepath.IsAbs(p.Cwd) {
			return Config{}, fmt.Errorf("invalid native program recipe")
		}
	}
	return c, nil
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
func (c Config) Resolve(name, workspace, root string) (terminal.Definition, error) {
	p, ok := c.Programs[name]
	if !ok {
		return terminal.Definition{}, fmt.Errorf("program recipe not found")
	}
	executable, err := exec.LookPath(p.FreshArgv[0])
	if err != nil {
		return terminal.Definition{}, fmt.Errorf("recipe executable is unavailable")
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return terminal.Definition{}, err
	}
	environment := map[string]string{}
	for _, entry := range os.Environ() {
		for i := range entry {
			if entry[i] == '=' {
				environment[entry[:i]] = entry[i+1:]
				break
			}
		}
	}
	definition := terminal.Definition{WorkspaceID: workspace, Executable: executable, Args: p.FreshArgv[1:], Directory: filepath.Join(root, p.Cwd), Environment: environment, Columns: 80, Rows: 24}
	return definition, definition.Validate()
}
