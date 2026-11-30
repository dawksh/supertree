package nativeconfig

import (
	"fmt"
	"strings"

	"github.com/BurntSushi/toml"
)

// FromLegacy converts the resolved shell settings (ST_WINDOWS, ST_HARNESS,
// ST_HARNESS_COMMAND, ST_HARNESS_RESUME_COMMAND, ST_SHELL, ST_TAB_<name>) into a
// native config. Command strings were run by the shell, so they stay shell
// strings under /bin/sh -c instead of being split into argv here.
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
			c.Programs["editor"] = Program{Role: "editor", FreshArgv: []string{"nvim"}, Cwd: "."}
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
		p.FreshArgv = []string{"/bin/sh", "-c", command}
		if resume := settings["ST_HARNESS_RESUME_COMMAND"]; resume != "" {
			p.ResumeArgv = []string{"/bin/sh", "-c", resume}
		}
		return p, "agent: custom harness commands run through /bin/sh -c, as in the shell config", nil
	}
	return p, "", nil
}
