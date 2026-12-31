package lsp

import (
	"sort"
	"unicode/utf16"
	"unicode/utf8"
)

// Position encodings a client can negotiate.
const (
	encodingUTF8  = "utf-8"
	encodingUTF16 = "utf-16"
	encodingUTF32 = "utf-32"
)

// lineIndex converts between byte offsets and LSP positions, which count
// code units of the negotiated encoding (UTF-16 by default) within a line.
type lineIndex struct {
	src   string
	enc   string
	lines []int // byte offset of each line start
}

func newLineIndex(src string) *lineIndex {
	return newLineIndexEnc(src, encodingUTF16)
}

func newLineIndexEnc(src, enc string) *lineIndex {
	lines := []int{0}
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			lines = append(lines, i+1)
		}
	}
	return &lineIndex{src: src, enc: enc, lines: lines}
}

// position returns the LSP position of a byte offset.
func (x *lineIndex) position(offset int) Position {
	offset = max(0, min(offset, len(x.src)))
	line := sort.Search(len(x.lines), func(i int) bool { return x.lines[i] > offset }) - 1
	char := 0
	for i := x.lines[line]; i < offset; {
		r, size := utf8.DecodeRuneInString(x.src[i:])
		if i+size > offset {
			break
		}
		char += x.units(r, size)
		i += size
	}
	return Position{Line: line, Character: char}
}

// offset returns the byte offset of an LSP position, clamped to the line.
func (x *lineIndex) offset(p Position) int {
	if p.Line < 0 {
		return 0
	}
	if p.Line >= len(x.lines) {
		return len(x.src)
	}
	i := x.lines[p.Line]
	end := len(x.src)
	if p.Line+1 < len(x.lines) {
		end = x.lines[p.Line+1] - 1
		// The line's length excludes its line ending, \n or \r\n.
		if end > i && x.src[end-1] == '\r' {
			end--
		}
	}
	units := 0
	for i < end && units < p.Character {
		r, size := utf8.DecodeRuneInString(x.src[i:])
		units += x.units(r, size)
		i += size
	}
	return i
}

func (x *lineIndex) rangeOf(start, end int) Range {
	return Range{Start: x.position(start), End: x.position(end)}
}

// end returns the position just past the document.
func (x *lineIndex) end() Position {
	return x.position(len(x.src))
}

// units returns how many code units a rune of size bytes takes. Invalid
// bytes decode as U+FFFD with size 1 and count as one unit.
func (x *lineIndex) units(r rune, size int) int {
	switch x.enc {
	case encodingUTF8:
		return size
	case encodingUTF32:
		return 1
	}
	if size == 1 {
		return 1
	}
	return utf16.RuneLen(r)
}
