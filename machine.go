package netrc

import "strings"

// block is a top-level entry of a netrc file: a machine, the default entry or
// a macro. Each block owns the source tokens from its keyword up to the next
// block, so removing a block removes exactly its own text.
type block interface {
	tokenList() *[]token
}

// Machine is a machine or default entry from the netrc file.
type Machine struct {
	// Name is the machine name, or "default" for the default entry. Changing
	// it does not change the file.
	Name string
	// IsDefault is true for the default entry.
	IsDefault bool

	tokens []token
	nl     string
}

// Machines is a list of machine entries.
type Machines []*Machine

func (m *Machine) tokenList() *[]token { return &m.tokens }

// Macro is a macdef entry from the netrc file. Name and Body reflect the file
// as parsed or as last written with SetMacro; changing them does not change
// the file.
type Macro struct {
	Name string
	// Body is the macro's text: every line after the macdef line up to the
	// empty line that ends it. Each line keeps its line ending.
	Body string

	tokens []token
}

func (m *Macro) tokenList() *[]token { return &m.tokens }

// Get returns the value of a property (login, password or account). Keys
// match case-insensitively. When a key appears more than once, the first
// occurrence wins. It returns "" when the property is missing.
func (m *Machine) Get(name string) string {
	k := m.findKey(name)
	if k == -1 {
		return ""
	}
	if v := m.valueAfter(k); v != -1 {
		return unquote(m.tokens[v].text)
	}
	return ""
}

// Set sets the value of a property. An existing key is updated in place,
// otherwise the key is added at the end of the entry using the indentation
// the entry already uses. Values are quoted when they need to be. Only login,
// password and account are read back by Get.
func (m *Machine) Set(name, value string) {
	encoded := quoteIfNeeded(value)
	if k := m.findKey(name); k != -1 {
		if v := m.valueAfter(k); v != -1 {
			m.tokens[v].text = encoded
			return
		}
		// The key has no value (for example at the end of the file).
		rest := append([]token{{tokWhitespace, " "}, {tokValue, encoded}}, m.tokens[k+1:]...)
		m.tokens = append(m.tokens[:k+1], rest...)
		return
	}

	nl := m.newline()
	indent := m.detectIndent()
	added := []token{{tokKeyword, name}, {tokWhitespace, " "}, {tokValue, encoded}}

	last := len(m.tokens) - 1
	if last >= 0 && m.tokens[last].kind == tokWhitespace && strings.Contains(m.tokens[last].text, "\n") {
		// Put the new line right after the entry's last line, ahead of any
		// blank lines that separate it from the next entry.
		ws := m.tokens[last].text
		cut := strings.IndexByte(ws, '\n') + 1
		head, tail := ws[:cut], ws[cut:]
		m.tokens = m.tokens[:last]
		m.tokens = append(m.tokens, token{tokWhitespace, head + indent})
		m.tokens = append(m.tokens, added...)
		m.tokens = append(m.tokens, token{tokWhitespace, nl + tail})
		return
	}
	m.tokens = append(m.tokens, token{tokWhitespace, nl + indent})
	m.tokens = append(m.tokens, added...)
	m.tokens = append(m.tokens, token{tokWhitespace, nl})
}

// findKey returns the index of the first property keyword matching name, or
// -1.
func (m *Machine) findKey(name string) int {
	for i, t := range m.tokens {
		if t.kind == tokKeyword && isPropertyKeyword(keywordOf(t.text)) && strings.EqualFold(t.text, name) {
			return i
		}
	}
	return -1
}

// valueAfter returns the index of the value belonging to the keyword at k, or
// -1 when the keyword has none.
func (m *Machine) valueAfter(k int) int {
	j := k + 1
	for j < len(m.tokens) && m.tokens[j].kind == tokWhitespace {
		j++
	}
	if j < len(m.tokens) && m.tokens[j].kind == tokValue {
		return j
	}
	return -1
}

// detectIndent returns the indentation of the entry's first property that
// starts a line. Entries whose properties sit at the start of the line get no
// indentation. When no property starts a line, it falls back to two spaces.
func (m *Machine) detectIndent() string {
	for i, t := range m.tokens {
		if i == 0 || t.kind != tokKeyword || !isPropertyKeyword(keywordOf(t.text)) {
			continue
		}
		prev := m.tokens[i-1]
		if prev.kind != tokWhitespace {
			continue
		}
		if nl := strings.LastIndexByte(prev.text, '\n'); nl != -1 {
			return prev.text[nl+1:]
		}
	}
	return "  "
}

func (m *Machine) newline() string {
	if m.nl != "" {
		return m.nl
	}
	return "\n"
}

// macroBody extracts the body text from a macro body token.
func macroBody(raw string) string {
	lineEnd := strings.IndexByte(raw, '\n')
	if lineEnd == -1 {
		return ""
	}
	start, _, found := findEmptyLine(raw, lineEnd)
	if !found {
		return raw[lineEnd+1:]
	}
	if start < lineEnd+1 {
		return ""
	}
	return raw[lineEnd+1 : start+1]
}

// macroTerminated reports whether a macro body token ends with the empty line
// that closes the macro.
func macroTerminated(raw string) bool {
	_, _, found := findEmptyLine(raw, 0)
	return found
}
