// Package netrc reads, edits and writes netrc files.
//
// Parsing follows the format described by GNU inetutils and implemented by
// curl, including curl's quoted strings and macdef blocks. Edits keep every
// byte of the file that they do not touch, so comments and formatting
// survive a Parse, Set and Save cycle.
package netrc

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// ErrInvalidNetrc means there was an error parsing the netrc file. Errors
// returned by Parse and ParseString for malformed input wrap it.
var ErrInvalidNetrc = errors.New("Invalid netrc")

// Netrc file
type Netrc struct {
	Path string

	// preamble holds the tokens before the first entry.
	preamble []token
	blocks   []block
}

// New creates and returns a new empty Netrc for writing to.
func New(p string) *Netrc {
	return &Netrc{Path: p}
}

// Parse the netrc file at the given path. Files ending in .gpg are decrypted
// with gpg.
func Parse(path string) (*Netrc, error) {
	data, err := read(path)
	if err != nil {
		return nil, err
	}
	n, err := parse(string(data))
	if err != nil {
		return nil, err
	}
	n.Path = path
	return n, nil
}

// ParseString behaves just like Parse, but can be used to parse netrc data
// without loading it from a file.
func ParseString(contents string) (*Netrc, error) {
	return parse(contents)
}

func parse(contents string) (*Netrc, error) {
	tokens, err := lex(contents)
	if err != nil {
		return nil, err
	}
	n := &Netrc{}
	var current block
	for _, t := range tokens {
		if t.kind == tokKeyword {
			switch keywordOf(t.text) {
			case "machine":
				current = &Machine{}
				n.blocks = append(n.blocks, current)
			case "default":
				current = &Machine{Name: "default", IsDefault: true}
				n.blocks = append(n.blocks, current)
			case "macdef":
				current = &Macro{}
				n.blocks = append(n.blocks, current)
			}
		}
		if current == nil {
			n.preamble = append(n.preamble, t)
		} else {
			list := current.tokenList()
			*list = append(*list, t)
		}
	}

	// Comment lines above an entry belong to that entry, not to the one
	// before it.
	for i := 1; i < len(n.blocks); i++ {
		prev := n.blocks[i-1].tokenList()
		keep, move := splitTrailingComments(*prev)
		if len(move) > 0 {
			*prev = keep
			next := n.blocks[i].tokenList()
			*next = append(move, *next...)
		}
	}

	nl := n.newline()
	for _, b := range n.blocks {
		switch b := b.(type) {
		case *Machine:
			b.nl = nl
			if !b.IsDefault {
				for _, t := range b.tokens {
					if t.kind == tokName {
						b.Name = unquote(t.text)
						break
					}
				}
			}
		case *Macro:
			for _, t := range b.tokens {
				switch t.kind {
				case tokName:
					b.Name = t.text
				case tokMacroBody:
					b.Body = macroBody(t.text)
				}
			}
		}
	}
	return n, nil
}

// splitTrailingComments splits off the comment lines, and the lines after
// them, at the end of an entry. A comment on the same line as the entry's last
// value stays with the entry.
func splitTrailingComments(tokens []token) ([]token, []token) {
	r := len(tokens)
	for r > 0 && (tokens[r-1].kind == tokWhitespace || tokens[r-1].kind == tokComment) {
		r--
	}
	seenNewline := false
	for j := r; j < len(tokens); j++ {
		t := tokens[j]
		if t.kind == tokWhitespace && strings.Contains(t.text, "\n") {
			seenNewline = true
			continue
		}
		if t.kind != tokComment || !seenNewline {
			continue
		}
		// tokens[j-1] is whitespace ending the previous line; split it after
		// its last newline so the comment's indentation moves with it.
		ws := tokens[j-1].text
		cut := strings.LastIndexByte(ws, '\n') + 1
		keep := append([]token{}, tokens[:j-1]...)
		keep = append(keep, token{tokWhitespace, ws[:cut]})
		var move []token
		if cut < len(ws) {
			move = append(move, token{tokWhitespace, ws[cut:]})
		}
		move = append(move, tokens[j:]...)
		return keep, move
	}
	return tokens, nil
}

// Machines returns the machine entries, including the default entry, in file
// order.
func (n *Netrc) Machines() Machines {
	machines := make(Machines, 0, len(n.blocks))
	for _, b := range n.blocks {
		if m, ok := b.(*Machine); ok {
			machines = append(machines, m)
		}
	}
	return machines
}

// Machine returns the first machine whose name matches, ignoring case as
// hostnames do. The default entry is returned for the name "default". It
// returns nil when nothing matches.
func (n *Netrc) Machine(name string) *Machine {
	for _, b := range n.blocks {
		if m, ok := b.(*Machine); ok && strings.EqualFold(m.Name, name) {
			return m
		}
	}
	return nil
}

// MachineOrDefault returns the machine matching name, or the default entry
// when no machine matches, the way netrc clients look up credentials. It
// returns nil when neither exists.
func (n *Netrc) MachineOrDefault(name string) *Machine {
	var fallback *Machine
	for _, b := range n.blocks {
		m, ok := b.(*Machine)
		if !ok {
			continue
		}
		if m.IsDefault {
			if fallback == nil {
				fallback = m
			}
			continue
		}
		if strings.EqualFold(m.Name, name) {
			return m
		}
	}
	return fallback
}

// AddMachine adds a machine with a login and password. When the machine
// already exists, its login and password are updated in place and the rest of
// the entry is kept.
func (n *Netrc) AddMachine(name, login, password string) {
	if m := n.Machine(name); m != nil {
		m.Set("login", login)
		m.Set("password", password)
		return
	}
	n.sealEnd()
	nl := n.newline()
	m := &Machine{
		Name: name,
		nl:   nl,
		tokens: []token{
			{tokKeyword, "machine"},
			{tokWhitespace, " "},
			{tokName, quoteIfNeeded(name)},
			{tokWhitespace, nl},
		},
	}
	n.blocks = append(n.blocks, m)
	m.Set("login", login)
	m.Set("password", password)
}

// RemoveMachine removes every machine whose name matches, ignoring case.
func (n *Netrc) RemoveMachine(name string) {
	kept := n.blocks[:0]
	for _, b := range n.blocks {
		if m, ok := b.(*Machine); ok && strings.EqualFold(m.Name, name) {
			continue
		}
		kept = append(kept, b)
	}
	n.blocks = kept
}

// Macros returns the macdef entries in file order.
func (n *Netrc) Macros() []*Macro {
	var macros []*Macro
	for _, b := range n.blocks {
		if m, ok := b.(*Macro); ok {
			macros = append(macros, m)
		}
	}
	return macros
}

// Macro returns the first macro with the given name, or nil. Macro names are
// case-sensitive.
func (n *Netrc) Macro(name string) *Macro {
	for _, b := range n.blocks {
		if m, ok := b.(*Macro); ok && m.Name == name {
			return m
		}
	}
	return nil
}

var emptyLineRe = regexp.MustCompile(`^\r*\n|\n\r*\n`)

// SetMacro defines a macro, replacing the body of an existing macro with the
// same name or adding a new one at the end of the file. A missing final
// newline is added to the body. The name must be a single word, and the body
// cannot contain an empty line, since an empty line ends a macro.
func (n *Netrc) SetMacro(name, body string) error {
	if name == "" || strings.ContainsAny(name, " \t\r\n") {
		return fmt.Errorf("invalid macro name %q: must be a single word", name)
	}
	if body != "" && !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	if emptyLineRe.MatchString(body) {
		return fmt.Errorf("invalid body for macro %q: an empty line would end the macro early", name)
	}

	nl := n.newline()
	raw := nl + body + nl
	if m := n.Macro(name); m != nil {
		for i, t := range m.tokens {
			if t.kind == tokMacroBody {
				m.tokens[i].text = raw
			}
		}
		m.Body = body
		return nil
	}

	n.sealEnd()
	n.blocks = append(n.blocks, &Macro{
		Name: name,
		Body: body,
		tokens: []token{
			{tokKeyword, "macdef"},
			{tokWhitespace, " "},
			{tokName, name},
			{tokMacroBody, raw},
		},
	})
	return nil
}

// RemoveMacro removes every macro with the given name.
func (n *Netrc) RemoveMacro(name string) {
	kept := n.blocks[:0]
	for _, b := range n.blocks {
		if m, ok := b.(*Macro); ok && m.Name == name {
			continue
		}
		kept = append(kept, b)
	}
	n.blocks = kept
}

// sealEnd makes sure text appended after the last entry starts on its own
// line and, after an unterminated macro, outside the macro's body.
func (n *Netrc) sealEnd() {
	list := &n.preamble
	if len(n.blocks) > 0 {
		list = n.blocks[len(n.blocks)-1].tokenList()
	}
	if len(*list) == 0 {
		return
	}
	nl := n.newline()

	// A login or password with no value would take the next token, so give
	// it an explicit empty value before anything is appended.
	k := len(*list) - 1
	for k >= 0 && (*list)[k].kind == tokWhitespace {
		k--
	}
	if k >= 0 && (*list)[k].kind == tokKeyword {
		if kw := keywordOf((*list)[k].text); kw == "login" || kw == "password" {
			rest := append([]token{{tokWhitespace, " "}, {tokValue, `""`}}, (*list)[k+1:]...)
			*list = append((*list)[:k+1], rest...)
		}
	}

	last := &(*list)[len(*list)-1]
	if last.kind == tokMacroBody {
		for !macroTerminated(last.text) {
			last.text += nl
		}
		return
	}
	if !strings.HasSuffix(last.text, "\n") {
		*list = append(*list, token{tokWhitespace, nl})
	}
}

// newline returns "\r\n" for files that use it, and "\n" otherwise.
func (n *Netrc) newline() string {
	check := func(tokens []token) bool {
		for _, t := range tokens {
			if (t.kind == tokWhitespace || t.kind == tokMacroBody) && strings.Contains(t.text, "\r\n") {
				return true
			}
		}
		return false
	}
	if check(n.preamble) {
		return "\r\n"
	}
	for _, b := range n.blocks {
		if check(*b.tokenList()) {
			return "\r\n"
		}
	}
	return "\n"
}

// Render out the netrc file to a string
func (n *Netrc) Render() string {
	var b strings.Builder
	for _, t := range n.preamble {
		b.WriteString(t.text)
	}
	for _, blk := range n.blocks {
		for _, t := range *blk.tokenList() {
			b.WriteString(t.text)
		}
	}
	return b.String()
}

// Save writes the file to disk with 0600 permissions, encrypting it with gpg
// when the path ends in .gpg. The file is replaced atomically, and a symlink
// at the path is followed rather than replaced.
func (n *Netrc) Save() error {
	body := []byte(n.Render())
	if filepath.Ext(n.Path) == ".gpg" {
		cmd := exec.Command("gpg", "-a", "--batch", "--default-recipient-self", "-e")
		cmd.Stdin = bytes.NewReader(body)
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("encrypting %s: %w", n.Path, err)
		}
		body = out
	}
	return writeFileAtomic(n.Path, body, 0600)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	target := path
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		target = resolved
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+".tmp-*")
	if err != nil {
		// The directory may not be writable even though the file is.
		return os.WriteFile(target, data, perm)
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, target); err != nil {
		return err
	}
	ok = true
	return nil
}

func read(path string) ([]byte, error) {
	if filepath.Ext(path) == ".gpg" {
		cmd := exec.Command("gpg", "--batch", "--quiet", "--decrypt", path)
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("decrypting %s: %w", path, err)
		}
		return out, nil
	}
	return os.ReadFile(path)
}
