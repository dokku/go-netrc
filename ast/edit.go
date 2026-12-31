package ast

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Property returns the first property with the given key, matched
// case-insensitively, or nil. When a key appears more than once, netrc
// readers use the first.
func (m *Machine) Property(key string) *Property {
	for _, n := range m.Body {
		if p, ok := n.(*Property); ok && strings.EqualFold(p.Key.Text, key) {
			return p
		}
	}
	return nil
}

// Set sets a property's value. An existing property is updated in place;
// otherwise a new one is added after the entry's last line, using the
// indentation the entry's properties already have.
func (m *Machine) Set(key, value string) *Property {
	if p := m.Property(key); p != nil {
		if p.Value == nil {
			p.Sep = []*Trivia{{Kind: Whitespace, Text: " ", Offset: -1}}
			p.Value = NewValue(value)
		} else {
			p.Value.SetText(value)
		}
		return p
	}

	if m.Name == nil && !m.IsDefault() {
		// A machine without a name would take the property key as its name.
		_ = m.SetName("")
	}
	nl := newlineOf(m)
	indent := m.Indent()
	p := &Property{
		Key:   &Keyword{Text: key, Offset: -1},
		Sep:   []*Trivia{{Kind: Whitespace, Text: " ", Offset: -1}},
		Value: NewValue(value),
	}

	last := len(m.Body) - 1
	if last >= 0 && isTrivia(m.Body[last], Whitespace) && strings.Contains(m.Body[last].(*Trivia).Text, "\n") {
		// Add the line right after the entry's last line, ahead of any blank
		// lines that separate it from the next entry.
		ws := m.Body[last].(*Trivia).Text
		cut := strings.IndexByte(ws, '\n') + 1
		m.Body = append(m.Body[:last],
			&Trivia{Kind: Whitespace, Text: ws[:cut] + indent, Offset: -1},
			p,
			&Trivia{Kind: Whitespace, Text: nl + ws[cut:], Offset: -1})
		return p
	}
	m.Body = append(m.Body,
		&Trivia{Kind: Whitespace, Text: nl + indent, Offset: -1},
		p,
		&Trivia{Kind: Whitespace, Text: nl, Offset: -1})
	return p
}

// Unset removes every property with the given key, matched
// case-insensitively, along with the whitespace before each.
func (m *Machine) Unset(key string) {
	var body []Node
	for _, n := range m.Body {
		if p, ok := n.(*Property); ok && strings.EqualFold(p.Key.Text, key) {
			if k := len(body) - 1; k >= 0 && isTrivia(body[k], Whitespace) {
				body = body[:k]
			}
			continue
		}
		body = append(body, n)
	}
	m.Body = body
}

// Indent returns the indentation of the entry's properties: that of the first
// property that starts a line, or two spaces.
func (m *Machine) Indent() string {
	for i, n := range m.Body {
		if _, ok := n.(*Property); !ok || i == 0 {
			continue
		}
		ws, ok := m.Body[i-1].(*Trivia)
		if !ok || ws.Kind != Whitespace {
			continue
		}
		if nl := strings.LastIndexByte(ws.Text, '\n'); nl != -1 {
			return ws.Text[nl+1:]
		}
	}
	return "  "
}

// SetName renames a machine. It returns an error for the default entry.
func (m *Machine) SetName(name string) error {
	if m.IsDefault() {
		return errors.New("the default entry has no name")
	}
	if m.Name == nil {
		m.NameSep = []*Trivia{{Kind: Whitespace, Text: " ", Offset: -1}}
		m.Name = NewValue(name)
		return nil
	}
	m.Name.SetText(name)
	return nil
}

// Machine returns the first machine whose name matches, ignoring case as
// hostnames do. The name "default" returns the default entry. It returns nil
// when nothing matches.
func (f *File) Machine(name string) *Machine {
	for _, m := range f.Machines() {
		if strings.EqualFold(m.NameText(), name) {
			return m
		}
	}
	return nil
}

// Default returns the first default entry, or nil.
func (f *File) Default() *Machine {
	for _, m := range f.Machines() {
		if m.IsDefault() {
			return m
		}
	}
	return nil
}

// Macro returns the first macro with the given name, or nil. Macro names are
// case-sensitive.
func (f *File) Macro(name string) *Macro {
	for _, m := range f.Macros() {
		if m.NameText() == name {
			return m
		}
	}
	return nil
}

// AddMachine appends a new machine entry with the given name.
func (f *File) AddMachine(name string) *Machine {
	nl := f.Newline()
	m := &Machine{
		Keyword: &Keyword{Text: "machine", Offset: -1},
		NameSep: []*Trivia{{Kind: Whitespace, Text: " ", Offset: -1}},
		Name:    NewValue(name),
		Body:    []Node{&Trivia{Kind: Whitespace, Text: nl, Offset: -1}},
	}
	f.Append(m)
	return m
}

// AddDefault appends a new default entry.
func (f *File) AddDefault() *Machine {
	m := &Machine{
		Keyword: &Keyword{Text: "default", Offset: -1},
		Body:    []Node{&Trivia{Kind: Whitespace, Text: f.Newline(), Offset: -1}},
	}
	f.Append(m)
	return m
}

// AddMacro appends a new macro. See ValidateMacro for the rules on name and
// body.
func (f *File) AddMacro(name, body string) (*Macro, error) {
	body, err := ValidateMacro(name, body)
	if err != nil {
		return nil, err
	}
	nl := f.Newline()
	m := &Macro{
		Keyword:       &Keyword{Text: "macdef", Offset: -1},
		NameSep:       []*Trivia{{Kind: Whitespace, Text: " ", Offset: -1}},
		Name:          &Value{Raw: name, Offset: -1},
		Content:       nl + body + nl,
		ContentOffset: -1,
	}
	f.Append(m)
	return m, nil
}

// SetBody replaces the macro's body. See ValidateMacro for the rules.
func (m *Macro) SetBody(body string) error {
	body, err := ValidateMacro(m.NameText(), body)
	if err != nil {
		return err
	}
	nl := "\n"
	if strings.Contains(m.Content, "\r\n") {
		nl = "\r\n"
	}
	m.Content = nl + body + nl
	m.ContentOffset = -1
	return nil
}

var emptyLineRe = regexp.MustCompile(`^\r*\n|\n\r*\n`)

// ValidateMacro checks a macro name and body and returns the body with a
// final newline added when it is missing. The name must be a single word.
// The body cannot contain an empty line, since an empty line ends a macro.
func ValidateMacro(name, body string) (string, error) {
	if name == "" || strings.ContainsAny(name, " \t\r\n") {
		return "", fmt.Errorf("invalid macro name %q: must be a single word", name)
	}
	if body != "" && !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	if emptyLineRe.MatchString(body) {
		return "", fmt.Errorf("invalid body for macro %q: an empty line would end the macro early", name)
	}
	return body, nil
}

// Append adds an entry at the end of the file. It first makes sure the
// entry will start on its own line, outside an unterminated macro and not as
// the value of a login or password that has none.
func (f *File) Append(e Entry) {
	f.seal()
	f.Entries = append(f.Entries, e)
}

// Remove removes an entry from the file.
func (f *File) Remove(e Entry) {
	kept := f.Entries[:0]
	for _, x := range f.Entries {
		if x != e {
			kept = append(kept, x)
		}
	}
	f.Entries = kept
}

func (f *File) seal() {
	nl := f.Newline()
	var nodes *[]Node
	if len(f.Entries) == 0 {
		nodes = &f.Header
	} else {
		last := f.Entries[len(f.Entries)-1]
		if mac, ok := last.(*Macro); ok && len(mac.Trailing) == 0 {
			for !mac.Terminated() {
				mac.Content += nl
			}
			return
		}
		if m, ok := last.(*Machine); ok && m.Name == nil && !m.IsDefault() {
			// A nameless machine would take the next token as its name.
			_ = m.SetName("")
		}
		nodes = tail(last)
	}

	// A login or password without a value would take the next token.
	k := len(*nodes) - 1
	for k >= 0 && isTrivia((*nodes)[k], Whitespace) {
		k--
	}
	if k >= 0 {
		if p, ok := (*nodes)[k].(*Property); ok && p.Value == nil {
			if kw := p.Key.Name(); kw == "login" || kw == "password" {
				p.Sep = []*Trivia{{Kind: Whitespace, Text: " ", Offset: -1}}
				p.Value = NewValue("")
			}
		}
	}

	if len(*nodes) == 0 {
		if len(f.Entries) > 0 {
			*nodes = append(*nodes, &Trivia{Kind: Whitespace, Text: nl, Offset: -1})
		}
		return
	}
	var b strings.Builder
	(*nodes)[len(*nodes)-1].write(&b)
	if !strings.HasSuffix(b.String(), "\n") {
		*nodes = append(*nodes, &Trivia{Kind: Whitespace, Text: nl, Offset: -1})
	}
}

// Newline returns "\r\n" when the file uses it, and "\n" otherwise.
func (f *File) Newline() string {
	if strings.Contains(f.String(), "\r\n") {
		return "\r\n"
	}
	return "\n"
}

func newlineOf(n Node) string {
	if strings.Contains(Print(n), "\r\n") {
		return "\r\n"
	}
	return "\n"
}
