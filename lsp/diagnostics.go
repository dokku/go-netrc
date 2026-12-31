package lsp

import (
	"fmt"
	"sort"
	"strings"

	"github.com/dokku/go-netrc/ast"
)

const source = "netrc"

// Diagnostic codes.
const (
	codeSyntax            = "syntax"
	codeUnterminatedQuote = "unterminated-quote"
	codeStrayProperty     = "stray-property"
	codeUnknownToken      = "unknown-token"
	codeDuplicateMachine  = "duplicate-machine"
	codeDuplicateDefault  = "duplicate-default"
	codeMachineAfterDflt  = "machine-after-default"
	codeDuplicateProperty = "duplicate-property"
	codeMissingValue      = "missing-value"
	codeKeywordValue      = "keyword-value"
	codeMacroWithoutName  = "macro-without-name"
	codeDuplicateMacro    = "duplicate-macro"
	codeUnterminatedMacro = "unterminated-macro"
)

// finding is a diagnostic and the quick fixes for it.
type finding struct {
	diag  Diagnostic
	fixes []fix
}

type fix struct {
	title     string
	edits     []TextEdit
	preferred bool
	// safe fixes only add text, so source.fixAll applies them.
	safe bool
}

// Diagnostics returns the problems in netrc source.
func Diagnostics(text string) []Diagnostic {
	return newDocument("", 0, text).diagnostics()
}

func (d *document) diagnostics() []Diagnostic {
	out := []Diagnostic{}
	for _, f := range d.analyze() {
		out = append(out, f.diag)
	}
	return out
}

func (d *document) analyze() []finding {
	if d.findings != nil {
		return d.findings
	}
	out := []finding{}
	add := func(code string, severity, start, end int, fixes []fix, format string, args ...any) *Diagnostic {
		out = append(out, finding{
			diag: Diagnostic{
				Range:    d.index.rangeOf(start, end),
				Severity: severity,
				Code:     code,
				Source:   source,
				Message:  fmt.Sprintf(format, args...),
			},
			fixes: fixes,
		})
		return &out[len(out)-1].diag
	}
	related := func(diag *Diagnostic, n ast.Node, msg string) {
		diag.RelatedInformation = append(diag.RelatedInformation, DiagnosticRelatedInformation{
			Location: Location{URI: d.uri, Range: d.span(n)},
			Message:  msg,
		})
	}
	unnecessary := func(diag *Diagnostic) { diag.Tags = append(diag.Tags, tagUnnecessary) }
	line := func(n ast.Node) int { return d.index.position(n.Pos()).Line + 1 }

	for _, e := range d.errs {
		// The position is in the range; drop the "line N: " prefix.
		msg := e.Msg
		if i := strings.Index(msg, ": "); i != -1 && strings.HasPrefix(msg, "line ") {
			msg = msg[i+2:]
		}
		code := codeSyntax
		var fixes []fix
		if msg == "unterminated quoted string" {
			code = codeUnterminatedQuote
			at := d.lineEnd(e.Offset)
			fixes = append(fixes, fix{
				title:     "Close the quoted string at the end of the line",
				edits:     []TextEdit{d.replace(at, at, `"`)},
				preferred: true,
				safe:      true,
			})
		}
		add(code, SeverityError, e.Offset, e.End, fixes, "%s", msg)
	}

	checkStray := func(nodes []ast.Node, where string) {
		for _, n := range nodes {
			switch n := n.(type) {
			case *ast.Property:
				diag := add(codeStrayProperty, SeverityWarning, n.Pos(), n.End(), []fix{{
					title: "Remove " + n.Key.Name(),
					edits: []TextEdit{d.deletion(n.Pos(), n.End())},
				}}, "%s %s is not part of a machine entry and is ignored", n.Key.Name(), where)
				unnecessary(diag)
			case *ast.Trivia:
				if n.Kind == ast.Junk {
					d.junk(n, add, unnecessary)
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
					diag := add(codeDuplicateDefault, SeverityWarning, e.Keyword.Pos(), e.Keyword.End(), []fix{{
						title: "Remove the duplicate default entry",
						edits: []TextEdit{d.deletion(entryStart(e), e.End())},
					}}, "there is already a default entry on line %d; netrc readers use the first one", line(firstDefault))
					related(diag, firstDefault.Keyword, "the default entry in use")
					unnecessary(diag)
				} else {
					firstDefault = e
				}
			} else if e.Name != nil {
				key := strings.ToLower(e.Name.Text())
				if prev, ok := machines[key]; ok {
					diag := add(codeDuplicateMachine, SeverityWarning, e.Name.Pos(), e.Name.End(), []fix{{
						title: "Remove the duplicate entry for " + e.Name.Text(),
						edits: []TextEdit{d.deletion(entryStart(e), e.End())},
					}}, "machine %s is already defined on line %d; netrc readers use the first entry", e.Name.Text(), line(prev))
					related(diag, prev.Name, "the entry in use")
					unnecessary(diag)
				} else {
					machines[key] = e
				}
				if firstDefault != nil {
					diag := add(codeMachineAfterDflt, SeverityWarning, e.Keyword.Pos(), e.Keyword.End(), []fix{{
						title: "Move the default entry to the end of the file",
						edits: d.moveToEnd(firstDefault),
					}}, "machine entries should come before the default entry on line %d", line(firstDefault))
					related(diag, firstDefault.Keyword, "the default entry")
				}
			}
			d.checkProperties(e, add, related, unnecessary)
		case *ast.Macro:
			switch {
			case e.Name == nil:
				add(codeMacroWithoutName, SeverityWarning, e.Keyword.Pos(), e.Keyword.End(), nil, "macdef without a name")
			case macros[e.NameText()] != nil:
				prev := macros[e.NameText()]
				diag := add(codeDuplicateMacro, SeverityWarning, e.Name.Pos(), e.Name.End(), []fix{{
					title: "Remove the duplicate macro " + e.NameText(),
					edits: []TextEdit{d.deletion(entryStart(e), macroEnd(e))},
				}}, "macro %s is already defined on line %d; netrc readers use the first one", e.NameText(), line(prev))
				related(diag, prev.Name, "the macro in use")
				unnecessary(diag)
			default:
				macros[e.NameText()] = e
			}
			if !e.Terminated() && e.ContentOffset >= 0 {
				nl := d.file.Newline()
				text := nl
				if !strings.HasSuffix(e.Content, "\n") {
					text = nl + nl
				}
				end := e.ContentOffset + len(e.Content)
				add(codeUnterminatedMacro, SeverityInformation, e.Keyword.Pos(), end, []fix{{
					title:     "End the macro with an empty line",
					edits:     []TextEdit{d.replace(end, end, text)},
					preferred: true,
					safe:      true,
				}}, "macro body runs to the end of the file; end it with an empty line")
			}
			checkStray(e.Trailing, "after a macro")
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].diag.Range.Start, out[j].diag.Range.Start
		return a.Line < b.Line || (a.Line == b.Line && a.Character < b.Character)
	})
	d.findings = out
	return out
}

type addFunc func(code string, severity, start, end int, fixes []fix, format string, args ...any) *Diagnostic

func (d *document) junk(n *ast.Trivia, add addFunc, unnecessary func(*Diagnostic)) {
	diag := add(codeUnknownToken, SeverityWarning, n.Pos(), n.End(), []fix{
		{title: "Remove the unknown token", edits: []TextEdit{d.deletion(n.Pos(), n.End())}},
		{title: "Comment out the rest of the line", edits: []TextEdit{d.replace(n.Pos(), n.Pos(), "# ")}},
	}, "unknown token %q is ignored", n.Text)
	unnecessary(diag)
}

func (d *document) checkProperties(m *ast.Machine, add addFunc, related func(*Diagnostic, ast.Node, string), unnecessary func(*Diagnostic)) {
	seen := map[string]*ast.Property{}
	for _, n := range m.Body {
		switch n := n.(type) {
		case *ast.Trivia:
			if n.Kind == ast.Junk {
				d.junk(n, add, unnecessary)
			}
		case *ast.Property:
			key := n.Key.Name()
			if prev := seen[key]; prev != nil {
				diag := add(codeDuplicateProperty, SeverityWarning, n.Key.Pos(), n.Key.End(), []fix{{
					title: "Remove the duplicate " + key,
					edits: []TextEdit{d.deletion(n.Pos(), n.End())},
				}}, "duplicate %s; netrc readers use the first one", key)
				related(diag, prev, "the "+key+" in use")
				unnecessary(diag)
			} else {
				seen[key] = n
			}
			if n.Value == nil {
				add(codeMissingValue, SeverityWarning, n.Key.Pos(), n.Key.End(), []fix{{
					title: "Give " + key + " an empty value",
					edits: []TextEdit{d.replace(n.Key.End(), n.Key.End(), ` ""`)},
				}}, "%s has no value", key)
				continue
			}
			if kw := ast.KeywordOf(n.Value.Raw); kw != "" && !n.Value.Quoted() {
				add(codeKeywordValue, SeverityInformation, n.Value.Pos(), n.Value.End(), []fix{
					{
						title: fmt.Sprintf("Quote %q to show it is the %s", n.Value.Raw, key),
						edits: []TextEdit{d.replace(n.Value.Pos(), n.Value.End(), `"`+n.Value.Raw+`"`)},
					},
					{
						title: fmt.Sprintf("Give %s an empty value and keep %q as a keyword", key, n.Value.Raw),
						edits: []TextEdit{d.replace(n.Value.Pos(), n.Value.Pos(), `"" `)},
					},
				}, "the %s is the keyword %q; a value may be missing before it", key, n.Value.Raw)
			}
		}
	}
}

// Edit helpers

func (d *document) replace(start, end int, text string) TextEdit {
	return TextEdit{Range: d.index.rangeOf(start, end), NewText: text}
}

func isHSpace(c byte) bool { return c == ' ' || c == '\t' }

// deletion removes text[start:end]. When that leaves its line empty, the
// whole line goes; otherwise the blanks next to it go so no gap is left.
func (d *document) deletion(start, end int) TextEdit {
	t := d.text
	ls := start
	for ls > 0 && isHSpace(t[ls-1]) {
		ls--
	}
	atLineStart := ls == 0 || t[ls-1] == '\n'
	if end > start && t[end-1] == '\n' {
		if atLineStart {
			return d.replace(ls, end, "")
		}
		// Keep the line ending so the next line does not join this one.
		e := end - 1
		if e > start && t[e-1] == '\r' {
			e--
		}
		return d.replace(ls, e, "")
	}
	e := end
	for e < len(t) && (isHSpace(t[e]) || t[e] == '\r') {
		e++
	}
	lineDone := e == len(t) || t[e] == '\n'
	switch {
	case atLineStart && lineDone:
		if e < len(t) {
			e++
		}
		return d.replace(ls, e, "")
	case atLineStart:
		return d.replace(start, e, "")
	default:
		return d.replace(ls, end, "")
	}
}

// lineEnd returns the offset of the line ending after offset.
func (d *document) lineEnd(offset int) int {
	i := strings.IndexByte(d.text[offset:], '\n')
	if i == -1 {
		return len(d.text)
	}
	e := offset + i
	if e > offset && d.text[e-1] == '\r' {
		e--
	}
	return e
}

// entryStart is where an entry starts, including the comments above it.
func entryStart(e ast.Entry) int {
	var leading []ast.Node
	switch e := e.(type) {
	case *ast.Machine:
		leading = e.Leading
	case *ast.Macro:
		leading = e.Leading
	}
	for _, n := range leading {
		if t, ok := n.(*ast.Trivia); ok && t.Kind == ast.Comment && t.Offset >= 0 {
			return t.Offset
		}
	}
	return e.Pos()
}

// contentEnd is where a machine's last token ends, before trailing blanks.
func contentEnd(m *ast.Machine) int {
	end := m.Keyword.End()
	if m.Name != nil {
		end = m.Name.End()
	}
	for _, n := range m.Body {
		if t, ok := n.(*ast.Trivia); ok && t.Kind == ast.Whitespace {
			continue
		}
		end = max(end, n.End())
	}
	return end
}

// macroEnd is where a macro ends, including its terminating empty line but
// not the stray tokens after it.
func macroEnd(m *ast.Macro) int {
	if m.ContentOffset >= 0 {
		return m.ContentOffset + len(m.Content)
	}
	end := m.Keyword.End()
	if m.Name != nil {
		end = m.Name.End()
	}
	return end
}

// macroTextEnd is where the last line of a macro body ends, or the end of
// the macdef line for an empty body.
func macroTextEnd(m *ast.Macro) int {
	end := m.Keyword.End()
	if m.Name != nil {
		end = m.Name.End()
	}
	if m.ContentOffset >= 0 {
		if start, stop := m.BodyRange(); stop > start {
			body := strings.TrimRight(m.Content[start:stop], "\r\n")
			end = m.ContentOffset + start + len(body)
		}
	}
	return end
}

// appendEdit inserts text at the end of the file so that it starts a line
// of its own, outside any unterminated macro.
func (d *document) appendEdit(text string) TextEdit {
	nl := d.file.Newline()
	prefix := ""
	if n := len(d.file.Entries); n > 0 {
		if m, ok := d.file.Entries[n-1].(*ast.Macro); ok && !m.Terminated() && len(m.Trailing) == 0 {
			prefix = nl
			if !strings.HasSuffix(d.text, "\n") {
				prefix = nl + nl
			}
		}
	}
	if prefix == "" && d.text != "" && !strings.HasSuffix(d.text, "\n") {
		prefix = nl
	}
	return d.replace(len(d.text), len(d.text), prefix+text)
}

// moveToEnd moves a machine entry to the end of the file.
func (d *document) moveToEnd(m *ast.Machine) []TextEdit {
	text := d.text[entryStart(m):contentEnd(m)] + d.file.Newline()
	return []TextEdit{d.deletion(entryStart(m), m.End()), d.appendEdit(text)}
}
