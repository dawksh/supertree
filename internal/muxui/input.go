package muxui

import (
	"errors"
	"io"
	"strconv"
)

var errPasteLimit = errors.New("paste exceeds 64 KiB; it was discarded before terminal input")
var errEscapeLimit = errors.New("terminal input control exceeds 4 KiB; it was discarded")

// Ultraviolet assembles a paste before emitting its event. Bound that assembly
// before its decoder, including delimiters split across reads. Oversized pastes
// drain through their end marker so their tail cannot become shell commands
// when the client restores the outer terminal.
type pasteReader struct {
	r                 io.Reader
	start, end, count int
	paste, discard    bool
	control           byte // 1: ESC, 2: CSI, 3: string, 4: string ESC.
	controlCount      int
	controlDiscard    bool
	fastMeta          bool
	pending           []byte
	pendingErr        error
}

func (r *pasteReader) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	if len(r.pending) > 0 {
		n := copy(b, r.pending)
		r.pending = r.pending[n:]
		return n, nil
	}
	if r.pendingErr != nil {
		err := r.pendingErr
		r.pendingErr = nil
		return 0, err
	}
	if r.fastMeta {
		b = b[:min(len(b), 4096)] // bounds normalization and pending storage.
	}
	const start = "\x1b[200~"
	const end = "\x1b[201~"
	for {
		n, err := r.r.Read(b)
		discardChunk := r.discard
		var meta []int
		for i, c := range b[:n] {
			if !r.paste {
				if r.fastMeta && r.control == 0 && c == 0x1b && i+1 < n && completeMetaFinal(b[i+1]) {
					meta = append(meta, i)
				}
				if r.controlByte(c) {
					return 0, errEscapeLimit
				}
				discardChunk = discardChunk || r.controlDiscard
				if c == start[r.start] {
					r.start++
				} else if c == start[0] {
					r.start = 1
				} else {
					r.start = 0
				}
				if r.start == len(start) {
					r.start = 0
					r.paste = true
					r.count = 0
					r.end = 0
				}
				continue
			}
			r.count++
			if c == end[r.end] {
				r.end++
			} else if c == end[0] {
				r.end = 1
			} else {
				r.end = 0
			}
			if r.end == len(end) {
				oversized := r.count-len(end) > 64<<10
				r.paste = false
				r.end = 0
				if r.discard || oversized {
					return 0, errPasteLimit
				}
			} else if r.count > (64<<10)+len(end) {
				r.discard = true
				discardChunk = true
			}
		}
		if err != nil {
			if r.controlDiscard {
				return 0, errEscapeLimit
			}
			if r.discard {
				return 0, errPasteLimit
			}
			if !discardChunk {
				return r.deliver(b, n, err, meta)
			}
			return 0, err
		}
		if !discardChunk {
			return r.deliver(b, n, nil, meta)
		}
	}
}

// Normalize only complete, unambiguous two-byte Meta keys within one read.
// UV otherwise waits its escape timeout even for ESC+letter/digit. Feeding its
// equivalent CSI-u encoding preserves the decoded key without changing the
// timeout for standalone ESC, fragmented SSH input, SS3/CSI/string controls,
// escape intermediates, Unicode, or literal bracketed paste contents.
func completeMetaFinal(c byte) bool {
	return c >= '0' && c <= '~' && c != 'O' && c != 'P' && c != 'X' && c != '[' && c != '\\' && c != ']' && c != '^' && c != '_'
}

func (r *pasteReader) deliver(b []byte, n int, err error, meta []int) (int, error) {
	if len(meta) > 0 {
		out := make([]byte, 0, n+len(meta)*8)
		previous := 0
		for _, i := range meta {
			out = append(out, b[previous:i]...)
			out = append(out, '\x1b', '[')
			code := b[i+1]
			if code >= 'A' && code <= 'Z' {
				// Legacy decoding reports uppercase as Shift+lowercase with a
				// shifted code. Preserve that shape for bindings and child input.
				out = strconv.AppendInt(out, int64(code+'a'-'A'), 10)
				out = append(out, ':')
				out = strconv.AppendInt(out, int64(code), 10)
				out = append(out, ';', '4', 'u')
			} else {
				out = strconv.AppendInt(out, int64(code), 10)
				out = append(out, ';', '3', 'u')
			}
			previous = i + 2
		}
		out = append(out, b[previous:n]...)
		n = copy(b, out)
		r.pending = out[n:]
	}
	if n > 0 && err != nil {
		// Some readers return a final packet with EOF. UV checks errors first,
		// so deliver its bytes before reporting the deferred read error.
		r.pendingErr = err
		err = nil
	}
	return n, err
}

// Bound the outer decoder's incomplete control buffer as well as its paste
// assembly. Drain an oversized string/CSI to its terminator before restoring
// the terminal, so its tail cannot become ordinary child/shell input.
func (r *pasteReader) controlByte(c byte) bool {
	if r.control == 0 {
		if c == 0x1b {
			r.control, r.controlCount = 1, 1
		}
		return false
	}
	r.controlCount++
	if r.controlCount > 4096 {
		r.controlDiscard = true
	}
	ended := c == 0x18 || c == 0x1a // CAN/SUB
	switch r.control {
	case 1:
		switch c {
		case '[':
			r.control = 2
		case ']', 'P', '_', '^', 'X':
			r.control = 3
		default:
			ended = true
		}
	case 2:
		ended = ended || c >= 0x40 && c <= 0x7e
		if c == 0x1b {
			r.control = 1
		}
	case 3:
		ended = ended || c == 7
		if c == 0x1b {
			r.control = 4
		}
	case 4:
		ended = ended || c == '\\' || c == 7
		if c != 0x1b {
			r.control = 3
		}
	}
	if ended {
		r.control = 0
		return r.controlDiscard
	}
	return false
}
