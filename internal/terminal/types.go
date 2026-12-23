// Package terminal owns native PTYs independently of control daemons and UIs.
// Only an explicit launch/restart request can execute a saved definition.
package terminal

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	uv "github.com/charmbracelet/ultraviolet"

	"github.com/dawksh/supertree/internal/buffer"
	"github.com/dawksh/supertree/internal/command"
)

const (
	ProtocolVersion  = 1
	MaxTerminals     = 24
	MaxReceipts      = 4096
	MaxMessage       = 8 << 20
	MaxRequest       = 512 << 10 // includes JSON escaping of a 64 KiB paste.
	MaxDefinition    = 32 << 10
	legacyMaxColumns = 240
	MaxColumns       = 480
	MaxRows          = 100
	ScrollbackLines  = 256
	// Admission reserves 64 MiB per retained emulator, including both screens,
	// bounded graphemes/history and the measured 4 MiB parser. This is not RSS.
	ReservationBytes      = 64 << 20
	styledCellsCapability = "styled-cells-v1"
	wideScreenCapability  = "wide-screen-v1"
)

type Definition struct {
	WorkspaceID string            `json:"workspace_id"`
	Executable  string            `json:"executable"`
	Args        []string          `json:"args"`
	Directory   string            `json:"directory"`
	Environment map[string]string `json:"environment"`
	Columns     int               `json:"columns"`
	Rows        int               `json:"rows"`
}

func (d Definition) Validate() error {
	// Launch dimensions are persisted in receipts. Grow via attachment so
	// definitions remain readable by existing hosts and rollback clients.
	if !identifier(d.WorkspaceID) || !filepath.IsAbs(d.Executable) || !filepath.IsAbs(d.Directory) || !sizeOK(d.Columns, d.Rows) || d.Columns > legacyMaxColumns {
		return failure("invalid_arguments", "launch requires workspace ID, absolute executable/cwd and a supported terminal size")
	}
	b, err := json.Marshal(d)
	if err != nil || len(b) > MaxDefinition || len(d.Args) > 256 || len(d.Environment) > 256 {
		return failure("invalid_arguments", "launch definition exceeds bounds")
	}
	for _, s := range append(append([]string{d.Executable, d.Directory}, d.Args...), d.WorkspaceID) {
		if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
			return failure("invalid_arguments", "launch contains invalid text")
		}
	}
	for k, v := range d.Environment {
		if k == "" || strings.ContainsAny(k, "=\x00") || strings.ContainsRune(v, 0) || !utf8.ValidString(k+v) {
			return failure("invalid_arguments", "invalid environment entry")
		}
	}
	return nil
}

type Launch struct {
	RequestID  string     `json:"request_id"`
	TerminalID string     `json:"terminal_id"`
	Generation int64      `json:"generation"`
	Definition Definition `json:"definition"`
}

type Target struct {
	TerminalID string `json:"terminal_id"`
	Generation int64  `json:"generation"`
}

// Info intentionally excludes argv and environment values. PID is diagnostic,
// never authority to signal/adopt a process after a host epoch changes.
type Info struct {
	TerminalID      string   `json:"terminal_id"`
	Generation      int64    `json:"generation"`
	WorkspaceID     string   `json:"workspace_id"`
	RequestID       string   `json:"request_id"`
	HostEpoch       string   `json:"host_epoch"`
	State           string   `json:"state"`
	PID             int      `json:"pid,omitempty"`
	ExitCode        *int     `json:"exit_code,omitempty"`
	Signal          int      `json:"signal,omitempty"`
	Error           string   `json:"error,omitempty"`
	EnvironmentKeys []string `json:"environment_keys"`
}

type Status struct {
	Directory     string   `json:"directory"`
	Version       int      `json:"version"`
	Namespace     string   `json:"namespace"`
	Epoch         string   `json:"epoch"`
	PID           int      `json:"pid"`
	Capabilities  []string `json:"capabilities"`
	Terminals     []Info   `json:"terminals"`
	ReservedBytes int64    `json:"reserved_bytes"`
}

// ScreenColumnLimit keeps new clients within a loaded older host's geometry.
func (s Status) ScreenColumnLimit() int {
	if s.Version == ProtocolVersion && slices.Contains(s.Capabilities, wideScreenCapability) {
		return MaxColumns
	}
	return legacyMaxColumns
}

// Request is private local transport, not an agent terminal-input primitive.
// Connections negotiate hello; advertised streams can instead carry an already
// observed exact host epoch. All mutations still require that epoch.
type Binding struct {
	TerminalID string          `json:"terminal_id"`
	Location   buffer.Location `json:"location"`
	Version    int64           `json:"version"`
}

// Placement is private coordination between the native core and host.
// A prepared operation fences writers without touching the PTY or its size.
type Placement struct {
	OperationID string    `json:"operation_id"`
	View        string    `json:"view,omitempty"`
	Before      []Binding `json:"before"`
	After       []Binding `json:"after"`
}
type ViewClaim struct {
	WorkspaceID string `json:"workspace_id"`
	Token       string `json:"token,omitempty"`
}
type Request struct {
	Hyperlinks  bool       `json:"hyperlinks,omitempty"`
	StyledCells bool       `json:"styled_cells,omitempty"`
	ScreenRuns  bool       `json:"screen_runs,omitempty"`
	WideScreen  bool       `json:"wide_screen,omitempty"`
	InitialSize *Size      `json:"initial_size,omitempty"`
	View        string     `json:"view,omitempty"`
	Binding     int64      `json:"binding,omitempty"`
	Placement   *Placement `json:"placement,omitempty"`
	Claim       *ViewClaim `json:"claim,omitempty"`
	Version     int        `json:"version"`
	Namespace   string     `json:"namespace"`
	Op          string     `json:"op"`
	Epoch       string     `json:"epoch,omitempty"`
	Launch      *Launch    `json:"launch,omitempty"`
	Target      *Target    `json:"target,omitempty"`
	Force       bool       `json:"force,omitempty"`
	Row         int        `json:"row,omitempty"`
	Rows        int        `json:"rows,omitempty"`
	ReadOnly    bool       `json:"read_only,omitempty"`
	Input       *Input     `json:"input,omitempty"`
	Resize      *Resize    `json:"resize,omitempty"`
}

func (r Request) streamColumnLimit() int {
	if r.WideScreen {
		return MaxColumns
	}
	return legacyMaxColumns
}

// Size is an optional, capability-negotiated initial writer geometry.
type Size struct {
	Columns int `json:"columns"`
	Rows    int `json:"rows"`
}

type Input struct {
	Focus  *bool               `json:"focus,omitempty"`
	Lease  string              `json:"lease"`
	Number uint64              `json:"number"`
	Key    *uv.Key             `json:"key,omitempty"`
	Text   string              `json:"text,omitempty"`
	Paste  bool                `json:"paste,omitempty"`
	Wheel  *uv.MouseWheelEvent `json:"wheel,omitempty"`
}
type Resize struct {
	Lease   string `json:"lease"`
	Number  uint64 `json:"number"`
	Columns int    `json:"columns"`
	Rows    int    `json:"rows"`
}
type Attached struct {
	Directory string `json:"directory,omitempty"` // Launch directory for relative file links on negotiated writers.
	Geometry  uint64 `json:"geometry,omitempty"`
	Binding   int64  `json:"binding,omitempty"`
	Info      Info   `json:"info"`
	Lease     string `json:"lease,omitempty"`
	ReadOnly  bool   `json:"read_only"`
}
type Ack struct {
	Number   uint64         `json:"number"`
	Geometry uint64         `json:"geometry"`
	Error    *command.Error `json:"error,omitempty"`
}

type Response struct {
	Capacity    *Capacity      `json:"capacity,omitempty"`
	Metrics     *Metrics       `json:"metrics,omitempty"`
	History     *History       `json:"history,omitempty"`
	Diagnostics *Diagnostics   `json:"diagnostics,omitempty"`
	Active      []Info         `json:"active,omitempty"`
	Writers     []string       `json:"writers,omitempty"`
	Bindings    []Binding      `json:"bindings,omitempty"`
	View        *ViewClaim     `json:"view,omitempty"`
	Event       string         `json:"event,omitempty"`
	Attached    *Attached      `json:"attached,omitempty"`
	Ack         *Ack           `json:"ack,omitempty"`
	Status      *Status        `json:"status,omitempty"`
	Info        *Info          `json:"info,omitempty"`
	Screen      *Screen        `json:"screen,omitempty"`
	Error       *command.Error `json:"error,omitempty"`
}

func failure(code, message string) error { return &command.Error{Code: code, Message: message} }
func identifier(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_.:-", r)) {
			return false
		}
	}
	return true
}
func sizeOK(w, h int) bool { return w >= 2 && w <= MaxColumns && h >= 2 && h <= MaxRows }
func token() string        { var b [16]byte; _, _ = rand.Read(b[:]); return hex.EncodeToString(b[:]) }
