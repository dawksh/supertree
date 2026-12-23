package terminal

import (
	"context"
	"net"
	"time"
)

// echoAfter is local scheduling metadata. Only the response goes on the wire.
type streamReply struct {
	response  Response
	echoAfter uint64
}

// serveAttachment uses one frame writer and one request reader. No socket write
// holds the host/emulator locks; slow screens coalesce to a fresh full snapshot.
func (h *host) serveAttachment(parent context.Context, conn net.Conn, req Request) {
	h.mu.Lock()
	if h.stopping || req.Epoch != h.journal.Epoch {
		h.mu.Unlock()
		_ = writeFrame(conn, responseError(failure("stale_epoch", "host changed or is stopping")))
		return
	}
	r, p, err := h.target(req.Target)
	columns := req.streamColumnLimit()
	if err == nil && req.InitialSize != nil && (req.ReadOnly || !sizeOK(req.InitialSize.Columns, req.InitialSize.Rows) || req.InitialSize.Columns > columns) {
		err = failure("invalid_arguments", "initial geometry requires a writer and supported terminal dimensions")
	}
	if err == nil && p == nil {
		err = failure("terminal_lost", "this host cannot attach a historical/lost PTY")
	}
	lease := ""
	if err == nil && !req.ReadOnly {
		err = h.allowAttachment(req, r.Info.TerminalID)
	}
	if err == nil && !req.ReadOnly {
		if h.writers[r.Info.TerminalID] != "" {
			err = failure("writer_busy", "terminal has a writer; detach it before requesting another")
		} else {
			lease = token()
			h.writers[r.Info.TerminalID] = lease
		}
	}
	if err != nil {
		h.mu.Unlock()
		_ = writeFrame(conn, responseError(err))
		return
	}
	initial, info, notices, unsubscribe, err := p.subscribeSized(r.Info, req.InitialSize, columns, req.StyledCells)
	if err != nil {
		if lease != "" {
			delete(h.writers, r.Info.TerminalID)
			delete(h.writerHandles, r.Info.TerminalID)
		}
		h.mu.Unlock()
		_ = writeFrame(conn, responseError(err))
		return
	}
	var geometry uint64
	if req.InitialSize != nil && info.State != "exited" {
		geometry = initial.Geometry
	}
	readerDone := make(chan struct{})
	if lease != "" {
		h.writerHandles[r.Info.TerminalID] = &writerHandle{conn: conn, done: readerDone, view: req.View}
	}
	h.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	_ = conn.SetDeadline(time.Time{})
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	control := make(chan streamReply, 16)
	go h.readAttachment(ctx, conn, req, r.Info, p, lease, control, readerDone)
	defer func() {
		cancel()
		conn.Close()
		<-readerDone
		unsubscribe()
		h.releaseAttachment(r.Info.TerminalID, p, lease, conn)
	}()
	send := func(response Response) error {
		_ = conn.SetWriteDeadline(time.Now().Add(3 * time.Second))
		return writeFrame(conn, response)
	}
	attached := &Attached{Info: info, Lease: lease, ReadOnly: req.ReadOnly, Binding: req.Binding, Geometry: geometry}
	if req.Hyperlinks && !req.ReadOnly {
		attached.Directory = r.Launch.Definition.Directory
	}
	if send(Response{Event: "attached", Attached: attached}) != nil {
		return
	}
	if sendSnapshotEncoded(send, req.boundScreen(initial), info, req.ScreenRuns) != nil {
		return
	}
	p.snapshots.Add(1)
	lastPaint := time.Now()
	lastSequence, lastGeometry := initial.Sequence, initial.Geometry
	var echoAfter uint64
	var echoUntil time.Time
	sendCurrent := func(force bool) bool {
		frame, current, err := p.capture(r.Info, force, columns, req.StyledCells)
		if err != nil {
			_ = send(responseError(err))
			return false
		}
		if frame.Sequence != 0 && (force || frame.Sequence != lastSequence) {
			if err = sendSnapshotEncoded(send, req.boundScreen(frame), current, req.ScreenRuns); err != nil {
				return false
			}
			p.snapshots.Add(1)
			lastPaint = time.Now()
			if frame.Sequence > echoAfter {
				echoUntil = time.Time{}
			}
			lastSequence, lastGeometry = frame.Sequence, frame.Geometry
		}
		return true
	}
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	var paint <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case reply, ok := <-control:
			if !ok {
				return
			}
			message := reply.response
			if message.Event == "resnapshot" {
				if !sendCurrent(true) {
					return
				}
			} else {
				if send(message) != nil {
					return
				}
				// Bypass the throttle once for the first output after typing.
				// A notice may already be waiting when its input ack arrives.
				if reply.echoAfter != 0 && lastSequence <= reply.echoAfter {
					echoAfter, echoUntil = reply.echoAfter, time.Now().Add(50*time.Millisecond)
					if paint != nil {
						timer.Reset(0)
					}
				}
				if message.Ack != nil && message.Ack.Error == nil && message.Ack.Geometry > lastGeometry {
					// A resize invalidates the old grid. Deliver its current frame
					// after the acknowledgment rather than delaying first paint
					// behind output throttling for the obsolete geometry.
					if !sendCurrent(true) {
						return
					}
				}
			}
		case <-notices:
			// A paint timer never delays acknowledgements. Idle attachments have
			// no paint tick; notices only coalesce output that already occurred.
			if paint == nil {
				delay := max(0, time.Until(lastPaint.Add(time.Second/60)))
				if time.Now().Before(echoUntil) {
					delay = 0
				}
				timer.Reset(delay)
				paint = timer.C
			}
		case <-paint:
			paint = nil
			if !sendCurrent(false) {
				return
			}
		}
	}
}

func (h *host) releaseAttachment(id string, p *process, lease string, conn net.Conn) {
	h.mu.Lock()
	if lease != "" && h.writers[id] == lease {
		// Pin this process before releasing host authority. A replacement
		// writer's input must follow this blur, while unrelated terminals and
		// view claims can proceed during its PTY delivery barrier.
		p.mu.Lock()
		h.mu.Unlock()
		focused := false
		_ = p.inputLocked(&Input{Lease: lease, Number: 1, Focus: &focused})
		p.mu.Unlock()
		h.mu.Lock()
		if h.writers[id] == lease {
			delete(h.writers, id)
			delete(h.writerHandles, id)
		}
	}
	if w := h.writerHandles[id]; w != nil && w.conn == conn {
		delete(h.writerHandles, id)
	}
	h.mu.Unlock()
}

func sendSnapshot(send func(Response) error, frame Screen, info Info) error {
	return sendSnapshotEncoded(send, frame, info, false)
}

func sendSnapshotEncoded(send func(Response) error, frame Screen, info Info, runs bool) error {
	meta := frame
	meta.Cells = nil
	meta.Runs = nil
	meta.Row = 0
	meta.Rows = frame.Height
	if err := send(Response{Event: "snapshot_begin", Screen: &meta, Info: &info}); err != nil {
		return err
	}
	// Spans describe the complete grid and are sent once with snapshot_begin.
	frame.Links = nil
	for row := 0; row < frame.Height; row += 16 {
		chunk := frame
		chunk.Row = row
		chunk.Rows = min(16, frame.Height-row)
		chunk.Cells = frame.Cells[row*frame.Columns : (row+chunk.Rows)*frame.Columns]
		chunk.Runs = nil
		if runs {
			chunk.Runs = encodeCellRuns(chunk.Cells)
			if chunk.Runs != nil {
				chunk.Cells = nil
			}
		}
		if err := send(Response{Event: "snapshot_chunk", Screen: &chunk}); err != nil {
			return err
		}
	}
	end := meta
	end.Links = nil
	return send(Response{Event: "snapshot_end", Screen: &end})
}

func (h *host) checkWriter(info Info, p *process, lease string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stopping || h.journal.Epoch != info.HostEpoch {
		return failure("stale_epoch", "host is stopping or changed epoch")
	}
	if lease == "" || h.writers[info.TerminalID] != lease {
		return failure("stale_lease", "attachment does not own terminal input/geometry")
	}
	_, current, err := h.target(&Target{TerminalID: info.TerminalID, Generation: info.Generation})
	if err != nil {
		return err
	}
	if current != p {
		return failure("stale_generation", "terminal was replaced")
	}
	return nil
}

func (h *host) readAttachment(ctx context.Context, conn net.Conn, attached Request, info Info, p *process, lease string, control chan<- streamReply, done chan<- struct{}) {
	defer close(done)
	defer close(control)
	var last uint64
	columns := attached.streamColumnLimit()
	for {
		_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		var req Request
		if readFrame(conn, &req, MaxRequest) != nil {
			return
		}
		if ctx.Err() != nil {
			return
		}
		if req.Version != ProtocolVersion || req.Namespace != attached.Namespace || req.Epoch != info.HostEpoch || req.Launch != nil || req.Target != nil {
			return
		}
		var response Response
		var echoAfter uint64
		switch req.Op {
		case "ping":
			response.Event = "pong"
		case "resnapshot":
			response.Event = "resnapshot"
		case "input", "resize":
			ack := Ack{}
			var err error
			if req.Op == "input" {
				err = validateInput(req.Input)
				if req.Input != nil {
					ack.Number = req.Input.Number
					if req.Input.Lease != lease {
						err = failure("stale_lease", "input lease differs from this attachment")
					}
				}
				if req.Resize != nil {
					err = failure("invalid_arguments", "input and resize are separate operations")
				}
			} else {
				if req.Resize == nil || !sizeOK(req.Resize.Columns, req.Resize.Rows) || req.Resize.Columns > columns {
					err = failure("invalid_arguments", "invalid terminal resize")
				}
				if req.Resize != nil {
					ack.Number = req.Resize.Number
					if req.Resize.Lease != lease {
						err = failure("stale_lease", "resize lease differs from this attachment")
					}
				}
				if req.Input != nil {
					err = failure("invalid_arguments", "input and resize are separate operations")
				}
			}
			if err == nil {
				err = h.checkWriter(info, p, lease)
			}
			if err == nil && (ack.Number == 0 || last == ^uint64(0) || ack.Number != last+1) {
				err = failure("stale_input", "input numbers must increase exactly once within their lease")
			}
			if err == nil {
				last = ack.Number
				if req.Op == "input" {
					// Input was validated above. Pin its sequence until the PTY
					// write completes, before the output reader can advance it.
					p.mu.Lock()
					err = p.inputLocked(req.Input)
					if err == nil && req.Input.Focus == nil && req.Input.Wheel == nil && !req.Input.Paste {
						echoAfter = p.sequence
					}
					p.mu.Unlock()
				} else {
					ack.Geometry, err = p.resize(req.Resize.Columns, req.Resize.Rows)
				}
			}
			if err != nil {
				ack.Error = responseError(err).Error
			}
			response = Response{Event: "ack", Ack: &ack}
		default:
			return
		}
		select {
		case control <- streamReply{response: response, echoAfter: echoAfter}:
		case <-ctx.Done():
			return
		default:
			return
		}
	}
}
