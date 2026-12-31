package lsp

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/dokku/go-netrc/ast"
)

// document is an open file and its parsed form.
type document struct {
	uri     string
	version int
	text    string
	file    *ast.File
	errs    ast.ErrorList
	index   *lineIndex
}

func newDocument(uri string, version int, text string) *document {
	d := &document{uri: uri, version: version, text: text, index: newLineIndex(text)}
	f, err := ast.Parse(text)
	d.file = f
	var list ast.ErrorList
	if errors.As(err, &list) {
		d.errs = list
	}
	return d
}

func (d *document) span(n ast.Node) Range {
	return d.index.rangeOf(n.Pos(), n.End())
}

// Diagnostics

const source = "netrc"

// Diagnostics returns the problems in netrc source.
func Diagnostics(text string) []Diagnostic {
	return newDocument("", 0, text).diagnostics()
}

func (d *document) diagnostics() []Diagnostic {
	out := []Diagnostic{}
	add := func(severity, start, end int, format string, args ...any) {
		out = append(out, Diagnostic{
			Range:    d.index.rangeOf(start, end),
			Severity: severity,
			Source:   source,
			Message:  fmt.Sprintf(format, args...),
		})
	}

	for _, e := range d.errs {
		// The position is in the range; drop the "line N: " prefix.
		msg := e.Msg
		if i := strings.Index(msg, ": "); i != -1 && strings.HasPrefix(msg, "line ") {
			msg = msg[i+2:]
		}
		add(SeverityError, e.Offset, e.End, "%s", msg)
	}

	checkStray := func(nodes []ast.Node, where string) {
		for _, n := range nodes {
			switch n := n.(type) {
			case *ast.Property:
				add(SeverityWarning, n.Pos(), n.End(), "%s %s is not part of a machine entry and is ignored", n.Key.Name(), where)
			case *ast.Trivia:
				if n.Kind == ast.Junk {
					add(SeverityWarning, n.Pos(), n.End(), "unknown token %q is ignored", n.Text)
				}
			}
		}
	}
	checkStray(d.file.Header, "before the first entry")

	machines := map[string]*ast.Machine{}
	macros := map[string]*ast.Macro{}
	var firstDefault *ast.Machine
	for _, e := range d.file.Entries {
		switch e := e.(type) {
		case *ast.Machine:
			if e.IsDefault() {
				if firstDefault != nil {
					add(SeverityWarning, e.Keyword.Pos(), e.Keyword.End(), "there is already a default entry on line %d; netrc readers use the first one", d.index.position(firstDefault.Pos()).Line+1)
				} else {
					firstDefault = e
				}
			} else if e.Name != nil {
				key := strings.ToLower(e.Name.Text())
				if prev, ok := machines[key]; ok {
					add(SeverityWarning, e.Name.Pos(), e.Name.End(), "machine %s is already defined on line %d; netrc readers use the first entry", e.Name.Text(), d.index.position(prev.Pos()).Line+1)
				} else {
					machines[key] = e
				}
				if firstDefault != nil {
					add(SeverityWarning, e.Keyword.Pos(), e.Keyword.End(), "machine entries should come before the default entry on line %d", d.index.position(firstDefault.Pos()).Line+1)
				}
			}
			d.checkProperties(e, add)
		case *ast.Macro:
			switch {
			case e.Name == nil:
				add(SeverityWarning, e.Keyword.Pos(), e.Keyword.End(), "macdef without a name")
			case macros[e.NameText()] != nil:
				add(SeverityWarning, e.Name.Pos(), e.Name.End(), "macro %s is already defined on line %d; netrc readers use the first one", e.NameText(), d.index.position(macros[e.NameText()].Pos()).Line+1)
			default:
				macros[e.NameText()] = e
			}
			if !e.Terminated() && e.ContentOffset >= 0 {
				add(SeverityInformation, e.Keyword.Pos(), e.ContentOffset+len(e.Content), "macro body runs to the end of the file; end it with an empty line")
			}
			checkStray(e.Trailing, "after a macro")
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].Range.Start, out[j].Range.Start
		return a.Line < b.Line || (a.Line == b.Line && a.Character < b.Character)
	})
	return out
}

func (d *document) checkProperties(m *ast.Machine, add func(int, int, int, string, ...any)) {
	seen := map[string]bool{}
	for _, n := range m.Body {
		switch n := n.(type) {
		case *ast.Trivia:
			if n.Kind == ast.Junk {
				add(SeverityWarning, n.Pos(), n.End(), "unknown token %q is ignored", n.Text)
			}
		case *ast.Property:
			key := n.Key.Name()
			if seen[key] {
				add(SeverityWarning, n.Key.Pos(), n.Key.End(), "duplicate %s; netrc readers use the first one", key)
			}
			seen[key] = true
			if n.Value == nil {
				add(SeverityWarning, n.Key.Pos(), n.Key.End(), "%s has no value", key)
				continue
			}
			if kw := ast.KeywordOf(n.Value.Raw); kw != "" && !n.Value.Quoted() {
				add(SeverityInformation, n.Value.Pos(), n.Value.End(), "the %s is the keyword %q; a value may be missing before it", key, n.Value.Raw)
			}
		}
	}
}

// Completion

var keywordDocs = map[string]string{
	"machine":  "`machine <name>` starts an entry for a remote machine. Its properties follow until the next `machine`, `default` or `macdef`.",
	"default":  "`default` starts the entry used for any machine not listed. There should be only one, after every `machine` entry.",
	"login":    "`login <name>` is the user name for the entry.",
	"password": "`password <string>` is the password for the entry. Keep the file readable only by you (`chmod 600`).",
	"account":  "`account <string>` is an additional account password, sent by ftp's ACCT command.",
	"macdef":   "`macdef <name>` defines an ftp macro. Its body starts on the next line and ends at the first empty line. A macro named `init` runs after auto-login.",
}

func keywordItem(kw string) CompletionItem {
	return CompletionItem{
		Label:            kw,
		Kind:             completionKindKeyword,
		Documentation:    &markupContent{Kind: "markdown", Value: keywordDocs[kw]},
		InsertText:       kw,
		InsertTextFormat: insertFormatPlain,
	}
}

func (d *document) completion(offset int) []CompletionItem {
	c := ast.CursorAt(d.text, offset)
	if c.Context != ast.KeywordContext {
		return []CompletionItem{}
	}
	keywords := []string{"machine", "default", "macdef"}
	if c.InMachine {
		keywords = append([]string{"login", "password", "account"}, keywords...)
	}
	prefix := strings.ToLower(c.Prefix)
	replace := d.index.rangeOf(c.PrefixStart, offset)
	items := []CompletionItem{}
	for _, kw := range keywords {
		if !strings.HasPrefix(kw, prefix) {
			continue
		}
		item := keywordItem(kw)
		item.TextEdit = &TextEdit{Range: replace, NewText: kw}
		items = append(items, item)
	}
	if strings.HasPrefix("machine", prefix) {
		items = append(items, CompletionItem{
			Label:            "machine entry",
			Kind:             completionKindSnippet,
			Detail:           "machine with login and password",
			InsertTextFormat: insertFormatSnippet,
			TextEdit: &TextEdit{
				Range:   replace,
				NewText: "machine ${1:host}\n  login ${2:user}\n  password ${3:password}\n",
			},
		})
	}
	return items
}

// Hover

func (d *document) hover(offset int) *Hover {
	for _, e := range d.file.Entries {
		if e.Pos() < 0 || offset < e.Pos() || offset > e.End() {
			continue
		}
		switch e := e.(type) {
		case *ast.Machine:
			if within(e.Keyword, offset) {
				return d.markdown(e.Keyword, keywordDocs[e.Keyword.Name()]+"\n\n"+d.describeMachine(e))
			}
			if e.Name != nil && within(e.Name, offset) {
				return d.markdown(e.Name, d.describeMachine(e))
			}
			for _, p := range e.Properties() {
				if within(p.Key, offset) {
					return d.markdown(p.Key, keywordDocs[p.Key.Name()])
				}
				if p.Value != nil && within(p.Value, offset) {
					return d.markdown(p.Value, fmt.Sprintf("**%s** of %s\n\n```\n%s\n```", p.Key.Name(), machineLabel(e), p.Value.Text()))
				}
			}
		case *ast.Macro:
			if within(e.Keyword, offset) || (e.Name != nil && within(e.Name, offset)) {
				target := ast.Node(e.Keyword)
				if e.Name != nil && within(e.Name, offset) {
					target = e.Name
				}
				return d.markdown(target, fmt.Sprintf("**macro %s**\n\n```\n%s```\n\n%s", e.NameText(), e.Body(), keywordDocs["macdef"]))
			}
		}
	}
	return nil
}

func within(n ast.Node, offset int) bool {
	return n.Pos() >= 0 && offset >= n.Pos() && offset <= n.End()
}

func (d *document) markdown(n ast.Node, text string) *Hover {
	r := d.span(n)
	return &Hover{Contents: markupContent{Kind: "markdown", Value: text}, Range: &r}
}

func machineLabel(m *ast.Machine) string {
	if m.IsDefault() {
		return "the default entry"
	}
	return "machine " + m.NameText()
}

func (d *document) describeMachine(m *ast.Machine) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s**", machineLabel(m))
	props := m.Properties()
	if len(props) > 0 {
		b.WriteString("\n\n| property | value |\n| --- | --- |\n")
		for _, p := range props {
			v := "*(none)*"
			if p.Value != nil {
				v = "`" + strings.ReplaceAll(p.Value.Text(), "`", "\\`") + "`"
			}
			fmt.Fprintf(&b, "| %s | %s |\n", p.Key.Name(), v)
		}
	}
	return b.String()
}

// Document symbols

func (d *document) symbols() []DocumentSymbol {
	out := []DocumentSymbol{}
	for _, e := range d.file.Entries {
		switch e := e.(type) {
		case *ast.Machine:
			sel := d.span(e.Keyword)
			if e.Name != nil {
				sel = d.span(e.Name)
			}
			name := e.NameText()
			if name == "" {
				name = "(unnamed)"
			}
			end := e.Keyword.End()
			if e.Name != nil {
				end = e.Name.End()
			}
			for _, n := range e.Body {
				if t, ok := n.(*ast.Trivia); ok && t.Kind == ast.Whitespace {
					continue
				}
				end = max(end, n.End())
			}
			sym := DocumentSymbol{
				Name:           name,
				Detail:         e.Keyword.Name(),
				Kind:           symbolKindModule,
				Range:          d.index.rangeOf(e.Pos(), end),
				SelectionRange: sel,
			}
			for _, p := range e.Properties() {
				detail := ""
				if p.Value != nil {
					detail = p.Value.Text()
				}
				sym.Children = append(sym.Children, DocumentSymbol{
					Name:           p.Key.Name(),
					Detail:         detail,
					Kind:           symbolKindProperty,
					Range:          d.span(p),
					SelectionRange: d.span(p.Key),
				})
			}
			out = append(out, sym)
		case *ast.Macro:
			sel := d.span(e.Keyword)
			if e.Name != nil {
				sel = d.span(e.Name)
			}
			name := e.NameText()
			if name == "" {
				name = "(unnamed)"
			}
			end := e.Keyword.End()
			if e.Name != nil {
				end = e.Name.End()
			}
			if e.ContentOffset >= 0 {
				if start, stop := e.BodyRange(); stop > start {
					body := strings.TrimRight(e.Content[start:stop], "\r\n")
					end = e.ContentOffset + start + len(body)
				}
			}
			out = append(out, DocumentSymbol{
				Name:           name,
				Detail:         "macdef",
				Kind:           symbolKindFunction,
				Range:          d.index.rangeOf(e.Pos(), end),
				SelectionRange: sel,
			})
		}
	}
	return out
}

// Semantic tokens

// TokenTypes is the semantic token legend, in index order.
var TokenTypes = []string{"keyword", "namespace", "string", "comment", "function", "macro"}

const (
	tokenKeyword = iota
	tokenNamespace
	tokenString
	tokenComment
	tokenFunction
	tokenMacro
)

type span struct {
	start, end, kind int
}

func (d *document) semanticTokens() []uint32 {
	var spans []span
	addNode := func(n ast.Node, kind int) {
		if n != nil && n.Pos() >= 0 {
			spans = append(spans, span{n.Pos(), n.End(), kind})
		}
	}
	addTrivia := func(nodes []ast.Node) {
		for _, n := range nodes {
			switch n := n.(type) {
			case *ast.Trivia:
				if n.Kind == ast.Comment {
					addNode(n, tokenComment)
				}
			case *ast.Property:
				addNode(n.Key, tokenKeyword)
				if n.Value != nil {
					addNode(n.Value, tokenString)
				}
			}
		}
	}
	addTrivia(d.file.Header)
	for _, e := range d.file.Entries {
		switch e := e.(type) {
		case *ast.Machine:
			addTrivia(e.Leading)
			addNode(e.Keyword, tokenKeyword)
			if e.Name != nil {
				addNode(e.Name, tokenNamespace)
			}
			addTrivia(e.Body)
		case *ast.Macro:
			addTrivia(e.Leading)
			addNode(e.Keyword, tokenKeyword)
			if e.Name != nil {
				addNode(e.Name, tokenFunction)
			}
			if e.ContentOffset >= 0 {
				start, stop := e.BodyRange()
				if stop > start {
					spans = append(spans, span{e.ContentOffset + start, e.ContentOffset + stop, tokenMacro})
				}
			}
			addTrivia(e.Trailing)
		}
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })

	// Encode as relative (line, start, length, type, modifiers) groups, one
	// per line a span covers.
	var data []uint32
	prevLine, prevChar := 0, 0
	for _, s := range spans {
		for _, part := range d.splitLines(s.start, s.end) {
			startPos := d.index.position(part[0])
			endPos := d.index.position(part[1])
			length := endPos.Character - startPos.Character
			if length <= 0 {
				continue
			}
			deltaLine := startPos.Line - prevLine
			deltaChar := startPos.Character
			if deltaLine == 0 {
				deltaChar -= prevChar
			}
			data = append(data, uint32(deltaLine), uint32(deltaChar), uint32(length), uint32(s.kind), 0)
			prevLine, prevChar = startPos.Line, startPos.Character
		}
	}
	if data == nil {
		data = []uint32{}
	}
	return data
}

// splitLines breaks a byte span at line endings.
func (d *document) splitLines(start, end int) [][2]int {
	var parts [][2]int
	for start < end {
		nl := strings.IndexByte(d.text[start:end], '\n')
		if nl == -1 {
			parts = append(parts, [2]int{start, end})
			break
		}
		lineEnd := start + nl
		if lineEnd > start && d.text[lineEnd-1] == '\r' {
			lineEnd--
		}
		parts = append(parts, [2]int{start, lineEnd})
		start += nl + 1
	}
	return parts
}

// Formatting

// Format returns the formatted source, or false when it has syntax errors.
func Format(text string) (string, bool) {
	f, err := ast.Parse(text)
	if err != nil {
		return "", false
	}
	ast.Format(f)
	return f.String(), true
}

func (d *document) formatting() []TextEdit {
	formatted, ok := Format(d.text)
	if !ok || formatted == d.text {
		return []TextEdit{}
	}
	return []TextEdit{{
		Range:   Range{Start: Position{}, End: d.index.end()},
		NewText: formatted,
	}}
}
