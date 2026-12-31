// Package netrc reads, edits and writes netrc files.
//
// Parsing follows the format described by GNU inetutils and implemented by
// curl, including curl's quoted strings and macdef blocks. Edits keep every
// byte of the file that they do not touch, so comments and formatting
// survive a Parse, Set and Save cycle.
//
// The file is held as a syntax tree from the ast package, available through
// AST, for edits this package does not offer.
package netrc

import (
	"errors"
	"fmt"
	"strings"

	"github.com/dokku/go-netrc/ast"
)

// ErrInvalidNetrc means there was an error parsing the netrc file. Errors
// returned by Parse and ParseString for malformed input wrap it, along with
// the ast.ErrorList describing each problem.
var ErrInvalidNetrc = errors.New("Invalid netrc")

// Netrc file
type Netrc struct {
	Path string

	file     *ast.File
	machines map[*ast.Machine]*Machine
	macros   map[*ast.Macro]*Macro
}

// Machine is a machine or default entry.
type Machine struct {
	// Name is the machine name, or "default" for the default entry. It
	// reflects the file when the Machine is looked up; changing it does not
	// change the file.
	Name string
	// IsDefault is true for the default entry.
	IsDefault bool

	node *ast.Machine
}

// Machines is a list of machine entries.
type Machines []*Machine

// Macro is a macdef entry. Name and Body reflect the file when the Macro is
// looked up; changing them does not change the file.
type Macro struct {
	Name string
	// Body is the macro's text: every line after the macdef line up to the
	// empty line that ends it. Each line keeps its line ending.
	Body string

	node *ast.Macro
}

// New creates and returns a new empty Netrc for writing to.
func New(p string) *Netrc {
	return &Netrc{Path: p, file: &ast.File{}}
}

// Parse the netrc file at the given path. Files ending in .gpg are decrypted
// with gpg.
func Parse(path string) (*Netrc, error) {
	data, err := read(path)
	if err != nil {
		return nil, err
	}
	n, err := ParseString(string(data))
	if err != nil {
		return nil, err
	}
	n.Path = path
	return n, nil
}

// ParseString behaves just like Parse, but can be used to parse netrc data
// without loading it from a file.
func ParseString(contents string) (*Netrc, error) {
	f, err := ast.Parse(contents)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidNetrc, err)
	}
	return FromAST(f), nil
}

// FromAST wraps a syntax tree.
func FromAST(f *ast.File) *Netrc {
	return &Netrc{file: f}
}

// AST returns the file's syntax tree. Changes to it are reflected by every
// other method.
func (n *Netrc) AST() *ast.File {
	return n.file
}

func (n *Netrc) machine(node *ast.Machine) *Machine {
	if n.machines == nil {
		n.machines = map[*ast.Machine]*Machine{}
	}
	m, ok := n.machines[node]
	if !ok {
		m = &Machine{node: node}
		n.machines[node] = m
	}
	m.Name = node.NameText()
	m.IsDefault = node.IsDefault()
	return m
}

func (n *Netrc) macro(node *ast.Macro) *Macro {
	if n.macros == nil {
		n.macros = map[*ast.Macro]*Macro{}
	}
	m, ok := n.macros[node]
	if !ok {
		m = &Macro{node: node}
		n.macros[node] = m
	}
	m.Name = node.NameText()
	m.Body = node.Body()
	return m
}

// Machines returns the machine entries, including the default entry, in file
// order.
func (n *Netrc) Machines() Machines {
	nodes := n.file.Machines()
	out := make(Machines, 0, len(nodes))
	for _, node := range nodes {
		out = append(out, n.machine(node))
	}
	return out
}

// Machine returns the first machine whose name matches, ignoring case as
// hostnames do. The default entry is returned for the name "default". It
// returns nil when nothing matches.
func (n *Netrc) Machine(name string) *Machine {
	if node := n.file.Machine(name); node != nil {
		return n.machine(node)
	}
	return nil
}

// MachineOrDefault returns the machine matching name, or the default entry
// when no machine matches, the way netrc clients look up credentials. It
// returns nil when neither exists.
func (n *Netrc) MachineOrDefault(name string) *Machine {
	for _, node := range n.file.Machines() {
		if !node.IsDefault() && strings.EqualFold(node.NameText(), name) {
			return n.machine(node)
		}
	}
	if node := n.file.Default(); node != nil {
		return n.machine(node)
	}
	return nil
}

// AddMachine adds a machine with a login and password. When the machine
// already exists, its login and password are updated in place and the rest of
// the entry is kept.
func (n *Netrc) AddMachine(name, login, password string) {
	node := n.file.Machine(name)
	if node == nil {
		node = n.file.AddMachine(name)
	}
	node.Set("login", login)
	node.Set("password", password)
}

// RemoveMachine removes every machine whose name matches, ignoring case.
func (n *Netrc) RemoveMachine(name string) {
	for _, node := range n.file.Machines() {
		if strings.EqualFold(node.NameText(), name) {
			n.file.Remove(node)
			delete(n.machines, node)
		}
	}
}

// Macros returns the macdef entries in file order.
func (n *Netrc) Macros() []*Macro {
	var out []*Macro
	for _, node := range n.file.Macros() {
		out = append(out, n.macro(node))
	}
	return out
}

// Macro returns the first macro with the given name, or nil. Macro names are
// case-sensitive.
func (n *Netrc) Macro(name string) *Macro {
	if node := n.file.Macro(name); node != nil {
		return n.macro(node)
	}
	return nil
}

// SetMacro defines a macro, replacing the body of an existing macro with the
// same name or adding a new one at the end of the file. A missing final
// newline is added to the body. The name must be a single word, and the body
// cannot contain an empty line, since an empty line ends a macro.
func (n *Netrc) SetMacro(name, body string) error {
	if node := n.file.Macro(name); node != nil {
		if err := node.SetBody(body); err != nil {
			return err
		}
		n.macro(node)
		return nil
	}
	_, err := n.file.AddMacro(name, body)
	return err
}

// RemoveMacro removes every macro with the given name.
func (n *Netrc) RemoveMacro(name string) {
	for _, node := range n.file.Macros() {
		if node.NameText() == name {
			n.file.Remove(node)
			delete(n.macros, node)
		}
	}
}

// Format rewrites the file's layout: one property per line with consistent
// indentation and a blank line between entries. See ast.Format.
func (n *Netrc) Format() {
	ast.Format(n.file)
}

// Render out the netrc file to a string
func (n *Netrc) Render() string {
	return n.file.String()
}

// Node returns the entry's syntax tree node.
func (m *Machine) Node() *ast.Machine {
	return m.node
}

// Get returns the value of a property (login, password or account). Keys
// match case-insensitively. When a key appears more than once, the first
// occurrence wins. It returns "" when the property is missing.
func (m *Machine) Get(name string) string {
	p := m.node.Property(name)
	if p == nil || p.Value == nil {
		return ""
	}
	return p.Value.Text()
}

// Set sets the value of a property. An existing key is updated in place,
// otherwise the key is added at the end of the entry using the indentation
// the entry already uses. Values are quoted when they need to be. Only login,
// password and account are read back by Get.
func (m *Machine) Set(name, value string) {
	m.node.Set(name, value)
}

// Unset removes a property from the entry.
func (m *Machine) Unset(name string) {
	m.node.Unset(name)
}

// Node returns the macro's syntax tree node.
func (m *Macro) Node() *ast.Macro {
	return m.node
}
