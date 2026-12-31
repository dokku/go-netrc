package lsp

import (
	"errors"
	"regexp"
	"strings"
	"unicode"

	"github.com/dokku/go-netrc/ast"
)

// targetKind says what kind of token a position is on.
type targetKind int

const (
	targetNone targetKind = iota
	targetMachineName
	targetDefault
	targetMacroName
	targetKeyword
	targetValue
)

// target is the token at a position.
type target struct {
	kind targetKind
	node ast.Node
	// name is the machine or macro name, the lower-case keyword, or the
	// decoded value.
	name string
	// key is the property keyword of a value.
	key string
}

// locate returns the token at a byte offset.
func (d *document) locate(offset int) target {
	inProps := func(nodes []ast.Node) target {
		for _, p := range propertiesOf(nodes) {
			if within(p.Key, offset) {
				return target{kind: targetKeyword, node: p.Key, name: p.Key.Name()}
			}
			if p.Value != nil && within(p.Value, offset) {
				return target{kind: targetValue, node: p.Value, name: p.Value.Text(), key: p.Key.Name()}
			}
		}
		return target{}
	}
	if t := inProps(d.file.Header); t.kind != targetNone {
		return t
	}
	for _, e := range d.file.Entries {
		switch e := e.(type) {
		case *ast.Machine:
			if within(e.Keyword, offset) {
				if e.IsDefault() {
					return target{kind: targetDefault, node: e.Keyword, name: "default"}
				}
				return target{kind: targetKeyword, node: e.Keyword, name: e.Keyword.Name()}
			}
			if e.Name != nil && within(e.Name, offset) {
				return target{kind: targetMachineName, node: e.Name, name: e.Name.Text()}
			}
			if t := inProps(e.Body); t.kind != targetNone {
				return t
			}
		case *ast.Macro:
			if within(e.Keyword, offset) {
				return target{kind: targetKeyword, node: e.Keyword, name: e.Keyword.Name()}
			}
			if e.Name != nil && within(e.Name, offset) {
				return target{kind: targetMacroName, node: e.Name, name: e.NameText()}
			}
			if t := inProps(e.Trailing); t.kind != targetNone {
				return t
			}
		}
	}
	return target{}
}

func propertiesOf(nodes []ast.Node) []*ast.Property {
	var out []*ast.Property
	for _, n := range nodes {
		if p, ok := n.(*ast.Property); ok {
			out = append(out, p)
		}
	}
	return out
}

// allProperties returns every property in the file, inside entries or not.
func (d *document) allProperties() []*ast.Property {
	out := propertiesOf(d.file.Header)
	for _, e := range d.file.Entries {
		switch e := e.(type) {
		case *ast.Machine:
			out = append(out, propertiesOf(e.Body)...)
		case *ast.Macro:
			out = append(out, propertiesOf(e.Trailing)...)
		}
	}
	return out
}

// occurrences returns the tokens in the document that a target refers to,
// in file order. The first one is the occurrence netrc readers use.
func (d *document) occurrences(t target) []ast.Node {
	var out []ast.Node
	switch t.kind {
	case targetMachineName:
		for _, m := range d.file.Machines() {
			if !m.IsDefault() && m.Name != nil && strings.EqualFold(m.Name.Text(), t.name) {
				out = append(out, m.Name)
			}
		}
	case targetDefault:
		for _, m := range d.file.Machines() {
			if m.IsDefault() {
				out = append(out, m.Keyword)
			}
		}
	case targetMacroName:
		for _, m := range d.file.Macros() {
			if m.Name != nil && m.NameText() == t.name {
				out = append(out, m.Name)
			}
		}
	case targetKeyword:
		for _, e := range d.file.Entries {
			switch e := e.(type) {
			case *ast.Machine:
				if e.Keyword.Name() == t.name {
					out = append(out, e.Keyword)
				}
			case *ast.Macro:
				if e.Keyword.Name() == t.name {
					out = append(out, e.Keyword)
				}
			}
		}
		for _, p := range d.allProperties() {
			if p.Key.Name() == t.name {
				out = append(out, p.Key)
			}
		}
		sortNodes(out)
	case targetValue:
		for _, p := range d.allProperties() {
			if p.Key.Name() == t.key && p.Value != nil && p.Value.Text() == t.name {
				out = append(out, p.Value)
			}
		}
	}
	return out
}

func sortNodes(nodes []ast.Node) {
	for i := 1; i < len(nodes); i++ {
		for j := i; j > 0 && nodes[j].Pos() < nodes[j-1].Pos(); j-- {
			nodes[j], nodes[j-1] = nodes[j-1], nodes[j]
		}
	}
}

// Definition

// definition returns where the entry or macro at offset is defined: the
// first entry with that name, which is the one netrc readers use.
func (d *document) definition(offset int) []Location {
	t := d.locate(offset)
	switch t.kind {
	case targetMachineName, targetDefault, targetMacroName:
		if occ := d.occurrences(t); len(occ) > 0 {
			return []Location{{URI: d.uri, Range: d.span(occ[0])}}
		}
	}
	return []Location{}
}

// Highlights

func (d *document) highlights(offset int) []DocumentHighlight {
	t := d.locate(offset)
	out := []DocumentHighlight{}
	for i, n := range d.occurrences(t) {
		kind := highlightText
		switch t.kind {
		case targetMachineName, targetDefault, targetMacroName:
			// The first entry is the one in use.
			kind = highlightRead
			if i == 0 {
				kind = highlightWrite
			}
		}
		out = append(out, DocumentHighlight{Range: d.span(n), Kind: kind})
	}
	return out
}

// Rename

func (d *document) prepareRename(offset int) (*prepareRenameResult, error) {
	t := d.locate(offset)
	switch t.kind {
	case targetMachineName, targetMacroName, targetValue:
		return &prepareRenameResult{Range: d.span(t.node), Placeholder: t.name}, nil
	case targetDefault:
		return nil, errors.New("the default entry has no name to rename")
	}
	return nil, errors.New("only machine names, macro names and values can be renamed")
}

func (d *document) rename(offset int, newName string) (*WorkspaceEdit, error) {
	t := d.locate(offset)
	var raw string
	switch t.kind {
	case targetMachineName:
		if newName == "" {
			return nil, errors.New("a machine name cannot be empty")
		}
		if strings.EqualFold(newName, "default") {
			return nil, errors.New("default is reserved for the default entry")
		}
		if m := d.file.Machine(newName); m != nil && !m.IsDefault() && !strings.EqualFold(newName, t.name) {
			return nil, errors.New("machine " + newName + " already exists")
		}
		raw = ast.Quote(newName)
	case targetMacroName:
		if newName == "" || strings.ContainsFunc(newName, unicode.IsSpace) {
			return nil, errors.New("a macro name must be one word")
		}
		if d.file.Macro(newName) != nil && newName != t.name {
			return nil, errors.New("macro " + newName + " already exists")
		}
		raw = newName
	case targetValue:
		raw = ast.Quote(newName)
	default:
		return nil, errors.New("only machine names, macro names and values can be renamed")
	}
	edits := []TextEdit{}
	for _, n := range d.occurrences(t) {
		edits = append(edits, d.replace(n.Pos(), n.End(), raw))
	}
	return &WorkspaceEdit{Changes: map[string][]TextEdit{d.uri: edits}}, nil
}

// Links

var hostname = regexp.MustCompile(`^(?i)[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// links turns machine names that are hostnames into links to the host.
func (d *document) links() []DocumentLink {
	out := []DocumentLink{}
	for _, m := range d.file.Machines() {
		if m.IsDefault() || m.Name == nil {
			continue
		}
		name := m.Name.Text()
		if !hostname.MatchString(name) {
			continue
		}
		out = append(out, DocumentLink{
			Range:   d.span(m.Name),
			Target:  "https://" + name,
			Tooltip: "Open https://" + name,
		})
	}
	return out
}

// Workspace symbols

// workspaceSymbols returns the document's entries and macros whose names
// contain the query's characters in order, ignoring case.
func (d *document) workspaceSymbols(query string) []SymbolInformation {
	var out []SymbolInformation
	container := d.uri
	if i := strings.LastIndexByte(container, '/'); i != -1 {
		container = container[i+1:]
	}
	for _, e := range d.file.Entries {
		var name string
		var kind int
		var node ast.Node
		switch e := e.(type) {
		case *ast.Machine:
			name, kind, node = e.NameText(), symbolKindModule, e.Keyword
			if e.Name != nil {
				node = e.Name
			}
		case *ast.Macro:
			name, kind, node = e.NameText(), symbolKindFunction, e.Keyword
			if e.Name != nil {
				node = e.Name
			}
		}
		if name == "" || !fuzzyMatch(query, name) {
			continue
		}
		out = append(out, SymbolInformation{
			Name:          name,
			Kind:          kind,
			Location:      Location{URI: d.uri, Range: d.span(node)},
			ContainerName: container,
		})
	}
	return out
}

func fuzzyMatch(query, name string) bool {
	name = strings.ToLower(name)
	for _, r := range strings.ToLower(query) {
		i := strings.IndexRune(name, r)
		if i == -1 {
			return false
		}
		name = name[i+len(string(r)):]
	}
	return true
}
