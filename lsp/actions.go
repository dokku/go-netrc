package lsp

import (
	"fmt"
	"strings"

	"github.com/dokku/go-netrc/ast"
)

// codeActions returns the quick fixes for the diagnostics in [start, end],
// the refactorings at that range and the fix-all source action, filtered by
// the kinds in only.
func (d *document) codeActions(start, end int, only []string) []CodeAction {
	wants := func(kind string) bool {
		if len(only) == 0 {
			// Source actions are only offered when asked for.
			return !strings.HasPrefix(kind, "source")
		}
		for _, o := range only {
			if kind == o || strings.HasPrefix(kind, o+".") {
				return true
			}
		}
		return false
	}
	edit := func(edits []TextEdit) *WorkspaceEdit {
		return &WorkspaceEdit{Changes: map[string][]TextEdit{d.uri: edits}}
	}

	out := []CodeAction{}
	if wants(kindQuickFix) {
		rs, re := d.index.position(start), d.index.position(end)
		for _, f := range d.analyze() {
			if !overlaps(f.diag.Range, Range{Start: rs, End: re}) {
				continue
			}
			for _, fx := range f.fixes {
				out = append(out, CodeAction{
					Title:       fx.title,
					Kind:        kindQuickFix,
					Diagnostics: []Diagnostic{f.diag},
					IsPreferred: fx.preferred,
					Edit:        edit(fx.edits),
				})
			}
		}
	}
	if wants(kindRefactor) {
		for _, a := range d.refactorings(start, end) {
			a.Kind = kindRefactor
			out = append(out, a)
		}
	}
	for _, kind := range []string{kindSourceFixAll, kindSourceFixAllLS} {
		if !wants(kind) || (kind == kindSourceFixAllLS && wants(kindSourceFixAll)) {
			continue
		}
		var edits []TextEdit
		var diags []Diagnostic
		for _, f := range d.analyze() {
			for _, fx := range f.fixes {
				if fx.safe {
					edits = append(edits, fx.edits...)
					diags = append(diags, f.diag)
				}
			}
		}
		if len(edits) > 0 {
			out = append(out, CodeAction{
				Title:       "Fix all safe netrc problems",
				Kind:        kindSourceFixAll,
				Diagnostics: diags,
				Edit:        edit(edits),
			})
		}
		break
	}
	return out
}

func before(a, b Position) bool {
	return a.Line < b.Line || (a.Line == b.Line && a.Character < b.Character)
}

// overlaps reports whether two ranges share a position, counting touching
// ends.
func overlaps(a, b Range) bool {
	return !before(a.End, b.Start) && !before(b.End, a.Start)
}

// refactorings returns rewrites for the entry or value in [start, end].
func (d *document) refactorings(start, end int) []CodeAction {
	var out []CodeAction
	add := func(title string, edits ...TextEdit) {
		out = append(out, CodeAction{Title: title, Edit: &WorkspaceEdit{Changes: map[string][]TextEdit{d.uri: edits}}})
	}

	// Quote or unquote the value or machine name at the cursor.
	if t := d.locate(start); (t.kind == targetValue || t.kind == targetMachineName) && t.node.End() >= end {
		v := t.node.(*ast.Value)
		text := v.Text()
		switch {
		case v.Quoted() && !ast.NeedsQuoting(text) && ast.KeywordOf(text) == "":
			add("Remove the quotes", d.replace(v.Pos(), v.End(), text))
		case !v.Quoted():
			quoted := `"` + text + `"`
			if ast.NeedsQuoting(text) {
				quoted = ast.Quote(text)
			}
			add("Quote the value", d.replace(v.Pos(), v.End(), quoted))
		}
	}

	var m *ast.Machine
	for _, x := range d.file.Machines() {
		if start >= x.Pos() && start <= contentEnd(x) {
			m = x
		}
	}
	if m == nil {
		return out
	}
	entry := d.text[m.Pos():contentEnd(m)]

	// Put each property on its own line, keeping the entry's indentation.
	indent := ast.FormatIndent
	if hasLineStartProperty(d.text, m) {
		indent = lineStartIndent(d.text, m)
	}
	if f, err := ast.Parse(entry); err == nil {
		ast.FormatWith(f, indent)
		expanded := strings.TrimRight(f.String(), "\r\n")
		if nl := d.file.Newline(); nl == "\r\n" {
			expanded = strings.ReplaceAll(strings.ReplaceAll(expanded, "\r\n", "\n"), "\n", nl)
		}
		if expanded != entry && strings.Contains(expanded, "\n") {
			add("Put each property on its own line", d.replace(m.Pos(), contentEnd(m), expanded))
		}
	}

	// Put the entry on one line, which a comment inside it prevents.
	if strings.Contains(entry, "\n") {
		parts := []string{m.Keyword.Text}
		if m.Name != nil {
			parts = append(parts, m.Name.Raw)
		}
		joinable := true
		for _, n := range m.Body {
			switch n := n.(type) {
			case *ast.Property:
				if n.Value != nil {
					parts = append(parts, n.Key.Text+" "+n.Value.Raw)
				} else {
					parts = append(parts, n.Key.Text)
				}
			case *ast.Trivia:
				switch n.Kind {
				case ast.Comment:
					joinable = false
				case ast.Junk:
					parts = append(parts, n.Text)
				}
			}
		}
		if joinable {
			add("Put the entry on one line", d.replace(m.Pos(), contentEnd(m), strings.Join(parts, " ")))
		}
	}

	// Add the properties the entry is missing.
	for _, key := range []string{"login", "password", "account"} {
		if m.Property(key) != nil {
			continue
		}
		sep := " "
		if hasLineStartProperty(d.text, m) || (len(m.Properties()) == 0 && strings.Contains(entry, "\n")) {
			sep = d.file.Newline() + indent
		}
		at := contentEnd(m)
		add(fmt.Sprintf("Add %s to %s", key, machineLabel(m)), d.replace(at, at, sep+key+` ""`))
	}
	return out
}
