package terminal

import (
	"context"
	"io"
	"net"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
)

type Snapshot struct {
	Screen    Screen
	Info      Info
	Directory string
}

// Attachment has one reader, one serialized mutation stream, and one latest
// complete screen. Close releases its writer lease, never the PTY/program.
type Attachment struct {
	received, coalesced    atomic.Uint64
	Attached               Attached
	focusEvents            bool
	wheelEvents            bool
	screenRuns             bool
	hyperlinks             bool
	columnLimit            int
	conn                   net.Conn
	namespace, epoch       string
	ctx                    context.Context
	cancel                 context.CancelFunc
	writeMu, callMu, errMu sync.Mutex
	next                   uint64
	err                    error
	frames                 chan Snapshot
	acks                   chan Ack
	done, heartbeatDone    chan struct{}
}

func DialAttachment(ctx context.Context, dir string, target Target, readOnly bool) (*Attachment, error) {
	return DialManagedAttachment(ctx, dir, target, readOnly, "", 0)
}

func DialManagedAttachment(ctx context.Context, dir string, target Target, readOnly bool, view string, binding int64) (*Attachment, error) {
	return dialManagedAttachment(ctx, dir, target, readOnly, view, binding, nil, nil)
}

// DialManagedAttachmentSized negotiates the first writer snapshot's geometry.
// Older hosts leave Attached.Geometry zero; callers can use Resize afterward.
func DialManagedAttachmentSized(ctx context.Context, dir string, target Target, readOnly bool, view string, binding int64, columns, rows int) (*Attachment, error) {
	if readOnly || !sizeOK(columns, rows) {
		return nil, failure("invalid_arguments", "initial geometry requires a writer and supported terminal dimensions")
	}
	return dialManagedAttachment(ctx, dir, target, readOnly, view, binding, &Size{Columns: columns, Rows: rows}, nil)
}

// DialManagedAttachmentKnown uses metadata already observed by the native UI.
// Hosts lacking stream-hello-v1 retain the original negotiation path.
func DialManagedAttachmentKnown(ctx context.Context, dir string, target Target, view string, binding int64, size Size, host Status) (*Attachment, error) {
	if !sizeOK(size.Columns, size.Rows) {
		return nil, failure("invalid_arguments", "initial geometry requires supported terminal dimensions")
	}
	return dialManagedAttachment(ctx, dir, target, false, view, binding, &size, &host)
}

func dialManagedAttachment(ctx context.Context, dir string, target Target, readOnly bool, view string, binding int64, size *Size, known *Status) (*Attachment, error) {
	conn, status, direct, err := dialStreamHost(ctx, dir, known)
	if err != nil {
		return nil, err
	}
	stopDial := context.AfterFunc(ctx, func() { conn.Close() })
	defer stopDial()
	ok := false
	defer func() {
		if !ok {
			conn.Close()
		}
	}()
	capabilities := []string{"screen-stream-v1"}
	if !readOnly {
		capabilities = append(capabilities, "single-writer-input-v1")
	}
	if view != "" || binding != 0 {
		capabilities = append(capabilities, "native-placement-v1", "native-view-v1")
	}
	if err = RequireCapabilities(*status, capabilities...); err != nil {
		return nil, err
	}
	request := Request{Version: ProtocolVersion, Namespace: status.Namespace, Epoch: status.Epoch, Op: "attach", Target: &target, ReadOnly: readOnly, View: view, Binding: binding}
	request.StyledCells = RequireCapabilities(*status, styledCellsCapability) == nil
	request.ScreenRuns = RequireCapabilities(*status, "screen-runs-v1") == nil
	request.Hyperlinks = RequireCapabilities(*status, hyperlinkCapability) == nil
	columns := status.ScreenColumnLimit()
	request.WideScreen = columns == MaxColumns
	if size != nil && RequireCapabilities(*status, "attach-size-v1") == nil {
		request.InitialSize = &Size{Columns: min(size.Columns, columns), Rows: size.Rows}
	}
	if err = writeFrame(conn, request); err != nil {
		return nil, err
	}
	var welcome Response
	if err = readFrame(conn, &welcome, MaxMessage); err != nil {
		return nil, err
	}
	if welcome.Error != nil {
		if direct && welcome.Error.Code == "protocol_mismatch" {
			conn.Close()
			return dialManagedAttachment(ctx, dir, target, readOnly, view, binding, size, nil)
		}
		return nil, welcome.Error
	}
	if welcome.Event != "attached" || welcome.Attached == nil || welcome.Attached.Info.TerminalID != target.TerminalID || welcome.Attached.Info.Generation != target.Generation || welcome.Attached.Info.HostEpoch != status.Epoch || welcome.Attached.ReadOnly != readOnly || (!readOnly && welcome.Attached.Lease == "") {
		return nil, failure("protocol_mismatch", "invalid attachment identity/lease")
	}
	if welcome.Attached.Geometry != 0 && request.InitialSize == nil {
		return nil, failure("protocol_mismatch", "unsolicited attachment geometry")
	}
	if dir := welcome.Attached.Directory; dir != "" && (!request.Hyperlinks || readOnly || !filepath.IsAbs(dir)) {
		return nil, failure("protocol_mismatch", "invalid or unnegotiated attachment directory")
	}
	lifetime, cancel := context.WithCancel(ctx)
	s := &Attachment{Attached: *welcome.Attached, conn: conn, namespace: status.Namespace, epoch: status.Epoch, ctx: lifetime, cancel: cancel, frames: make(chan Snapshot, 1), acks: make(chan Ack, 1), done: make(chan struct{}), heartbeatDone: make(chan struct{})}
	s.focusEvents = RequireCapabilities(*status, "focus-events-v1") == nil
	s.wheelEvents = RequireCapabilities(*status, "wheel-events-v1") == nil
	s.screenRuns = request.ScreenRuns
	s.hyperlinks = request.Hyperlinks
	s.columnLimit = columns
	_ = conn.SetDeadline(time.Time{})
	go s.read()
	go s.heartbeat()
	ok = true
	return s, nil
}
func (a *Attachment) Snapshots() <-chan Snapshot { return a.frames }

// SnapshotCounts reports complete received snapshots and superseded queued
// snapshots. Neither counter represents discarded emulator input/output bytes.
func (a *Attachment) SnapshotCounts() (uint64, uint64) { return a.received.Load(), a.coalesced.Load() }
func (a *Attachment) Done() <-chan struct{}            { return a.done }
func (a *Attachment) Err() error {
	a.errMu.Lock()
	defer a.errMu.Unlock()
	if a.err == nil {
		return io.EOF
	}
	return a.err
}
func (a *Attachment) fail(err error) {
	a.errMu.Lock()
	if a.err == nil {
		a.err = err
	}
	a.errMu.Unlock()
	a.cancel()
	a.conn.Close()
}
func (a *Attachment) Close() error {
	a.cancel()
	a.conn.Close()
	<-a.done
	<-a.heartbeatDone
	return nil
}

func (a *Attachment) write(req Request) error {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	if err := a.ctx.Err(); err != nil {
		return err
	}
	req.Version, req.Namespace, req.Epoch = ProtocolVersion, a.namespace, a.epoch
	_ = a.conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
	return writeFrame(a.conn, req)
}
func (a *Attachment) heartbeat() {
	defer close(a.heartbeatDone)
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-ticker.C:
			if err := a.write(Request{Op: "ping"}); err != nil {
				a.fail(failure("connection_lost", "attachment connection failed; unacknowledged input must not be replayed"))
				return
			}
		}
	}
}

func (a *Attachment) SendInput(ctx context.Context, key *uv.Key, text string, paste bool) error {
	if a.Attached.ReadOnly {
		return failure("read_only", "attachment does not own terminal input")
	}
	input := &Input{Lease: a.Attached.Lease, Number: 1, Key: key, Text: text, Paste: paste}
	if err := validateInput(input); err != nil {
		return err
	}
	_, err := a.mutate(ctx, Request{Op: "input", Input: input})
	return err
}

// Older loaded hosts keep working without focus reports. Never send a new
// optional input field to their strict decoder or restart them to obtain it.
func (a *Attachment) SendFocus(ctx context.Context, focused bool) error {
	if !a.focusEvents || a.Attached.ReadOnly {
		return nil
	}
	_, err := a.mutate(ctx, Request{Op: "input", Input: &Input{Lease: a.Attached.Lease, Focus: &focused}})
	return err
}

// SendWheel uses the existing writer lease and skips hosts that predate wheel input.
func (a *Attachment) SendWheel(ctx context.Context, wheel uv.MouseWheelEvent) error {
	if !a.wheelEvents || a.Attached.ReadOnly {
		return nil
	}
	input := &Input{Lease: a.Attached.Lease, Number: 1, Wheel: &wheel}
	if err := validateInput(input); err != nil {
		return err
	}
	_, err := a.mutate(ctx, Request{Op: "input", Input: input})
	return err
}
func (a *Attachment) Resize(ctx context.Context, columns, rows int) (uint64, error) {
	if a.Attached.ReadOnly {
		return 0, failure("read_only", "attachment does not own terminal geometry")
	}
	if !sizeOK(columns, rows) {
		return 0, failure("invalid_arguments", "terminal dimensions are out of bounds")
	}
	ack, err := a.mutate(ctx, Request{Op: "resize", Resize: &Resize{Lease: a.Attached.Lease, Columns: min(columns, a.columnLimit), Rows: rows}})
	return ack.Geometry, err
}
func (a *Attachment) Resnapshot() error { return a.write(Request{Op: "resnapshot"}) }
func (a *Attachment) mutate(ctx context.Context, req Request) (Ack, error) {
	a.callMu.Lock()
	defer a.callMu.Unlock()
	if err := ctx.Err(); err != nil {
		return Ack{}, err
	}
	if a.next == ^uint64(0) {
		return Ack{}, failure("resource_limit", "attachment input counter exhausted")
	}
	a.next++
	number := a.next
	if req.Input != nil {
		req.Input.Number = number
	} else {
		req.Resize.Number = number
	}
	operation, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	stop := context.AfterFunc(operation, func() {
		a.fail(failure("delivery_uncertain", "input acknowledgement was lost; inspect without replaying input"))
	})
	defer stop()
	if err := a.write(req); err != nil {
		a.fail(failure("delivery_uncertain", "terminal input delivery is uncertain; do not replay it"))
		return Ack{}, a.Err()
	}
	select {
	case ack := <-a.acks:
		if ack.Number != number {
			a.fail(failure("protocol_mismatch", "input acknowledgement number differs"))
			return Ack{}, a.Err()
		}
		if ack.Error != nil {
			return ack, ack.Error
		}
		return ack, nil
	case <-a.done:
		return Ack{}, failure("delivery_uncertain", "attachment closed before input acknowledgement; do not replay it")
	case <-operation.Done():
		return Ack{}, failure("delivery_uncertain", "input acknowledgement was lost; inspect without replaying input")
	}
}

func (a *Attachment) read() {
	defer close(a.done)
	defer close(a.frames)
	stop := context.AfterFunc(a.ctx, func() { a.conn.Close() })
	defer stop()
	var pending *Snapshot
	row := 0
	var last uint64
	recoveries := 0
	identity := func(f *Screen) bool {
		return f != nil && f.Binding == a.Attached.Binding && f.HostEpoch == a.epoch && f.TerminalID == a.Attached.Info.TerminalID && f.Generation == a.Attached.Info.Generation && sizeOK(f.Columns, f.Height) && f.Columns <= a.columnLimit && f.Sequence > 0 && f.Geometry > 0
	}
	resnapshot := func() bool {
		pending = nil
		row = 0
		recoveries++
		if recoveries > 3 {
			a.fail(failure("protocol_mismatch", "screen snapshots repeatedly arrived incomplete"))
			return false
		}
		if err := a.Resnapshot(); err != nil {
			a.fail(err)
			return false
		}
		return true
	}
	for {
		_ = a.conn.SetReadDeadline(time.Now().Add(35 * time.Second))
		var packet Response
		if err := readFrame(a.conn, &packet, MaxMessage); err != nil {
			if a.ctx.Err() != nil {
				a.fail(a.ctx.Err())
			} else {
				a.fail(failure("connection_lost", "attachment disconnected; inspect the same terminal without replaying input"))
			}
			return
		}
		if packet.Error != nil {
			a.fail(packet.Error)
			return
		}
		if f := packet.Screen; f != nil && len(f.Links) > 0 && (packet.Event != "snapshot_begin" || !a.hyperlinks || !validLinks(f.Links, f.Columns, f.Height)) {
			a.fail(failure("protocol_mismatch", "invalid or unnegotiated screen links"))
			return
		}
		switch packet.Event {
		case "pong":
		case "ack":
			if packet.Ack == nil || packet.Ack.Number == 0 {
				a.fail(failure("protocol_mismatch", "invalid input acknowledgement"))
				return
			}
			select {
			case a.acks <- *packet.Ack:
			default:
				a.fail(failure("protocol_mismatch", "unexpected extra input acknowledgement"))
				return
			}
		case "snapshot_begin":
			f := packet.Screen
			if !identity(f) || packet.Info == nil || packet.Info.TerminalID != f.TerminalID || packet.Info.Generation != f.Generation || packet.Info.HostEpoch != f.HostEpoch || f.Row != 0 || f.Rows != f.Height || len(f.Cells) != 0 || f.Runs != nil {
				a.fail(failure("protocol_mismatch", "snapshot identity or dimensions differ"))
				return
			}
			copy := *f
			copy.Cells = make([]Cell, f.Columns*f.Height)
			pending = &Snapshot{Screen: copy, Info: *packet.Info, Directory: a.Attached.Directory}
			row = 0
		case "snapshot_chunk":
			f := packet.Screen
			if !identity(f) {
				a.fail(failure("protocol_mismatch", "screen chunk identity differs"))
				return
			}
			if f.Runs != nil && !a.screenRuns {
				a.fail(failure("protocol_mismatch", "unnegotiated screen encoding"))
				return
			}
			if pending == nil {
				continue
			}
			base := pending.Screen
			if f.Sequence != base.Sequence || f.Geometry != base.Geometry || f.Columns != base.Columns || f.Height != base.Height || f.Row != row || f.Rows < 1 || f.Rows > 16 || row+f.Rows > f.Height || (f.Runs == nil && len(f.Cells) != f.Columns*f.Rows) {
				if !resnapshot() {
					return
				}
				continue
			}
			if err := copyScreenChunk(pending.Screen.Cells[row*f.Columns:(row+f.Rows)*f.Columns], f, a.screenRuns); err != nil {
				a.fail(err)
				return
			}
			row += f.Rows
		case "snapshot_end":
			f := packet.Screen
			if !identity(f) || len(f.Cells) != 0 || f.Runs != nil {
				a.fail(failure("protocol_mismatch", "screen end identity differs"))
				return
			}
			if pending == nil {
				continue
			}
			base := pending.Screen
			if row != base.Height || f.Sequence != base.Sequence || f.Geometry != base.Geometry || f.Columns != base.Columns || f.Height != base.Height {
				if !resnapshot() {
					return
				}
				continue
			}
			if base.Sequence >= last {
				a.received.Add(1)
				select {
				case a.frames <- *pending:
				default:
					select {
					case <-a.frames:
						a.coalesced.Add(1)
					default:
					}
					select {
					case a.frames <- *pending:
					default:
					}
				}
				last = base.Sequence
			}
			pending = nil
			row = 0
			recoveries = 0
		default:
			a.fail(failure("protocol_mismatch", "unknown attachment stream event"))
			return
		}
	}
}
