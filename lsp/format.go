package lsp

import (
	"strings"

	"github.com/dokku/go-netrc/ast"
)

// Format returns the formatted source, or false when it has syntax errors.
func Format(text string) (string, bool) {
	return formatIndent(text, ast.FormatIndent)
}

func formatIndent(text, indent string) (string, bool) {
	f, err := ast.Parse(text)
	if err != nil {
		return "", false
	}
	ast.FormatWith(f, indent)
	return f.String(), true
}

// indentFor returns the property indentation the editor's options ask for.
func indentFor(opts *formattingOptions) string {
	// Both fields are required, so a missing tab size means the client sent
	// no real options.
	if opts == nil || opts.TabSize <= 0 {
		return ast.FormatIndent
	}
	if !opts.InsertSpaces {
		return "\t"
	}
	return strings.Repeat(" ", opts.TabSize)
}

// formatting returns the edits that format the document, touching only the
// lines that change.
func (d *document) formatting(opts *formattingOptions) []TextEdit {
	formatted, ok := formatIndent(d.text, indentFor(opts))
	if !ok || formatted == d.text {
		return []TextEdit{}
	}
	return d.diffEdits(formatted, nil)
}

// rangeFormatting returns the formatting edits that touch the given ranges.
func (d *document) rangeFormatting(opts *formattingOptions, ranges []Range) []TextEdit {
	formatted, ok := formatIndent(d.text, indentFor(opts))
	if !ok || formatted == d.text {
		return []TextEdit{}
	}
	spans := make([][2]int, 0, len(ranges))
	for _, r := range ranges {
		spans = append(spans, [2]int{d.index.offset(r.Start), d.index.offset(r.End)})
	}
	return d.diffEdits(formatted, spans)
}

// maxDiffCells bounds the line diff's table; past it, the changed region is
// replaced as one edit.
const maxDiffCells = 4_000_000

// diffEdits returns line-based edits that turn the document into text. With
// spans, only edits that touch one of them are kept.
func (d *document) diffEdits(text string, spans [][2]int) []TextEdit {
	a, b := splitKeepEnds(d.text), splitKeepEnds(text)
	offsets := make([]int, len(a)+1)
	for i, l := range a {
		offsets[i+1] = offsets[i] + len(l)
	}

	type hunk struct {
		start, end int // old line range
		text       strings.Builder
	}
	var hunks []*hunk
	var cur *hunk
	flush := func() {
		if cur != nil {
			hunks = append(hunks, cur)
			cur = nil
		}
	}
	open := func(i int) *hunk {
		if cur == nil {
			cur = &hunk{start: i, end: i}
		}
		return cur
	}

	p := 0
	for p < len(a) && p < len(b) && a[p] == b[p] {
		p++
	}
	s := 0
	for s < len(a)-p && s < len(b)-p && a[len(a)-1-s] == b[len(b)-1-s] {
		s++
	}
	a2, b2 := a[p:len(a)-s], b[p:len(b)-s]
	n, m := len(a2), len(b2)
	if n*m > maxDiffCells {
		h := open(p)
		h.end = p + n
		for _, l := range b2 {
			h.text.WriteString(l)
		}
		flush()
	} else {
		// lcs[i*(m+1)+j] is the longest common subsequence of a2[i:], b2[j:].
		lcs := make([]int32, (n+1)*(m+1))
		for i := n - 1; i >= 0; i-- {
			for j := m - 1; j >= 0; j-- {
				if a2[i] == b2[j] {
					lcs[i*(m+1)+j] = lcs[(i+1)*(m+1)+j+1] + 1
				} else {
					lcs[i*(m+1)+j] = max(lcs[(i+1)*(m+1)+j], lcs[i*(m+1)+j+1])
				}
			}
		}
		i, j := 0, 0
		for i < n || j < m {
			switch {
			case i < n && j < m && a2[i] == b2[j]:
				flush()
				i++
				j++
			case j < m && (i == n || lcs[i*(m+1)+j+1] >= lcs[(i+1)*(m+1)+j]):
				open(p + i).text.WriteString(b2[j])
				j++
			default:
				h := open(p + i)
				h.end = p + i + 1
				i++
			}
		}
		flush()
	}

	edits := []TextEdit{}
	for _, h := range hunks {
		start, end := offsets[h.start], offsets[h.end]
		if spans != nil {
			touches := false
			for _, sp := range spans {
				if start <= sp[1] && end >= sp[0] {
					touches = true
					break
				}
			}
			if !touches {
				continue
			}
		}
		edits = append(edits, d.replace(start, end, h.text.String()))
	}
	return edits
}

// splitKeepEnds splits text into lines that keep their line endings.
func splitKeepEnds(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// onTypeFormatting indents a new line inside a machine entry to match its
// properties. A line after an empty line starts a new block, so it is not
// indented.
func (d *document) onTypeFormatting(offset int, ch string, opts *formattingOptions) []TextEdit {
	if ch != "\n" {
		return []TextEdit{}
	}
	ls := strings.LastIndexByte(d.text[:offset], '\n') + 1
	if strings.TrimLeft(d.text[ls:offset], " \t") != "" {
		return []TextEdit{}
	}
	c := ast.CursorAt(d.text, ls)
	if c.Context != ast.KeywordContext || !c.InMachine {
		return []TextEdit{}
	}
	var entry *ast.Machine
	for _, m := range d.file.Machines() {
		if m.Pos() < ls {
			entry = m
		}
	}
	if entry == nil {
		return []TextEdit{}
	}

	indent := ""
	prev := ""
	if ls > 0 {
		pls := strings.LastIndexByte(d.text[:ls-1], '\n') + 1
		prev = strings.TrimRight(d.text[pls:ls-1], "\r")
	}
	if strings.TrimSpace(prev) != "" {
		indent = indentFor(opts)
		if hasLineStartProperty(d.text, entry) {
			// Follow the entry's own style, even when it is no indent.
			indent = lineStartIndent(d.text, entry)
		}
	}

	we := ls
	for we < len(d.text) && isHSpace(d.text[we]) {
		we++
	}
	if d.text[ls:we] == indent {
		return []TextEdit{}
	}
	return []TextEdit{d.replace(ls, we, indent)}
}

// hasLineStartProperty reports whether a property of m starts a line.
func hasLineStartProperty(text string, m *ast.Machine) bool {
	for _, p := range m.Properties() {
		ls := p.Pos()
		for ls > 0 && isHSpace(text[ls-1]) {
			ls--
		}
		if ls == 0 || text[ls-1] == '\n' {
			return true
		}
	}
	return false
}

// lineStartIndent returns the indentation of the first property of m that
// starts a line, or "".
func lineStartIndent(text string, m *ast.Machine) string {
	for _, p := range m.Properties() {
		ls := p.Pos()
		for ls > 0 && isHSpace(text[ls-1]) {
			ls--
		}
		if ls == 0 || text[ls-1] == '\n' {
			return text[ls:p.Pos()]
		}
	}
	return ""
}
