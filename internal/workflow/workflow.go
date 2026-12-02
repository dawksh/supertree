package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/dawksh/supertree/internal/command"
)

const (
	MaxSteps  = 64
	MaxRepeat = 16
	MaxMacros = 32
)

type Parameter struct {
	Type    string `toml:"type" json:"type"`
	Default string `toml:"default,omitempty" json:"default,omitempty"`
}
type Step struct {
	Action string         `toml:"action" json:"action"`
	As     string         `toml:"as,omitempty" json:"as,omitempty"`
	Args   map[string]any `toml:"args,omitempty" json:"args,omitempty"`
}
type Definition struct {
	Version    int                  `toml:"version" json:"version"`
	Parameters map[string]Parameter `toml:"parameters,omitempty" json:"parameters,omitempty"`
	Steps      []Step               `toml:"steps" json:"steps"`
}

var namePattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,47}$`)

func ValidName(s string) bool { return namePattern.MatchString(s) }
func plain(s string) bool     { return len(s) <= 4096 && !strings.ContainsFunc(s, unicode.IsControl) }
func reference(s string) ([]string, bool) {
	if !strings.HasPrefix(s, "${") || !strings.HasSuffix(s, "}") {
		return nil, false
	}
	return strings.Split(s[2:len(s)-1], "."), true
}
func paramType(p Parameter) string {
	if p.Type == "integer" {
		return "integer"
	}
	return "string"
}

func Validate(def Definition) error {
	encoded, err := json.Marshal(def)
	if err != nil {
		return fmt.Errorf("workflow contains unsupported data")
	}
	if len(encoded) > 64<<10 {
		return fmt.Errorf("workflow exceeds 64 KiB")
	}
	if def.Version != 1 || len(def.Steps) == 0 || len(def.Steps) > MaxSteps || len(def.Parameters) > 16 {
		return fmt.Errorf("workflow requires version 1, 1..64 steps and at most 16 parameters")
	}
	defs := map[string]command.Definition{}
	for _, d := range Registry(nil).Definitions() {
		defs[d.Name] = d
	}
	for name, p := range def.Parameters {
		if !ValidName(name) {
			return fmt.Errorf("invalid parameter name %q", name)
		}
		switch p.Type {
		case "string", "branch", "repository", "base", "program", "integer":
		default:
			return fmt.Errorf("parameter %s: unsupported type", name)
		}
		if p.Default != "" {
			if _, err := ParameterValue(p, p.Default); err != nil {
				return fmt.Errorf("parameter %s: %w", name, err)
			}
		}
	}
	results := map[string]map[string]any{}
	for i, step := range def.Steps {
		d, ok := defs[step.Action]
		if !ok || !d.Recordable || len(d.SensitiveArguments) != 0 {
			return fmt.Errorf("step %d: action %q is not recordable", i+1, step.Action)
		}
		args := map[string]any{}
		if len(step.Args) > 8 {
			return fmt.Errorf("step %d: too many arguments", i+1)
		}
		for key, value := range step.Args {
			if s, ok := value.(string); ok {
				if !plain(s) {
					return fmt.Errorf("step %d: invalid text", i+1)
				}
				if ref, yes := reference(s); yes {
					var typ string
					switch {
					case len(ref) == 2 && ref[0] == "params":
						p, ok := def.Parameters[ref[1]]
						if !ok {
							return fmt.Errorf("step %d: unknown parameter", i+1)
						}
						typ = paramType(p)
					case len(ref) == 3 && ref[0] == "steps":
						properties := results[ref[1]]
						field, ok := properties[ref[2]].(map[string]any)
						if !ok {
							return fmt.Errorf("step %d: missing/forward result selector", i+1)
						}
						typ, _ = field["type"].(string)
					default:
						return fmt.Errorf("step %d: invalid selector", i+1)
					}
					if typ == "integer" {
						value = 0
					} else if typ == "string" {
						value = ""
					} else {
						return fmt.Errorf("step %d: unsupported result type", i+1)
					}
				} else if strings.Contains(s, "${") {
					return fmt.Errorf("step %d: selectors must occupy the entire value", i+1)
				}
			}
			args[key] = value
		}
		raw, err := json.Marshal(args)
		if err != nil {
			return err
		}
		if err = command.ValidateArguments(raw, d.ArgumentSchema); err != nil {
			return fmt.Errorf("step %d: %w", i+1, err)
		}
		if err := checkData(step.Action, knownArguments(step, nil)); err != nil {
			return fmt.Errorf("step %d: %w", i+1, err)
		}
		if step.As != "" {
			if !ValidName(step.As) || results[step.As] != nil {
				return fmt.Errorf("step %d: invalid or duplicate result name", i+1)
			}
			results[step.As], _ = d.ResultSchema["properties"].(map[string]any)
		}
	}
	return nil
}

func ParameterValue(p Parameter, s string) (any, error) {
	if !plain(s) {
		return nil, fmt.Errorf("parameter contains controls or exceeds 4096 bytes")
	}
	if p.Type == "integer" {
		var n int
		if _, err := fmt.Sscanf(s, "%d", &n); err != nil || fmt.Sprint(n) != s {
			return nil, fmt.Errorf("expected integer")
		}
		return n, nil
	}
	if s == "" && p.Type != "base" && p.Type != "string" {
		return nil, fmt.Errorf("parameter cannot be empty")
	}
	if p.Type == "repository" && !filepath.IsAbs(s) {
		return nil, fmt.Errorf("repository must be absolute")
	}
	if p.Type == "program" && (s == "" || len(s) > 64) {
		return nil, fmt.Errorf("invalid program name")
	}
	if p.Type == "base" && strings.HasPrefix(s, "-") {
		return nil, fmt.Errorf("base cannot start with -")
	}
	if p.Type == "branch" && (s == "" || strings.HasPrefix(s, "-") || strings.ContainsAny(s, " \t~^:?*[\\") || strings.Contains(s, "..") || strings.HasSuffix(s, "/") || strings.HasSuffix(s, ".lock")) {
		return nil, fmt.Errorf("invalid branch name")
	}
	if p.Type == "branch" {
		if s == "@" || s == "HEAD" || strings.Contains(s, "@{") || strings.HasSuffix(s, ".") {
			return nil, fmt.Errorf("invalid branch name")
		}
		for _, part := range strings.Split(s, "/") {
			if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
				return nil, fmt.Errorf("invalid branch name")
			}
		}
	}
	return s, nil
}

func Parameters(def Definition) []string {
	out := []string{}
	for name := range def.Parameters {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func knownArguments(step Step, params map[string]any) map[string]any {
	args := map[string]any{}
	for key, value := range step.Args {
		if text, ok := value.(string); ok {
			if ref, yes := reference(text); yes {
				if ref[0] == "steps" {
					continue
				}
				if params == nil {
					continue
				}
				value = params[ref[1]]
			}
		}
		args[key] = value
	}
	return args
}
func checkData(action string, args map[string]any) error {
	if value, ok := args["tabs"]; ok {
		if _, err := tabSelection(value); err != nil {
			return err
		}
	}
	for field, kind := range map[string]string{"branch": "branch", "repository": "repository", "base": "base", "program": "program"} {
		if value, ok := args[field]; ok {
			s, yes := value.(string)
			if !yes {
				return fmt.Errorf("%s must be text", field)
			}
			if _, err := ParameterValue(Parameter{Type: kind}, s); err != nil {
				return fmt.Errorf("%s: %w", field, err)
			}
		}
	}
	if value, ok := args["axis"]; ok {
		axis, yes := value.(string)
		if !yes || axis != "columns" && axis != "rows" && !(axis == "" && action != "layout.resize") {
			return fmt.Errorf("axis must be columns or rows")
		}
	}
	if value, ok := args["ratio"]; ok {
		n, err := strconv.Atoi(fmt.Sprint(value))
		if err != nil || n < 5 || n > 95 {
			return fmt.Errorf("ratio must be 5..95")
		}
	}
	for _, field := range []string{"workspace_id", "terminal_id"} {
		if value, ok := args[field]; ok {
			s, yes := value.(string)
			if !yes || s == "" || len(s) > 128 || !plain(s) {
				return fmt.Errorf("%s must name a bounded existing identity", field)
			}
		}
	}
	return nil
}

func tabSelection(value any) ([]string, error) {
	raw, err := json.Marshal(value)
	var tabs []string
	if err != nil || json.Unmarshal(raw, &tabs) != nil || len(tabs) < 1 || len(tabs) > 32 {
		return nil, fmt.Errorf("tabs must select 1..32 distinct program recipes")
	}
	seen := map[string]bool{}
	for _, name := range tabs {
		if _, err := ParameterValue(Parameter{Type: "program"}, name); err != nil || seen[name] {
			return nil, fmt.Errorf("tabs must select distinct valid program recipes")
		}
		seen[name] = true
	}
	return tabs, nil
}

// Programs reports recipe names known before execution, including parameter
// values and explicit starting tabs. Dynamic prior-result selectors stay deferred
// to their owning step.
func Programs(def Definition, values map[string]string) []string {
	params := map[string]any{}
	for name, p := range def.Parameters {
		s, ok := values[name]
		if !ok {
			s = p.Default
		}
		if s != "" {
			params[name] = s
		}
	}
	return programs(def, params)
}

// StaticPrograms reports literal recipe names without resolving parameter
// defaults, which the user can override before a run.
func StaticPrograms(def Definition) []string { return programs(def, nil) }

func programs(def Definition, params map[string]any) []string {
	names := []string{}
	for _, step := range def.Steps {
		args := knownArguments(step, params)
		if name, ok := args["program"].(string); ok && name != "" {
			names = append(names, name)
		}
		if value, ok := args["tabs"]; ok {
			if tabs, err := tabSelection(value); err == nil {
				names = append(names, tabs...)
			}
		}
	}
	return names
}

type Call struct {
	ID     string
	Action string
	Args   json.RawMessage
}
type Outcome struct {
	RequestID  string                     `json:"request_id,omitempty"`
	Parameters map[string]any             `json:"parameters,omitempty"`
	RunID      string                     `json:"run_id"`
	Completed  int                        `json:"completed"`
	Total      int                        `json:"total"`
	Current    string                     `json:"current,omitempty"`
	Error      string                     `json:"error,omitempty"`
	Results    map[string]json.RawMessage `json:"results"`
}

// Run freezes both the definition and parameters before any effect. No retry,
// sleep, raw input, recursive invocation or compensation is hidden here. A lost
// acknowledgement stops at that step and retains prior results for inspection.
func Run(ctx context.Context, id string, def Definition, values map[string]string, repeat int, execute func(context.Context, Call) (json.RawMessage, error), progress func(Outcome)) Outcome {
	out := Outcome{RunID: id, Total: len(def.Steps) * repeat, Results: map[string]json.RawMessage{}}
	fail := func(err error) Outcome { out.Error = err.Error(); return out }
	if repeat < 1 || repeat > MaxRepeat {
		return fail(fmt.Errorf("repeat must be 1..16"))
	}
	if err := Validate(def); err != nil {
		return fail(err)
	}
	data, _ := json.Marshal(def)
	_ = json.Unmarshal(data, &def)
	params := map[string]any{}
	for name, p := range def.Parameters {
		s, ok := values[name]
		if !ok {
			s = p.Default
		}
		v, err := ParameterValue(p, s)
		if err != nil {
			return fail(fmt.Errorf("parameter %s: %w", name, err))
		}
		params[name] = v
	}
	for name := range values {
		if _, ok := def.Parameters[name]; !ok {
			return fail(fmt.Errorf("unknown parameter %s", name))
		}
	}
	out.Parameters = params
	for i, step := range def.Steps {
		if err := checkData(step.Action, knownArguments(step, params)); err != nil {
			return fail(fmt.Errorf("step %d: %w", i+1, err))
		}
	}
	for iteration := 0; iteration < repeat; iteration++ {
		results := map[string]map[string]any{}
		for i, step := range def.Steps {
			if err := ctx.Err(); err != nil {
				return fail(err)
			}
			out.Current = fmt.Sprintf("%d/%d %s", out.Completed+1, out.Total, step.Action)
			if progress != nil {
				copy := out
				copy.Results = map[string]json.RawMessage{}
				for k, v := range out.Results {
					copy.Results[k] = append(json.RawMessage(nil), v...)
				}
				progress(copy)
			}
			args := map[string]any{}
			for k, v := range step.Args {
				if s, ok := v.(string); ok {
					if ref, yes := reference(s); yes {
						if ref[0] == "params" {
							v = params[ref[1]]
						} else {
							v = results[ref[1]][ref[2]]
							if v == nil || v == "" {
								return fail(fmt.Errorf("step %d: result %s is unavailable", i+1, s))
							}
						}
					}
				}
				args[k] = v
			}
			raw, _ := json.Marshal(args)
			if err := checkData(step.Action, args); err != nil {
				return fail(fmt.Errorf("step %d: %w", i+1, err))
			}
			out.RequestID = fmt.Sprintf("%s-%d-%d", id, iteration, i)
			result, err := execute(ctx, Call{ID: out.RequestID, Action: step.Action, Args: raw})
			if err != nil {
				if len(result) > 0 && json.Valid(result) {
					out.Results["failed_step"] = append(json.RawMessage(nil), result...)
				}
				return fail(err)
			}
			var obj map[string]any
			if err = json.Unmarshal(result, &obj); err != nil {
				return fail(fmt.Errorf("invalid action result"))
			}
			if step.As != "" {
				results[step.As] = obj
				out.Results[fmt.Sprintf("%d.%s", iteration+1, step.As)] = append(json.RawMessage(nil), result...)
			}
			out.Completed++
		}
	}
	out.Current = ""
	return out
}
