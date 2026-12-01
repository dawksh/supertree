package muxui

import (
	"errors"
	"io"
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
}

func (r *pasteReader) Read(b []byte) (int, error) {
	const start = "\x1b[200~"
	const end = "\x1b[201~"
	for {
		n, err := r.r.Read(b)
		discardChunk := r.discard
		for _, c := range b[:n] {
			if !r.paste {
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
			return n, err
		}
		if !discardChunk {
			return n, nil
		}
	}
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
