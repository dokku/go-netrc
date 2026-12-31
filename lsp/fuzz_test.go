package lsp

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
)

// FuzzFeatures runs every feature on arbitrary input, as an editor would on
// a half-typed file, and checks results stay well-formed.
func FuzzFeatures(f *testing.F) {
	paths, _ := filepath.Glob("../examples/*.netrc")
	for _, p := range paths {
		if b, err := os.ReadFile(p); err == nil {
			f.Add(string(b))
		}
	}
	f.Add("machine \"é😀\" login\r\n\"x\npassword #y\nmacdef\n")
	f.Fuzz(func(t *testing.T, src string) {
		d := newDocument("", 0, src)
		end := d.index.end()
		inDoc := func(r Range) bool {
			before := func(a, b Position) bool {
				return a.Line < b.Line || (a.Line == b.Line && a.Character <= b.Character)
			}
			return before(Position{}, r.Start) && before(r.Start, r.End) && before(r.End, end)
		}
		for _, diag := range d.diagnostics() {
			if !inDoc(diag.Range) {
				t.Fatalf("diagnostic range %+v outside document %+v", diag.Range, end)
			}
		}
		for _, sym := range d.symbols() {
			if !inDoc(sym.Range) || !inDoc(sym.SelectionRange) {
				t.Fatalf("symbol range %+v outside document", sym)
			}
		}
		data := d.semanticTokens()
		if len(data)%5 != 0 {
			t.Fatalf("semantic token data length %d", len(data))
		}
		for i := 0; i < len(data); i += 5 {
			if data[i+2] == 0 || int(data[i+3]) >= len(TokenTypes) {
				t.Fatalf("bad semantic token %v", data[i:i+5])
			}
		}
		checkEdits := func(what string, edits []TextEdit) {
			sorted := append([]TextEdit(nil), edits...)
			sort.Slice(sorted, func(i, j int) bool { return before(sorted[i].Range.Start, sorted[j].Range.Start) })
			for i, e := range sorted {
				if !inDoc(e.Range) {
					t.Fatalf("%s: edit range %+v outside document", what, e.Range)
				}
				if i > 0 && before(e.Range.Start, sorted[i-1].Range.End) {
					t.Fatalf("%s: overlapping edits %+v", what, sorted)
				}
			}
		}

		if formatted, ok := Format(src); ok {
			edits := d.formatting(nil)
			checkEdits("formatting", edits)
			if got := apply(src, edits); got != formatted {
				t.Fatalf("formatting edits give %q, want %q", got, formatted)
			}
			ranged := d.rangeFormatting(nil, []Range{{Start: Position{}, End: end}})
			if got := apply(src, ranged); got != formatted {
				t.Fatalf("whole-range formatting gives %q, want %q", got, formatted)
			}
		}
		for _, f := range d.analyze() {
			for _, fx := range f.fixes {
				checkEdits(fx.title, fx.edits)
				Diagnostics(apply(src, fx.edits))
			}
		}
		for _, r := range d.foldingRanges() {
			if r.StartLine >= r.EndLine || r.EndLine > end.Line {
				t.Fatalf("bad folding range %+v", r)
			}
		}
		for _, h := range d.inlayHints(0, len(src)) {
			if !inDoc(Range{Start: h.Position, End: h.Position}) {
				t.Fatalf("inlay hint outside document %+v", h)
			}
		}
		for _, l := range d.links() {
			if !inDoc(l.Range) {
				t.Fatalf("link outside document %+v", l)
			}
		}
		d.workspaceSymbols("a")

		for offset := 0; offset <= len(src); offset++ {
			d.completion(offset)
			d.hover(offset)
			d.signatureHelp(offset)
			for _, l := range d.definition(offset) {
				if !inDoc(l.Range) {
					t.Fatalf("definition outside document %+v", l)
				}
			}
			for _, h := range d.highlights(offset) {
				if !inDoc(h.Range) {
					t.Fatalf("highlight outside document %+v", h)
				}
			}
			if _, err := d.prepareRename(offset); err == nil {
				if edit, err := d.rename(offset, "renamed"); err == nil {
					checkEdits("rename", edit.Changes[""])
				}
			}
			for _, a := range d.codeActions(offset, offset, []string{"quickfix", "refactor", "source"}) {
				checkEdits(a.Title, a.Edit.Changes[""])
				Diagnostics(apply(src, a.Edit.Changes[""]))
			}
			checkEdits("on type", d.onTypeFormatting(offset, "\n", nil))
			for s := ptr(d.selectionRange(offset)); s != nil; s = s.Parent {
				if !inDoc(s.Range) {
					t.Fatalf("selection range outside document %+v", s.Range)
				}
				if s.Parent != nil && (before(s.Range.Start, s.Parent.Range.Start) || before(s.Parent.Range.End, s.Range.End)) {
					t.Fatalf("selection range %+v not inside its parent %+v", s.Range, s.Parent.Range)
				}
			}
		}
	})
}
