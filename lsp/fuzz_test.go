package lsp

import (
	"os"
	"path/filepath"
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
		for offset := 0; offset <= len(src); offset++ {
			d.completion(offset)
			d.hover(offset)
		}
		d.formatting()
	})
}
