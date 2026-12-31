package ast

import "strings"

// Context says what a netrc reader expects at a position.
type Context int

const (
	// KeywordContext is where a keyword (or a comment) is expected.
	KeywordContext Context = iota
	// MachineNameContext is right after the machine keyword.
	MachineNameContext
	// ValueContext is right after login, password or account.
	ValueContext
	// CommentContext is inside a comment.
	CommentContext
	// MacroContext is on a macdef line or inside a macro body.
	MacroContext
)

// Cursor describes a position in netrc source for editor features such as
// completion.
type Cursor struct {
	Context Context
	// Key is the property keyword (lower case) in ValueContext.
	Key string
	// InMachine reports whether the position is inside a machine or default
	// entry, where properties belong.
	InMachine bool
	// Prefix is the part of the word before the position, and PrefixStart its
	// byte offset.
	Prefix      string
	PrefixStart int
}

// CursorAt describes the byte offset in src.
func CursorAt(src string, offset int) Cursor {
	if offset > len(src) {
		offset = len(src)
	}
	start := offset
	for start > 0 && !isBlank(src[start-1]) {
		start--
	}
	c := Cursor{Prefix: src[start:offset], PrefixStart: start}

	l := lexer{src: src[:start]}
	l.run()

	for _, t := range l.tokens {
		if t.kind != tokKeyword {
			continue
		}
		switch KeywordOf(t.text) {
		case "machine", "default":
			c.InMachine = true
		case "macdef":
			c.InMachine = false
		}
	}

	if n := len(l.tokens); n > 0 {
		last := l.tokens[n-1]
		if last.kind == tokComment {
			c.Context = CommentContext
			return c
		}
		if last.kind == tokMacroBody {
			if _, _, found := findEmptyLine(last.text, 0); !found {
				c.Context = MacroContext
				return c
			}
		}
	}
	if strings.HasPrefix(c.Prefix, "#") && l.expect == expectKeyword {
		c.Context = CommentContext
		return c
	}

	switch l.expect {
	case expectMachineName:
		c.Context = MachineNameContext
	case expectValue, expectAccountValue:
		c.Context = ValueContext
		for k := len(l.tokens) - 1; k >= 0; k-- {
			if l.tokens[k].kind == tokKeyword {
				c.Key = KeywordOf(l.tokens[k].text)
				break
			}
		}
	default:
		c.Context = KeywordContext
	}
	return c
}
