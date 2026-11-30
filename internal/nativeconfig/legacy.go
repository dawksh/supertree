package nativeconfig

import (
	"fmt"
	"strings"

	"github.com/BurntSushi/toml"
)

// FromLegacy converts the resolved shell settings (ST_WINDOWS, ST_HARNESS,
// ST_HARNESS_COMMAND, ST_HARNESS_RESUME_COMMAND, ST_SHELL, ST_TAB_<name>, and the
// editor theme values) into a native config. Command strings stay shell strings
// run by the same shell the legacy launcher used, instead of being split here.
func FromLegacy(settings map[string]string) (string, error) {
	c := Config{Version: 1, Programs: map[string]Program{}}
	shell := settings["ST_SHELL"]
	if shell == "" {
		shell = settings["SHELL"]
	}
	if shell == "" {
		shell = "/bin/sh"
	}
	windows := strings.Fields(settings["ST_WINDOWS"])
	if _, set := settings["ST_WINDOWS"]; !set {
		windows = []string{"agent", "vim", "shell"}
	}
	notes := []string{}
	for _, window := range windows {
		switch window {
		case "agent":
			p, note, err := legacyAgent(settings)
			if err != nil {
				return "", err
			}
			if note != "" {
				notes = append(notes, note)
			}
			c.Programs["agent"] = p
			c.Tabs = append(c.Tabs, "agent")
		case "vim":
			c.Programs["editor"] = legacyEditor(settings)
			c.Tabs = append(c.Tabs, "editor")
		case "shell":
			c.Programs["shell"] = Program{Role: "shell", FreshArgv: []string{shell, "-l"}, Cwd: "."}
			c.Tabs = append(c.Tabs, "shell")
		default:
			command := settings["ST_TAB_"+window]
			if command == "" {
				return "", fmt.Errorf("ST_WINDOWS names %q but ST_TAB_%s is not set", window, window)
			}
			c.Programs[window] = Program{Role: "custom", FreshArgv: []string{"/bin/sh", "-c", command}, Cwd: "."}
			c.Tabs = append(c.Tabs, window)
		}
	}
	if len(c.Tabs) == 0 {
		return "", fmt.Errorf("ST_WINDOWS has no windows to import")
	}
	var b strings.Builder
	b.WriteString("# Imported from the legacy shell config by `st native config import`.\n")
	b.WriteString("# The legacy file is unchanged; edit this file for native mode.\n")
	b.WriteString("# Unlike tmux mode, a native tab does not drop into a shell when its program\n")
	b.WriteString("# exits; it keeps the final screen until you restart it (Option-o).\n")
	for _, note := range notes {
		b.WriteString("# " + note + "\n")
	}
	if err := toml.NewEncoder(&b).Encode(c); err != nil {
		return "", err
	}
	if _, err := Decode(strings.NewReader(b.String())); err != nil {
		return "", fmt.Errorf("imported config is invalid: %w", err)
	}
	return b.String(), nil
}

func legacyAgent(settings map[string]string) (Program, string, error) {
	p := Program{Role: "agent", Cwd: "."}
	switch harness := settings["ST_HARNESS"]; harness {
	case "", "claude":
		p.FreshArgv, p.ResumeArgv = []string{"claude"}, []string{"claude", "--continue"}
	case "codex":
		p.FreshArgv, p.ResumeArgv = []string{"codex", "--no-daemon"}, []string{"codex", "--no-daemon", "resume", "--last"}
	case "openrouter":
		p.FreshArgv, p.ResumeArgv = []string{"opencode"}, []string{"opencode", "--continue"}
	default:
		command := settings["ST_HARNESS_COMMAND"]
		if command == "" {
			return p, "", fmt.Errorf("ST_HARNESS=%s needs ST_HARNESS_COMMAND", harness)
		}
		// The legacy launcher evals these in bash, and falls back to a fresh
		// start when resuming fails.
		p.FreshArgv = []string{"bash", "-c", command}
		if resume := settings["ST_HARNESS_RESUME_COMMAND"]; resume != "" {
			p.ResumeArgv = []string{"bash", "-c", `eval "$1" || eval "$2"`, "st-resume", resume, command}
		}
		return p, "agent: custom harness commands run through bash, as in the shell config", nil
	}
	return p, "", nil
}

// legacyEditor keeps tmux mode's Neovim theme. pcall skips the theme instead of
// failing if an upgrade later removes that release's theme file.
func legacyEditor(settings map[string]string) Program {
	p := Program{Role: "editor", FreshArgv: []string{"nvim"}, Cwd: "."}
	theme := settings["ST_EDITOR_THEME"]
	if theme == "" {
		return p
	}
	p.FreshArgv = append(p.FreshArgv, "--cmd", "lua pcall(function() dofile(vim.env.ST_EDITOR_THEME).setup({theme=vim.env.ST_THEME,mode=vim.env.ST_PROGRAM_THEME}) end)")
	p.Env = map[string]string{"ST_EDITOR_THEME": theme, "ST_THEME": valueOr(settings["ST_THEME"], "dark"), "ST_PROGRAM_THEME": valueOr(settings["ST_PROGRAM_THEME"], "workspace")}
	return p
}

func valueOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
