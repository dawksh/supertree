package terminal

import "image/color"

func sameColor(a, b *color.RGBA) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func sameCell(a, b Cell) bool {
	return a.Text == b.Text && a.Width == b.Width && a.Attrs == b.Attrs && a.Underline == b.Underline &&
		a.FGIndex == b.FGIndex && a.BGIndex == b.BGIndex && a.UnderlineIndex == b.UnderlineIndex &&
		sameColor(a.FG, b.FG) && sameColor(a.BG, b.BG) && sameColor(a.UnderlineColor, b.UnderlineColor)
}

// Dense grids keep the original representation. Sparse grids typically collapse
// a row of default or styled blanks into a single run without losing cell data.
func encodeCellRuns(cells []Cell) []CellRun {
	if len(cells) < 4 {
		return nil
	}
	// Count boundaries before allocating. A dense chunk reaches the cutoff
	// early and goes out as cells without building a discarded run array.
	count := 1
	for i := 1; i < len(cells); i++ {
		if !sameCell(cells[i-1], cells[i]) {
			count++
			if count >= len(cells)/2 {
				return nil
			}
		}
	}
	runs := make([]CellRun, 1, count)
	runs[0] = CellRun{Count: 1, Cell: cells[0]}
	if count == 1 {
		runs[0].Count = len(cells)
		return runs
	}
	for _, cell := range cells[1:] {
		if sameCell(runs[len(runs)-1].Cell, cell) {
			runs[len(runs)-1].Count++
		} else {
			runs = append(runs, CellRun{Count: 1, Cell: cell})
		}
	}
	return runs
}

func validScreenCell(c Cell) bool {
	return len(c.Text) <= 256 && c.Width >= 0 && c.Width <= 2 &&
		c.FGIndex <= lastBasicColor && c.BGIndex <= lastBasicColor && c.UnderlineIndex <= lastBasicColor
}

// The caller validates screen dimensions and row bounds first. Validate every
// count and cell before touching the destination; no wire count allocates memory.
func copyScreenChunk(destination []Cell, frame *Screen, runsAllowed bool) error {
	expected := len(destination)
	if expected < 1 || expected > MaxColumns*16 {
		return failure("protocol_mismatch", "screen chunk exceeds supported bounds")
	}
	if frame.Runs == nil {
		if len(frame.Cells) != expected {
			return failure("protocol_mismatch", "screen chunk cell count differs")
		}
		for _, cell := range frame.Cells {
			if !validScreenCell(cell) {
				return failure("protocol_mismatch", "screen cell exceeds supported bounds")
			}
		}
		copy(destination, frame.Cells)
		return nil
	}
	if !runsAllowed || len(frame.Cells) != 0 || len(frame.Runs) == 0 || len(frame.Runs) > expected {
		return failure("protocol_mismatch", "invalid screen run encoding")
	}
	total := 0
	for _, run := range frame.Runs {
		if run.Count <= 0 || run.Count > expected-total || !validScreenCell(run.Cell) {
			return failure("protocol_mismatch", "screen run exceeds supported bounds")
		}
		total += run.Count
	}
	if total != expected {
		return failure("protocol_mismatch", "screen run cell count differs")
	}
	offset := 0
	for _, run := range frame.Runs {
		for range run.Count {
			destination[offset] = run.Cell
			offset++
		}
	}
	return nil
}
