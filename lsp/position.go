package lsp

import (
	"sort"
	"unicode/utf16"
	"unicode/utf8"
)

// lineIndex converts between byte offsets and LSP positions, which count
// UTF-16 code units within a line.
type lineIndex struct {
	src   string
	lines []int // byte offset of each line start
}

func newLineIndex(src string) *lineIndex {
	lines := []int{0}
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			lines = append(lines, i+1)
		}
	}
	return &lineIndex{src: src, lines: lines}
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
		// Invalid bytes decode as U+FFFD, one unit each.
		char += utf16.RuneLen(r)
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
	}
	// The line's length excludes its line ending.
	if end > i && x.src[end-1] == '\r' {
		end--
	}
	units := 0
	for i < end && units < p.Character {
		r, size := utf8.DecodeRuneInString(x.src[i:])
		units += utf16.RuneLen(r)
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
