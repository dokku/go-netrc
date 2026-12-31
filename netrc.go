package netrc

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"io/ioutil"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// ErrInvalidNetrc means there was an error parsing the netrc file
var ErrInvalidNetrc = errors.New("Invalid netrc")

// Netrc file
type Netrc struct {
	Path     string
	machines Machines
	tokens   []string
}

// Machine from the netrc file
type Machine struct {
	Name      string
	IsDefault bool
	tokens    []string
}
type Machines []*Machine

// New creates and returns a new empty Netrc for writing to.
func New(p string) *Netrc {
	return &Netrc{machines: make(Machines, 0, 20), Path: p}
}

// Parse the netrc file at the given path
// It returns a Netrc instance
func Parse(path string) (*Netrc, error) {
	file, err := read(path)
	if err != nil {
		return nil, err
	}
	netrc, err := parse(lex(file))
	if err != nil {
		return nil, err
	}
	netrc.Path = path
	return netrc, nil
}

// ParseString behaves just like Parse, but can be used to parse netrc data
// without loading it from a file.
func ParseString(contents string) (*Netrc, error) {
	r := strings.NewReader(contents)
	netrc, err := parse(lex(r))
	if err != nil {
		return nil, err
	}
	return netrc, nil
}

// Machine gets a machine by name
func (n *Netrc) Machines() Machines {
	return n.machines
}


// Machine gets a machine by name
func (n *Netrc) Machine(name string) *Machine {
	for _, m := range n.machines {
		if m.Name == name {
			return m
		}
	}
	return nil
}

// AddMachine adds a machine
func (n *Netrc) AddMachine(name, login, password string) {
	machine := n.Machine(name)
	if machine == nil {
		n.ensureTrailingNewline()
		machine = &Machine{}
		n.machines = append(n.machines, machine)
	}
	machine.Name = name
	machine.tokens = []string{"machine", " ", quoteIfNeeded(name), "\n"}
	machine.Set("login", login)
	machine.Set("password", password)
}

// ensureTrailingNewline guarantees the most recent token ends with "\n"
// so that a newly appended machine starts on its own line.
func (n *Netrc) ensureTrailingNewline() {
	tokens := &n.tokens
	if len(n.machines) > 0 {
		tokens = &n.machines[len(n.machines)-1].tokens
	}
	if len(*tokens) == 0 {
		return
	}
	last := (*tokens)[len(*tokens)-1]
	if !strings.HasSuffix(last, "\n") {
		*tokens = append(*tokens, "\n")
	}
}

// RemoveMachine remove a machine
func (n *Netrc) RemoveMachine(name string) {
	for i, machine := range n.machines {
		if machine.Name == name {
			n.machines = append(n.machines[:i], n.machines[i+1:]...)
			// continue removing but start over since the indexes changed
			n.RemoveMachine(name)
			return
		}
	}
}

// Render out the netrc file to a string
func (n *Netrc) Render() string {
	var b bytes.Buffer
	for _, token := range n.tokens {
		b.WriteString(token)
	}
	for _, machine := range n.machines {
		for _, token := range machine.tokens {
			b.WriteString(token)
		}
	}
	return b.String()
}

// Save the file to disk
func (n *Netrc) Save() error {
	body := []byte(n.Render())
	if filepath.Ext(n.Path) == ".gpg" {
		cmd := exec.Command("gpg", "-a", "--batch", "--default-recipient-self", "-e")
		stdin, err := cmd.StdinPipe()
		if err != nil {
			return err
		}
		stdin.Write(body)
		stdin.Close()
		cmd.Stderr = os.Stderr
		body, err = cmd.Output()
		if err != nil {
			return err
		}
	}
	return ioutil.WriteFile(n.Path, body, 0600)
}

func read(path string) (io.Reader, error) {
	if filepath.Ext(path) == ".gpg" {
		cmd := exec.Command("gpg", "--batch", "--quiet", "--decrypt", path)
		cmd.Stderr = os.Stderr
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		err = cmd.Start()
		if err != nil {
			return nil, err
		}
		return stdout, nil
	}
	return os.Open(path)
}

func lex(file io.Reader) []string {
	commentRe := regexp.MustCompile("(^#|\\s+#)")
	scanner := bufio.NewScanner(file)
	scanner.Split(func(data []byte, eof bool) (int, []byte, error) {
		var loc []int
		if eof && len(data) == 0 {
			return 0, nil, nil
		}
		if data[0] == '"' {
			for i := 1; i < len(data); i++ {
				if data[i] == '\\' && i+1 < len(data) {
					i++
					continue
				}
				if data[i] == '"' {
					return i + 1, data[:i+1], nil
				}
			}
			if eof {
				return len(data), data, nil
			}
			return 0, nil, nil
		}
		inWhitespace := unicode.IsSpace(rune(data[0]))
		for i, c := range data {
			if c == '#' {
				// line might have a comment
				// but if our regexp returns nil, keep going
				loc = commentRe.FindIndex(data)
				if loc != nil && loc[0] == 0 {
					// currently in a comment
					i = bytes.IndexByte(data, '\n')
					if i == -1 {
						// no newline at end
						if !eof {
							return 0, nil, nil
						}
						i = len(data)
					}
					for i < len(data) {
						if !unicode.IsSpace(rune(data[i])) {
							break
						}
						i++
					}
					return i, data[0:i], nil
				}
			}
			if unicode.IsSpace(rune(c)) != inWhitespace {
				return i, data[0:i], nil
			}
		}
		if eof {
			return len(data), data, nil
		}
		return 0, nil, nil
	})
	tokens := make([]string, 0, 100)
	for scanner.Scan() {
		tokens = append(tokens, scanner.Text())
	}
	return tokens
}

func parse(tokens []string) (*Netrc, error) {
	n := &Netrc{}
	n.machines = make(Machines, 0, 20)
	var machine *Machine
	for i, token := range tokens {
		// group tokens into machines
		if token == "machine" || token == "default" {
			// start new group
			machine = &Machine{}
			n.machines = append(n.machines, machine)
			if token == "default" {
				machine.IsDefault = true
				machine.Name = "default"
			} else {
				machine.Name = unquote(tokens[i+2])
			}
		}
		if machine == nil {
			n.tokens = append(n.tokens, token)
		} else {
			machine.tokens = append(machine.tokens, token)
		}
	}
	return n, nil
}

// Get a property from a machine
func (m *Machine) Get(name string) string {
	if k := m.findKey(name); k != -1 {
		if v := m.findValueAfter(k); v != -1 {
			return unquote(m.tokens[v])
		}
	}
	return ""
}

// unquote decodes a possibly-quoted netrc value. A quoted value is wrapped in
// double quotes and may contain the escapes \", \\, \n, \r, \t. For any other
// \x sequence the backslash is preserved literally so hand-edited values like
// "\q" round-trip as \q rather than being silently corrupted to q. A bare
// value is returned unchanged.
func unquote(value string) string {
	if len(value) < 2 || value[0] != '"' || value[len(value)-1] != '"' {
		return value
	}
	inner := value[1 : len(value)-1]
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
		case '"', '\\':
			b.WriteByte(inner[i])
		default:
			b.WriteByte('\\')
			b.WriteByte(inner[i])
		}
	}
	return b.String()
}

// Set a property on the machine
func (m *Machine) Set(name, value string) {
	encoded := quoteIfNeeded(value)
	if k := m.findKey(name); k != -1 {
		if v := m.findValueAfter(k); v != -1 {
			m.tokens[v] = encoded
			return
		}
	}
	indent := detectIndent(m.tokens)
	separator := "\n" + indent
	if n := len(m.tokens); n > 0 {
		last := m.tokens[n-1]
		if !strings.HasSuffix(last, separator) {
			if strings.HasSuffix(last, "\n") {
				m.tokens[n-1] = last + indent
			} else {
				m.tokens = append(m.tokens, separator)
			}
		}
	}
	m.tokens = append(m.tokens, name, " ", encoded, "\n")
}

// detectIndent returns the indent string used after newlines in the given
// tokens. It looks for the substring after the last "\n" in any token; if
// that substring is non-empty and entirely whitespace, it's treated as the
// file's indent style. Falls back to two spaces when nothing is detected.
func detectIndent(tokens []string) string {
	for _, tok := range tokens {
		idx := strings.LastIndex(tok, "\n")
		if idx < 0 || idx == len(tok)-1 {
			continue
		}
		candidate := tok[idx+1:]
		allWhitespace := true
		for _, r := range candidate {
			if !unicode.IsSpace(r) {
				allWhitespace = false
				break
			}
		}
		if allWhitespace {
			return candidate
		}
	}
	return "  "
}

// isWhitespaceOrComment reports whether a token contributes only formatting,
// either pure whitespace or a lexer-produced comment. Lexer comment tokens
// always have leading whitespace (trailing comment) or contain a newline
// (leading comment terminated by newline). Programmatic value tokens whose
// first rune is '#' (e.g. a password set to "#secret") have neither, so they
// are not classified as comments.
func isWhitespaceOrComment(s string) bool {
	if s == "" {
		return true
	}
	hashIdx := strings.IndexByte(s, '#')
	if hashIdx == -1 {
		for _, r := range s {
			if !unicode.IsSpace(r) {
				return false
			}
		}
		return true
	}
	for _, r := range s[:hashIdx] {
		if !unicode.IsSpace(r) {
			return false
		}
	}
	if hashIdx > 0 {
		return true
	}
	return strings.ContainsRune(s, '\n')
}

// findKey returns the index in m.tokens of the property key matching name,
// or -1 if not present. It skips the machine declaration ("machine <name>"
// or "default") and any whitespace-or-comment tokens that may appear
// between properties.
func (m *Machine) findKey(name string) int {
	skip := 2
	if m.IsDefault {
		skip = 1
	}
	start := len(m.tokens)
	seen := 0
	for i, t := range m.tokens {
		if isWhitespaceOrComment(t) {
			continue
		}
		seen++
		if seen == skip {
			start = i + 1
			break
		}
	}
	expectKey := true
	for i := start; i < len(m.tokens); i++ {
		if isWhitespaceOrComment(m.tokens[i]) {
			continue
		}
		if expectKey && m.tokens[i] == name {
			return i
		}
		expectKey = !expectKey
	}
	return -1
}

// findValueAfter returns the index of the value token that follows the key
// at index k, skipping whitespace-or-comment tokens, or -1 if none.
func (m *Machine) findValueAfter(k int) int {
	for j := k + 1; j < len(m.tokens); j++ {
		if !isWhitespaceOrComment(m.tokens[j]) {
			return j
		}
	}
	return -1
}

// quoteIfNeeded returns value as a netrc token. Values containing whitespace,
// double quotes, or backslashes are wrapped in double quotes and escaped using
// curl-compatible escapes (\", \\, \n, \r, \t). Other values pass through
// unchanged so files with simple credentials round-trip byte-for-byte.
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
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case ' ', '\t', '\n', '\r', '"', '\\':
			return true
		}
	}
	return false
}
