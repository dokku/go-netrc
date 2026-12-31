// Package ast is a lossless, editable syntax tree for netrc files.
//
// Parse turns netrc source into a *File whose nodes keep every byte of the
// input: printing an unmodified tree with String reproduces the source
// exactly. Nodes can be edited in place, directly or through helpers such as
// Machine.Set and File.AddMachine, and printing reflects the edits while
// leaving untouched text alone.
//
// The grammar follows GNU inetutils and curl:
//
//	File     := Header Entry*
//	Entry    := Machine | Macro
//	Machine  := ("machine" Name | "default") (Property | Trivia)*
//	Property := ("login" | "password" | "account") Value?
//	Macro    := "macdef" Name? Content (Property | Trivia)*
//
// Keywords match case-insensitively. Trivia is whitespace, comments and junk
// (unknown tokens), which carry no meaning. A Property outside a Machine, in
// the header or after a macro, is kept but belongs to no entry.
//
// Offsets are byte offsets into the source as parsed. Nodes created or
// changed after parsing have an offset of -1; parse the printed file again to
// get fresh offsets.
package ast

import (
	"strings"
)

// Node is any element of the tree.
type Node interface {
	// Pos is the byte offset of the node's first byte in the parsed source,
	// or -1 for nodes created after parsing.
	Pos() int
	// End is the byte offset just past the node, or -1 when unknown.
	End() int
	write(b *strings.Builder)
}

// Entry is a top-level entry: *Machine or *Macro.
type Entry interface {
	Node
	entry()
}

// TriviaKind classifies text that carries no meaning.
type TriviaKind int

const (
	// Whitespace is a run of spaces, tabs, carriage returns and newlines.
	Whitespace TriviaKind = iota
	// Comment is a '#' where a keyword is expected, through the end of its
	// line, excluding the line ending.
	Comment
	// Junk is an unknown token where a keyword is expected. netrc readers
	// ignore it.
	Junk
)

func (k TriviaKind) String() string {
	switch k {
	case Whitespace:
		return "whitespace"
	case Comment:
		return "comment"
	case Junk:
		return "junk"
	}
	return "unknown"
}

// Trivia is whitespace, a comment or a junk token.
type Trivia struct {
	Kind   TriviaKind
	Text   string
	Offset int
}

func (t *Trivia) Pos() int { return t.Offset }
func (t *Trivia) End() int { return end(t.Offset, t.Text) }
func (t *Trivia) write(b *strings.Builder) {
	b.WriteString(t.Text)
}

// Keyword is one of machine, default, login, password, account or macdef, as
// spelled in the source.
type Keyword struct {
	Text   string
	Offset int
}

func (k *Keyword) Pos() int { return k.Offset }
func (k *Keyword) End() int { return end(k.Offset, k.Text) }
func (k *Keyword) write(b *strings.Builder) {
	b.WriteString(k.Text)
}

// Name returns the keyword in lower case.
func (k *Keyword) Name() string { return strings.ToLower(k.Text) }

// Value is a machine name, macro name or property value as written in the
// source: bare, or quoted with escapes.
type Value struct {
	Raw    string
	Offset int
}

// NewValue returns a value node holding s, quoted when it needs to be.
func NewValue(s string) *Value {
	return &Value{Raw: Quote(s), Offset: -1}
}

func (v *Value) Pos() int { return v.Offset }
func (v *Value) End() int { return end(v.Offset, v.Raw) }
func (v *Value) write(b *strings.Builder) {
	b.WriteString(v.Raw)
}

// Text returns the decoded value.
func (v *Value) Text() string { return Unquote(v.Raw) }

// SetText replaces the value, quoting it when it needs to be.
func (v *Value) SetText(s string) {
	v.Raw = Quote(s)
	v.Offset = -1
}

// Quoted reports whether the value is written as a quoted string.
func (v *Value) Quoted() bool { return strings.HasPrefix(v.Raw, `"`) }

// Property is a login, password or account keyword and its value. Value is
// nil when the keyword has none, which happens at the end of the file or for
// an account followed by machine, default or macdef.
type Property struct {
	Key *Keyword
	// Sep is the whitespace between the key and the value.
	Sep   []*Trivia
	Value *Value
}

func (p *Property) Pos() int { return p.Key.Pos() }
func (p *Property) End() int {
	if p.Value != nil {
		return p.Value.End()
	}
	return p.Key.End()
}
func (p *Property) write(b *strings.Builder) {
	p.Key.write(b)
	for _, t := range p.Sep {
		t.write(b)
	}
	if p.Value != nil {
		p.Value.write(b)
	}
}

// Machine is a machine entry, or the default entry when its keyword is
// default.
type Machine struct {
	// Leading holds the whitespace and comment lines above the entry.
	Leading []Node
	Keyword *Keyword
	// NameSep is the whitespace between the keyword and the name.
	NameSep []*Trivia
	// Name is nil for the default entry, and for a machine keyword at the end
	// of the file.
	Name *Value
	// Body holds the entry's properties and trivia up to the next entry.
	Body []Node
}

func (*Machine) entry() {}

func (m *Machine) Pos() int { return m.Keyword.Pos() }
func (m *Machine) End() int { return lastEnd(m.Keyword, m.NameSep, m.Name, m.Body) }
func (m *Machine) write(b *strings.Builder) {
	writeNodes(b, m.Leading)
	m.Keyword.write(b)
	for _, t := range m.NameSep {
		t.write(b)
	}
	if m.Name != nil {
		m.Name.write(b)
	}
	writeNodes(b, m.Body)
}

// IsDefault reports whether this is the default entry.
func (m *Machine) IsDefault() bool { return m.Keyword.Name() == "default" }

// NameText returns the decoded machine name, "default" for the default
// entry, or "" when the name is missing.
func (m *Machine) NameText() string {
	if m.IsDefault() {
		return "default"
	}
	if m.Name == nil {
		return ""
	}
	return m.Name.Text()
}

// Properties returns the entry's properties in order.
func (m *Machine) Properties() []*Property {
	return properties(m.Body)
}

// Macro is a macdef entry.
type Macro struct {
	Leading []Node
	Keyword *Keyword
	// NameSep is the spaces and tabs between the keyword and the name.
	NameSep []*Trivia
	// Name is nil when the macdef line has no name.
	Name *Value
	// Content is the raw text after the name: the rest of the macdef line,
	// the body lines and the empty line that ends the macro.
	Content string
	// ContentOffset is the byte offset of Content.
	ContentOffset int
	// Trailing holds what follows the macro up to the next entry. Properties
	// here belong to no machine.
	Trailing []Node
}

func (*Macro) entry() {}

func (m *Macro) Pos() int { return m.Keyword.Pos() }
func (m *Macro) End() int {
	e := lastEnd(m.Keyword, m.NameSep, m.Name, nil)
	if m.ContentOffset >= 0 {
		e = m.ContentOffset + len(m.Content)
	}
	if t := lastEnd(nil, nil, nil, m.Trailing); t > e {
		e = t
	}
	return e
}
func (m *Macro) write(b *strings.Builder) {
	writeNodes(b, m.Leading)
	m.Keyword.write(b)
	for _, t := range m.NameSep {
		t.write(b)
	}
	if m.Name != nil {
		m.Name.write(b)
	}
	b.WriteString(m.Content)
	writeNodes(b, m.Trailing)
}

// NameText returns the macro name, or "" when it is missing.
func (m *Macro) NameText() string {
	if m.Name == nil {
		return ""
	}
	return m.Name.Raw
}

// Body returns the macro's lines: every line after the macdef line up to the
// empty line that ends it. Each line keeps its line ending.
func (m *Macro) Body() string {
	start, end := m.BodyRange()
	return m.Content[start:end]
}

// BodyRange returns the start and end of the body within Content.
func (m *Macro) BodyRange() (int, int) {
	raw := m.Content
	lineEnd := strings.IndexByte(raw, '\n')
	if lineEnd == -1 {
		return len(raw), len(raw)
	}
	start, _, found := findEmptyLine(raw, lineEnd)
	if !found {
		return lineEnd + 1, len(raw)
	}
	if start < lineEnd+1 {
		return lineEnd + 1, lineEnd + 1
	}
	return lineEnd + 1, start + 1
}

// Terminated reports whether the macro ends with an empty line. Only a macro
// at the end of the file can be unterminated.
func (m *Macro) Terminated() bool {
	_, _, found := findEmptyLine(m.Content, 0)
	return found
}

// File is a parsed netrc file.
type File struct {
	// Header holds what comes before the first entry.
	Header  []Node
	Entries []Entry
}

func (f *File) Pos() int { return 0 }
func (f *File) End() int {
	e := lastEnd(nil, nil, nil, f.Header)
	if len(f.Entries) > 0 {
		if x := f.Entries[len(f.Entries)-1].End(); x > e {
			e = x
		}
	}
	return e
}
func (f *File) write(b *strings.Builder) {
	writeNodes(b, f.Header)
	for _, e := range f.Entries {
		e.write(b)
	}
}

// String prints the file.
func (f *File) String() string {
	var b strings.Builder
	f.write(&b)
	return b.String()
}

// Print returns the source text of any node.
func Print(n Node) string {
	var b strings.Builder
	n.write(&b)
	return b.String()
}

// Machines returns the machine and default entries in order.
func (f *File) Machines() []*Machine {
	var out []*Machine
	for _, e := range f.Entries {
		if m, ok := e.(*Machine); ok {
			out = append(out, m)
		}
	}
	return out
}

// Macros returns the macdef entries in order.
func (f *File) Macros() []*Macro {
	var out []*Macro
	for _, e := range f.Entries {
		if m, ok := e.(*Macro); ok {
			out = append(out, m)
		}
	}
	return out
}

func properties(nodes []Node) []*Property {
	var out []*Property
	for _, n := range nodes {
		if p, ok := n.(*Property); ok {
			out = append(out, p)
		}
	}
	return out
}

func writeNodes(b *strings.Builder, nodes []Node) {
	for _, n := range nodes {
		n.write(b)
	}
}

func end(offset int, text string) int {
	if offset < 0 {
		return -1
	}
	return offset + len(text)
}

// lastEnd returns the largest known end offset among the given parts.
func lastEnd(k *Keyword, sep []*Trivia, name *Value, nodes []Node) int {
	e := -1
	if k != nil {
		e = max(e, k.End())
	}
	for _, t := range sep {
		e = max(e, t.End())
	}
	if name != nil {
		e = max(e, name.End())
	}
	for _, n := range nodes {
		e = max(e, n.End())
	}
	return e
}
