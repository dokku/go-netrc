package ast

import "strings"

// FormatIndent is the indentation Format gives properties.
const FormatIndent = "  "

// Format rewrites the file's layout in place without changing its meaning:
//
//   - each entry starts with its keyword and name on one line, and each
//     property, junk token and standalone comment gets its own indented
//     line;
//   - a comment that shares a line with the token before it stays on that
//     line;
//   - keywords are written in lower case;
//   - entries are separated by one blank line, and the file ends with a
//     newline.
//
// Values, comments and macro bodies are kept exactly as written. The file
// keeps its line ending style.
func Format(f *File) {
	FormatWith(f, FormatIndent)
}

// FormatWith is Format with a different property indentation, such as a tab.
func FormatWith(f *File, indent string) {
	nl := f.Newline()
	f.Header = formatLines(f.Header, "", nl, false)
	for i, e := range f.Entries {
		last := i == len(f.Entries)-1
		switch e := e.(type) {
		case *Machine:
			e.Leading = formatLeading(e.Leading, nl)
			e.Keyword.Text = e.Keyword.Name()
			if e.Name != nil {
				e.NameSep = []*Trivia{space()}
			}
			e.Body = formatLines(e.Body, indent, nl, true)
			e.Body = append(e.Body, whitespace(nl))
			if !last {
				e.Body = append(e.Body, whitespace(nl))
			}
		case *Macro:
			e.Leading = formatLeading(e.Leading, nl)
			e.Keyword.Text = e.Keyword.Name()
			if e.Name != nil {
				e.NameSep = []*Trivia{space()}
			} else {
				e.NameSep = nil
			}
			e.Trailing = formatLines(e.Trailing, "", nl, false)
			if len(e.Trailing) > 0 && !last {
				e.Trailing = append(e.Trailing, whitespace(nl))
			}
		}
	}
}

// formatLeading keeps the comments above an entry, one per line.
func formatLeading(nodes []Node, nl string) []Node {
	var out []Node
	for _, n := range nodes {
		if isTrivia(n, Comment) {
			out = append(out, n, whitespace(nl))
		}
	}
	return out
}

// formatLines lays out properties, junk and comments one per line. When
// afterHead is true the first line starts with a newline, since it follows an
// entry's keyword and name; otherwise it starts where the nodes start. The
// result ends with a newline unless it is empty or afterHead is true.
func formatLines(nodes []Node, indent, nl string, afterHead bool) []Node {
	var out []Node
	first := true
	// sawNewline tracks whether the source had a line break since the
	// previous meaningful node (or the entry's head).
	sawNewline := !afterHead
	for _, n := range nodes {
		switch n := n.(type) {
		case *Trivia:
			switch n.Kind {
			case Whitespace:
				if strings.Contains(n.Text, "\n") {
					sawNewline = true
				}
				continue
			case Comment:
				if !sawNewline && (!first || afterHead) {
					out = append(out, space(), n)
					first = false
					continue
				}
			}
		case *Property:
			n.Key.Text = n.Key.Name()
			if n.Value != nil {
				n.Sep = []*Trivia{space()}
			}
		}
		switch {
		case first && !afterHead:
			out = append(out, whitespace(indent))
		default:
			out = append(out, whitespace(nl+indent))
		}
		out = append(out, n)
		first = false
		sawNewline = false
	}
	if !afterHead && len(out) > 0 {
		out = append(out, whitespace(nl))
	}
	return dropEmpty(out)
}

func dropEmpty(nodes []Node) []Node {
	out := nodes[:0]
	for _, n := range nodes {
		if t, ok := n.(*Trivia); ok && t.Text == "" {
			continue
		}
		out = append(out, n)
	}
	return out
}

func space() *Trivia { return whitespace(" ") }

func whitespace(s string) *Trivia {
	return &Trivia{Kind: Whitespace, Text: s, Offset: -1}
}
