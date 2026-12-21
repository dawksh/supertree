package terminal

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/x/vt"
)

// Exercise real emulator cells and negotiated chunks separately from socket I/O.
func BenchmarkScreenRender(b *testing.B) {
	for _, kind := range []string{"sparse", "dense", "colored", "palette"} {
		p := &process{vt: vt.NewEmulator(200, 50)}
		defer p.vt.Close()
		text := strings.Repeat("ab", 5000)
		switch kind {
		case "sparse":
			text = "shell prompt"
		case "colored":
			text = "\x1b[38;2;255;0;0;48;2;0;0;255m" + text
		case "palette":
			text = "\x1b[31;44m" + text
		}
		if _, err := p.vt.Write([]byte(text)); err != nil {
			b.Fatal(err)
		}
		capture := func(b *testing.B) Screen {
			frame, err := p.screenLocked(Info{}, 0, 50, 200, true)
			if err != nil {
				b.Fatal(err)
			}
			return frame
		}
		b.Run(kind+"/capture", func(b *testing.B) {
			for b.Loop() {
				capture(b)
			}
		})
		frame := capture(b)
		var wire bytes.Buffer
		encode := func(b *testing.B) {
			wire.Reset()
			err := sendSnapshotEncoded(func(r Response) error { return writeFrame(&wire, r) }, frame, Info{}, true)
			if err != nil {
				b.Fatal(err)
			}
		}
		b.Run(kind+"/encode", func(b *testing.B) {
			for b.Loop() {
				encode(b)
			}
		})
		encode(b)
		b.Run(kind+"/decode", func(b *testing.B) {
			var reader bytes.Reader
			for b.Loop() {
				reader.Reset(wire.Bytes())
				for reader.Len() > 0 {
					var r Response
					if err := readFrame(&reader, &r, MaxMessage); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
