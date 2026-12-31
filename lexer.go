package netrc

import (
	"fmt"
	"strings"
)

// tokenKind classifies a piece of netrc source text.
type tokenKind int

const (
	// tokWhitespace is a run of spaces, tabs, carriage returns and newlines.
	tokWhitespace tokenKind = iota
	// tokComment is a '#' in keyword position and the rest of its line,
	// excluding the line ending.
	tokComment
	// tokKeyword is one of machine, default, login, password, account or
	// macdef, matched case-insensitively.
	tokKeyword
	// tokName is the name following machine or macdef.
	tokName
	// tokValue is the value following login, password or account.
	tokValue
	// tokJunk is any other token in keyword position. It is kept so the file
	// round-trips but has no meaning.
	tokJunk
	// tokMacroBody is the raw text after a macdef name: the rest of the name
	// line, the body lines and the empty line that ends the macro.
	tokMacroBody
)

// token is one piece of netrc source. Concatenating the text of every token
// reproduces the original input byte for byte.
type token struct {
	kind tokenKind
	text string
}

// lexer state: what the next non-whitespace token means.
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

// keywordOf returns the lower-cased keyword text when s is a netrc keyword,
// or "" when it is not.
func keywordOf(s string) string {
	switch k := strings.ToLower(s); k {
	case "machine", "default", "login", "password", "account", "macdef":
		return k
	}
	return ""
}

// isPropertyKeyword reports whether kw takes a value inside an entry.
func isPropertyKeyword(kw string) bool {
	return kw == "login" || kw == "password" || kw == "account"
}

// lex splits netrc source into tokens following the format described by GNU
// inetutils and implemented by curl:
//
//   - tokens are separated by spaces, tabs and newlines, which otherwise
//     carry no meaning;
//   - keywords match case-insensitively;
//   - machine takes the next token as its name, and login and password take
//     the next token as their value, whatever it looks like;
//   - account takes the next token as its value unless that token is
//     machine, default or macdef;
//   - a token starting with '#' in keyword position starts a comment that
//     runs to the end of the line;
//   - a token starting with '"' is a quoted string ending at the next
//     unescaped '"';
//   - macdef takes a name on the same line, and its body runs from the next
//     line to the first empty line.
func lex(s string) ([]token, error) {
	tokens := make([]token, 0, 64)
	expect := expectKeyword
	i := 0
	for i < len(s) {
		if isBlank(s[i]) {
			j := i
			for j < len(s) && isBlank(s[j]) {
				j++
			}
			tokens = append(tokens, token{tokWhitespace, s[i:j]})
			i = j
			continue
		}

		quoted := s[i] == '"'
		var end int
		if quoted {
			e, ok := quotedEnd(s, i)
			if !ok {
				return nil, fmt.Errorf("%w: unterminated quoted string on line %d", ErrInvalidNetrc, lineAt(s, i))
			}
			end = e
		} else {
			end = i
			for end < len(s) && !isBlank(s[end]) {
				end++
			}
		}
		text := s[i:end]

		switch expect {
		case expectMachineName:
			tokens = append(tokens, token{tokName, text})
			expect = expectKeyword
			i = end
			continue
		case expectValue:
			tokens = append(tokens, token{tokValue, text})
			expect = expectKeyword
			i = end
			continue
		case expectAccountValue:
			expect = expectKeyword
			if kw := keywordOf(text); quoted || text[0] == '#' || (kw != "machine" && kw != "default" && kw != "macdef") {
				tokens = append(tokens, token{tokValue, text})
				i = end
				continue
			}
			// The account has no value; reread this token as a keyword.
			continue
		}

		// Keyword position.
		if !quoted && s[i] == '#' {
			e := strings.IndexByte(s[i:], '\n')
			if e == -1 {
				e = len(s)
			} else {
				e += i
				if e > i && s[e-1] == '\r' {
					e--
				}
			}
			tokens = append(tokens, token{tokComment, s[i:e]})
			i = e
			continue
		}

		kw := ""
		if !quoted {
			kw = keywordOf(text)
		}
		switch kw {
		case "":
			tokens = append(tokens, token{tokJunk, text})
			i = end
		case "machine":
			tokens = append(tokens, token{tokKeyword, text})
			expect = expectMachineName
			i = end
		case "default":
			tokens = append(tokens, token{tokKeyword, text})
			i = end
		case "login", "password":
			tokens = append(tokens, token{tokKeyword, text})
			expect = expectValue
			i = end
		case "account":
			tokens = append(tokens, token{tokKeyword, text})
			expect = expectAccountValue
			i = end
		case "macdef":
			tokens = append(tokens, token{tokKeyword, text})
			tokens, i = lexMacro(s, end, tokens)
		}
	}
	if expect == expectMachineName {
		return nil, fmt.Errorf("%w: machine without a name on line %d", ErrInvalidNetrc, lineAt(s, len(s)))
	}
	return tokens, nil
}

// lexMacro reads what follows a macdef keyword: optional blanks and a name on
// the same line, then the body through the first empty line. It returns the
// extended token list and the position after the macro.
func lexMacro(s string, i int, tokens []token) ([]token, int) {
	j := i
	for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
		j++
	}
	if j > i {
		tokens = append(tokens, token{tokWhitespace, s[i:j]})
	}
	nameEnd := j
	for nameEnd < len(s) && !isBlank(s[nameEnd]) {
		nameEnd++
	}
	if nameEnd > j {
		tokens = append(tokens, token{tokName, s[j:nameEnd]})
	}
	_, end, _ := findEmptyLine(s, nameEnd)
	tokens = append(tokens, token{tokMacroBody, s[nameEnd:end]})
	return tokens, end
}

// quotedEnd returns the position just past the closing quote of the quoted
// string starting at s[i], and false when the string is never closed.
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

// unquote decodes a value token. Quoted tokens are unwrapped and the escapes
// \n, \r and \t are decoded; any other escaped character stands for itself,
// as in curl. Bare tokens are returned unchanged.
func unquote(text string) string {
	if len(text) < 2 || text[0] != '"' || text[len(text)-1] != '"' {
		return text
	}
	inner := text[1 : len(text)-1]
	var b strings.Builder
	b.Grow(len(inner))
	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if c != '\\' || i+1 >= len(inner) {
			b.WriteByte(c)
			continue
		}
		i++
		switch inner[i] {
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		default:
			b.WriteByte(inner[i])
		}
	}
	return b.String()
}

// quoteIfNeeded returns value as a netrc token. Empty values, values that
// start with '#' and values containing whitespace, double quotes or
// backslashes are quoted and escaped the way curl reads them. Other values
// are written bare so simple files round-trip unchanged.
func quoteIfNeeded(value string) string {
	if !needsQuoting(value) {
		return value
	}
	var b strings.Builder
	b.Grow(2*len(value) + 2)
	b.WriteByte('"')
	for i := 0; i < len(value); i++ {
		switch c := value[i]; c {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func needsQuoting(value string) bool {
	if value == "" || value[0] == '#' {
		return true
	}
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case ' ', '\t', '\n', '\r', '"', '\\':
			return true
		}
	}
	return false
}
