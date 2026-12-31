package ast

import "strings"

// Unquote decodes a raw value. A quoted value is unwrapped and the escapes
// \n, \r and \t are decoded; any other escaped character stands for itself,
// as in curl. A bare value is returned unchanged.
func Unquote(raw string) string {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return raw
	}
	inner := raw[1 : len(raw)-1]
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

// Quote returns s as a raw value. Empty values, values starting with '#' and
// values containing whitespace, double quotes or backslashes are quoted and
// escaped the way curl reads them. Other values are returned unchanged.
func Quote(s string) string {
	if !NeedsQuoting(s) {
		return s
	}
	var b strings.Builder
	b.Grow(2*len(s) + 2)
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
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

// NeedsQuoting reports whether Quote would quote s.
func NeedsQuoting(s string) bool {
	if s == "" || s[0] == '#' {
		return true
	}
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', '\n', '\r', '"', '\\':
			return true
		}
	}
	return false
}
