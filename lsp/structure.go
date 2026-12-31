package lsp

import (
	"fmt"
	"sort"
	"strings"

	"github.com/dokku/go-netrc/ast"
)

// Folding

func (d *document) foldingRanges() []FoldingRange {
	out := []FoldingRange{}
	line := func(offset int) int { return d.index.position(offset).Line }
	add := func(start, end int, kind string) {
		if s, e := line(start), line(end); e > s {
			out = append(out, FoldingRange{StartLine: s, EndLine: e, Kind: kind})
		}
	}
	for _, e := range d.file.Entries {
		switch e := e.(type) {
		case *ast.Machine:
			add(e.Pos(), contentEnd(e), foldRegion)
		case *ast.Macro:
			add(e.Pos(), macroTextEnd(e), foldRegion)
		}
	}

	// Runs of comments that each start their line.
	var lines []int
	for _, c := range d.comments() {
		ls := c.Offset
		for ls > 0 && isHSpace(d.text[ls-1]) {
			ls--
		}
		if ls == 0 || d.text[ls-1] == '\n' {
			lines = append(lines, line(c.Offset))
		}
	}
	for i := 0; i < len(lines); {
		j := i
		for j+1 < len(lines) && lines[j+1] == lines[j]+1 {
			j++
		}
		if j > i {
			out = append(out, FoldingRange{StartLine: lines[i], EndLine: lines[j], Kind: foldComment})
		}
		i = j + 1
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartLine < out[j].StartLine })
	return out
}

// comments returns every comment in the file, in order.
func (d *document) comments() []*ast.Trivia {
	var out []*ast.Trivia
	collect := func(nodes []ast.Node) {
		for _, n := range nodes {
			if t, ok := n.(*ast.Trivia); ok && t.Kind == ast.Comment && t.Offset >= 0 {
				out = append(out, t)
			}
		}
	}
	collect(d.file.Header)
	for _, e := range d.file.Entries {
		switch e := e.(type) {
		case *ast.Machine:
			collect(e.Leading)
			collect(e.Body)
		case *ast.Macro:
			collect(e.Leading)
			collect(e.Trailing)
		}
	}
	return out
}

// Selection ranges

// selectionRange returns the nested ranges around offset, from the token
// to the whole file.
func (d *document) selectionRange(offset int) SelectionRange {
	var spans [][2]int
	add := func(start, end int) {
		if start >= 0 && end > start && offset >= start && offset <= end {
			spans = append(spans, [2]int{start, end})
		}
	}
	addNode := func(n ast.Node) {
		if n != nil {
			add(n.Pos(), n.End())
		}
	}
	nodes := func(list []ast.Node) {
		for _, n := range list {
			switch n := n.(type) {
			case *ast.Property:
				addNode(n.Key)
				if n.Value != nil {
					addNode(n.Value)
				}
				addNode(n)
			case *ast.Trivia:
				if n.Kind != ast.Whitespace {
					addNode(n)
				}
			}
		}
	}
	nodes(d.file.Header)
	for _, e := range d.file.Entries {
		switch e := e.(type) {
		case *ast.Machine:
			nodes(e.Leading)
			addNode(e.Keyword)
			if e.Name != nil {
				addNode(e.Name)
			}
			nodes(e.Body)
			add(e.Pos(), contentEnd(e))
			add(entryStart(e), contentEnd(e))
		case *ast.Macro:
			nodes(e.Leading)
			addNode(e.Keyword)
			if e.Name != nil {
				addNode(e.Name)
			}
			if e.ContentOffset >= 0 {
				start, _ := e.BodyRange()
				bodyStart := e.ContentOffset + start
				bodyEnd := macroTextEnd(e)
				if offset >= bodyStart && offset <= bodyEnd {
					ls := strings.LastIndexByte(d.text[:offset], '\n') + 1
					add(max(ls, bodyStart), min(d.lineEnd(offset), bodyEnd))
					add(bodyStart, bodyEnd)
				}
			}
			add(e.Pos(), macroTextEnd(e))
			add(entryStart(e), macroTextEnd(e))
			nodes(e.Trailing)
		}
	}
	add(0, len(d.text))

	// Smallest first; drop duplicates and ranges that do not nest.
	sort.SliceStable(spans, func(i, j int) bool {
		return spans[i][1]-spans[i][0] < spans[j][1]-spans[j][0]
	})
	var chain [][2]int
	for _, s := range spans {
		if n := len(chain); n > 0 {
			last := chain[n-1]
			if s == last || s[0] > last[0] || s[1] < last[1] {
				continue
			}
		}
		chain = append(chain, s)
	}
	if len(chain) == 0 {
		chain = [][2]int{{offset, offset}}
	}
	var sel *SelectionRange
	for i := len(chain) - 1; i >= 0; i-- {
		sel = &SelectionRange{Range: d.index.rangeOf(chain[i][0], chain[i][1]), Parent: sel}
	}
	return *sel
}

// Inlay hints

// inlayHints labels the entries and macros netrc readers ignore and the
// macro that runs after login, within [start, end].
func (d *document) inlayHints(start, end int) []InlayHint {
	out := []InlayHint{}
	add := func(n ast.Node, label, tooltip string) {
		if n.End() >= start && n.End() <= end {
			out = append(out, InlayHint{Position: d.index.position(n.End()), Label: label, Tooltip: tooltip, PaddingLeft: true})
		}
	}
	line := func(n ast.Node) int { return d.index.position(n.Pos()).Line + 1 }
	machines := map[string]*ast.Machine{}
	macros := map[string]*ast.Macro{}
	var firstDefault *ast.Machine
	for _, e := range d.file.Entries {
		switch e := e.(type) {
		case *ast.Machine:
			switch {
			case e.IsDefault() && firstDefault == nil:
				firstDefault = e
				add(e.Keyword, "fallback", "used for any machine without its own entry")
			case e.IsDefault():
				add(e.Keyword, "ignored", fmt.Sprintf("netrc readers use the default entry on line %d", line(firstDefault)))
			case e.Name != nil:
				key := strings.ToLower(e.Name.Text())
				if prev, ok := machines[key]; ok {
					add(e.Name, "ignored", fmt.Sprintf("netrc readers use the entry on line %d", line(prev)))
				} else {
					machines[key] = e
				}
			}
		case *ast.Macro:
			if e.Name == nil {
				continue
			}
			if prev, ok := macros[e.NameText()]; ok {
				add(e.Name, "ignored", fmt.Sprintf("netrc readers use the macro on line %d", line(prev)))
				continue
			}
			macros[e.NameText()] = e
			if e.NameText() == "init" {
				add(e.Name, "runs after login", "ftp runs the macro named init after logging in automatically")
			}
		}
	}
	return out
}

// Signature help

var signatures = map[string]SignatureInformation{
	"machine":  {Label: "machine <name>", Parameters: []ParameterInformation{{Label: "<name>"}}},
	"login":    {Label: "login <name>", Parameters: []ParameterInformation{{Label: "<name>"}}},
	"password": {Label: "password <string>", Parameters: []ParameterInformation{{Label: "<string>"}}},
	"account":  {Label: "account <string>", Parameters: []ParameterInformation{{Label: "<string>"}}},
	"macdef":   {Label: "macdef <name>", Parameters: []ParameterInformation{{Label: "<name>"}}},
}

func (d *document) signatureHelp(offset int) *SignatureHelp {
	kw := ""
	c := ast.CursorAt(d.text, offset)
	switch c.Context {
	case ast.MachineNameContext:
		kw = "machine"
	case ast.ValueContext:
		kw = c.Key
	case ast.MacroContext:
		if d.macroNameAt(offset) != nil {
			kw = "macdef"
		}
	}
	sig, ok := signatures[kw]
	if !ok {
		return nil
	}
	sig.Documentation = &markupContent{Kind: "markdown", Value: keywordDocs[kw]}
	return &SignatureHelp{Signatures: []SignatureInformation{sig}}
}

// macroNameAt returns the macro whose name position, on its macdef line
// up to the end of the name, holds offset.
func (d *document) macroNameAt(offset int) *ast.Macro {
	for _, m := range d.file.Macros() {
		if offset < m.Keyword.End() || offset > d.lineEnd(m.Keyword.Pos()) {
			continue
		}
		if m.Name == nil || offset <= m.Name.End() {
			return m
		}
	}
	return nil
}
