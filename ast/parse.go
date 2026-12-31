package ast

import (
	"fmt"
	"strings"
)

// Error is a syntax error at a byte offset.
type Error struct {
	Offset int
	// End is the offset just past the offending text.
	End int
	Msg string
}

func (e *Error) Error() string { return e.Msg }

// ErrorList is the list of syntax errors found by Parse.
type ErrorList []*Error

func (l ErrorList) Error() string {
	switch len(l) {
	case 0:
		return "no errors"
	case 1:
		return l[0].Msg
	}
	return fmt.Sprintf("%s (and %d more errors)", l[0].Msg, len(l)-1)
}

// Parse parses netrc source. It always returns a tree that prints back to
// src byte for byte. When the source is malformed it also returns an
// ErrorList; the tree then holds the best reading of the input, such as a
// machine with a nil Name or a quoted value that runs to the end of the file.
func Parse(src string) (*File, error) {
	tokens, errs := lex(src)
	f := build(tokens)
	if len(errs) > 0 {
		for _, e := range errs {
			e.Msg = fmt.Sprintf("line %d: %s", lineAt(src, e.Offset), e.Msg)
		}
		return f, errs
	}
	return f, nil
}

type tokenKind int

const (
	tokWhitespace tokenKind = iota
	tokComment
	tokKeyword
	tokName
	tokValue
	tokJunk
	tokMacroBody
)

type token struct {
	kind   tokenKind
	text   string
	offset int
}

type expectation int

const (
	expectKeyword expectation = iota
	expectMachineName
	expectValue
	expectAccountValue
)

func isBlank(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

// KeywordOf returns s in lower case when it is a netrc keyword, or "".
func KeywordOf(s string) string {
	switch k := strings.ToLower(s); k {
	case "machine", "default", "login", "password", "account", "macdef":
		return k
	}
	return ""
}

// IsPropertyKey reports whether kw (lower case) is login, password or
// account.
func IsPropertyKey(kw string) bool {
	return kw == "login" || kw == "password" || kw == "account"
}

func lex(s string) ([]token, ErrorList) {
	l := lexer{src: s}
	l.run()
	return l.tokens, l.errs
}

type lexer struct {
	src    string
	pos    int
	expect expectation
	tokens []token
	errs   ErrorList
}

func (l *lexer) emit(kind tokenKind, end int) {
	l.tokens = append(l.tokens, token{kind, l.src[l.pos:end], l.pos})
	l.pos = end
}

func (l *lexer) run() {
	s := l.src
	for l.pos < len(s) {
		i := l.pos
		if isBlank(s[i]) {
			j := i
			for j < len(s) && isBlank(s[j]) {
				j++
			}
			l.emit(tokWhitespace, j)
			continue
		}

		quoted := s[i] == '"'
		var end int
		if quoted {
			e, ok := quotedEnd(s, i)
			if !ok {
				l.errs = append(l.errs, &Error{Offset: i, End: len(s), Msg: "unterminated quoted string"})
				e = len(s)
			}
			end = e
		} else {
			end = i
			for end < len(s) && !isBlank(s[end]) {
				end++
			}
		}
		text := s[i:end]

		switch l.expect {
		case expectMachineName:
			l.expect = expectKeyword
			l.emit(tokName, end)
			continue
		case expectValue:
			l.expect = expectKeyword
			l.emit(tokValue, end)
			continue
		case expectAccountValue:
			l.expect = expectKeyword
			if kw := KeywordOf(text); quoted || text[0] == '#' || (kw != "machine" && kw != "default" && kw != "macdef") {
				l.emit(tokValue, end)
			}
			// Otherwise the account has no value; reread the token as a
			// keyword.
			continue
		}

		if !quoted && s[i] == '#' {
			e := strings.IndexByte(s[i:], '\n')
			if e == -1 {
				e = len(s)
			} else {
				e += i
			}
			// Carriage returns ending the line are whitespace, not comment.
			for e > i+1 && s[e-1] == '\r' {
				e--
			}
			l.emit(tokComment, e)
			continue
		}

		kw := ""
		if !quoted {
			kw = KeywordOf(text)
		}
		switch kw {
		case "":
			l.emit(tokJunk, end)
		case "machine":
			l.expect = expectMachineName
			l.emit(tokKeyword, end)
		case "default":
			l.emit(tokKeyword, end)
		case "login", "password":
			l.expect = expectValue
			l.emit(tokKeyword, end)
		case "account":
			l.expect = expectAccountValue
			l.emit(tokKeyword, end)
		case "macdef":
			l.emit(tokKeyword, end)
			l.macro()
		}
	}
	if l.expect == expectMachineName {
		// Report the machine keyword itself.
		for k := len(l.tokens) - 1; k >= 0; k-- {
			if l.tokens[k].kind == tokKeyword {
				t := l.tokens[k]
				l.errs = append(l.errs, &Error{Offset: t.offset, End: t.offset + len(t.text), Msg: "machine without a name"})
				break
			}
		}
	}
}

// macro reads what follows a macdef keyword: blanks and a name on the same
// line, then the body through the first empty line.
func (l *lexer) macro() {
	s := l.src
	j := l.pos
	for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
		j++
	}
	if j > l.pos {
		l.emit(tokWhitespace, j)
	}
	nameEnd := j
	for nameEnd < len(s) && !isBlank(s[nameEnd]) {
		nameEnd++
	}
	if nameEnd > j {
		l.emit(tokName, nameEnd)
	}
	_, end, _ := findEmptyLine(s, l.pos)
	l.emit(tokMacroBody, end)
}

func quotedEnd(s string, i int) (int, bool) {
	for k := i + 1; k < len(s); k++ {
		switch s[k] {
		case '\\':
			k++
		case '"':
			return k + 1, true
		}
	}
	return 0, false
}

// findEmptyLine looks for an empty line, a newline followed by optional
// carriage returns and another newline, starting at from. It returns the
// position of the first newline, the position just past the second, and
// whether one was found. When none is found both positions are len(s).
func findEmptyLine(s string, from int) (int, int, bool) {
	for k := from; k < len(s); k++ {
		if s[k] != '\n' {
			continue
		}
		m := k + 1
		for m < len(s) && s[m] == '\r' {
			m++
		}
		if m < len(s) && s[m] == '\n' {
			return k, m + 1, true
		}
	}
	return len(s), len(s), false
}

func lineAt(s string, pos int) int {
	return strings.Count(s[:pos], "\n") + 1
}

func trivia(t token) *Trivia {
	kind := Whitespace
	switch t.kind {
	case tokComment:
		kind = Comment
	case tokJunk:
		kind = Junk
	}
	return &Trivia{Kind: kind, Text: t.text, Offset: t.offset}
}

func build(tokens []token) *File {
	f := &File{}
	body := &f.Header
	for i := 0; i < len(tokens); {
		t := tokens[i]
		if t.kind != tokKeyword {
			*body = append(*body, trivia(t))
			i++
			continue
		}
		kw := &Keyword{Text: t.text, Offset: t.offset}
		i++
		switch kw.Name() {
		case "machine", "default":
			m := &Machine{Keyword: kw}
			if kw.Name() == "machine" {
				j := i
				var sep []*Trivia
				for j < len(tokens) && tokens[j].kind == tokWhitespace {
					sep = append(sep, trivia(tokens[j]))
					j++
				}
				if j < len(tokens) && tokens[j].kind == tokName {
					m.NameSep = sep
					m.Name = &Value{Raw: tokens[j].text, Offset: tokens[j].offset}
					i = j + 1
				}
			}
			f.Entries = append(f.Entries, m)
			body = &m.Body
		case "macdef":
			m := &Macro{Keyword: kw, ContentOffset: -1}
			if i < len(tokens) && tokens[i].kind == tokWhitespace {
				m.NameSep = append(m.NameSep, trivia(tokens[i]))
				i++
			}
			if i < len(tokens) && tokens[i].kind == tokName {
				m.Name = &Value{Raw: tokens[i].text, Offset: tokens[i].offset}
				i++
			}
			if i < len(tokens) && tokens[i].kind == tokMacroBody {
				m.Content = tokens[i].text
				m.ContentOffset = tokens[i].offset
				i++
			}
			f.Entries = append(f.Entries, m)
			body = &m.Trailing
		default:
			p := &Property{Key: kw}
			j := i
			var sep []*Trivia
			for j < len(tokens) && tokens[j].kind == tokWhitespace {
				sep = append(sep, trivia(tokens[j]))
				j++
			}
			if j < len(tokens) && tokens[j].kind == tokValue {
				p.Sep = sep
				p.Value = &Value{Raw: tokens[j].text, Offset: tokens[j].offset}
				i = j + 1
			}
			*body = append(*body, p)
		}
	}

	// Comment lines above an entry belong to it, not to the entry before.
	for i := 1; i < len(f.Entries); i++ {
		prev := tail(f.Entries[i-1])
		// A macro's content ends with a newline, so what follows it starts a
		// line.
		_, afterMacro := f.Entries[i-1].(*Macro)
		keep, move := splitTrailingComments(*prev, afterMacro)
		if len(move) > 0 {
			*prev = keep
			setLeading(f.Entries[i], append(move, leading(f.Entries[i])...))
		}
	}
	return f
}

// tail returns the node list at the end of an entry.
func tail(e Entry) *[]Node {
	switch e := e.(type) {
	case *Machine:
		return &e.Body
	case *Macro:
		return &e.Trailing
	}
	return nil
}

func leading(e Entry) []Node {
	switch e := e.(type) {
	case *Machine:
		return e.Leading
	case *Macro:
		return e.Leading
	}
	return nil
}

func setLeading(e Entry, nodes []Node) {
	switch e := e.(type) {
	case *Machine:
		e.Leading = nodes
	case *Macro:
		e.Leading = nodes
	}
}

func isTrivia(n Node, kinds ...TriviaKind) bool {
	t, ok := n.(*Trivia)
	if !ok {
		return false
	}
	for _, k := range kinds {
		if t.Kind == k {
			return true
		}
	}
	return false
}

// splitTrailingComments splits off the comment lines, and what follows them,
// at the end of an entry. A comment on the same line as the entry's last
// property stays with the entry. startsLine says whether nodes begin at the
// start of a line.
func splitTrailingComments(nodes []Node, startsLine bool) ([]Node, []Node) {
	r := len(nodes)
	for r > 0 && isTrivia(nodes[r-1], Whitespace, Comment) {
		r--
	}
	seenNewline := startsLine && r == 0
	for j := r; j < len(nodes); j++ {
		t := nodes[j].(*Trivia)
		if t.Kind == Whitespace && strings.Contains(t.Text, "\n") {
			seenNewline = true
			continue
		}
		if t.Kind != Comment || !seenNewline {
			continue
		}
		if j == 0 {
			// The comment starts the list, right after a macro.
			return nil, nodes
		}
		ws := nodes[j-1].(*Trivia)
		cut := strings.LastIndexByte(ws.Text, '\n') + 1
		keep := append([]Node{}, nodes[:j-1]...)
		keep = append(keep, &Trivia{Kind: Whitespace, Text: ws.Text[:cut], Offset: ws.Offset})
		var move []Node
		if cut < len(ws.Text) {
			move = append(move, &Trivia{Kind: Whitespace, Text: ws.Text[cut:], Offset: ws.Offset + cut})
		}
		move = append(move, nodes[j:]...)
		return keep, move
	}
	return nodes, nil
}
