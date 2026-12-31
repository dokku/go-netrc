package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"testing"
)

// apply applies LSP edits, which all refer to the original text.
func apply(text string, edits []TextEdit) string {
	idx := newLineIndex(text)
	type edit struct {
		start, end int
		text       string
	}
	var list []edit
	for _, e := range edits {
		list = append(list, edit{idx.offset(e.Range.Start), idx.offset(e.Range.End), e.NewText})
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].start > list[j].start })
	for _, e := range list {
		text = text[:e.start] + e.text + text[e.end:]
	}
	return text
}

// fixed returns src after the fix whose title contains title, for the
// diagnostic with the given code.
func fixed(t *testing.T, src, code, title string) string {
	t.Helper()
	d := newDocument("file:///n", 1, src)
	for _, f := range d.analyze() {
		if f.diag.Code != code {
			continue
		}
		for _, fx := range f.fixes {
			if strings.Contains(fx.title, title) {
				return apply(src, fx.edits)
			}
		}
	}
	t.Fatalf("no %q fix for %s in %q", title, code, src)
	return ""
}

func TestQuickFixes(t *testing.T) {
	cases := []struct {
		src, code, title, want string
	}{
		{"machine a\n  password \"open\nmachine b\n", codeUnterminatedQuote, "Close", "machine a\n  password \"open\"\nmachine b\n"},
		{"login early\nmachine a login la\n", codeStrayProperty, "Remove", "machine a login la\n"},
		{"machine a login la junk password pa\n", codeUnknownToken, "Remove", "machine a login la password pa\n"},
		{"machine a\n  login la\n  junk\n  password pa\n", codeUnknownToken, "Remove", "machine a\n  login la\n  password pa\n"},
		{"machine a login la junk\n", codeUnknownToken, "Comment", "machine a login la # junk\n"},
		{"machine a login la\n# about A\nmachine A login other\nmachine b login lb\n", codeDuplicateMachine, "Remove", "machine a login la\nmachine b login lb\n"},
		{"machine a login la machine A login other\n", codeDuplicateMachine, "Remove", "machine a login la\n"},
		{"default login d\ndefault login d2\n", codeDuplicateDefault, "Remove", "default login d\n"},
		{"default login d\nmachine a login la\n", codeMachineAfterDflt, "Move", "machine a login la\ndefault login d\n"},
		{"default login d\nmachine a login la", codeMachineAfterDflt, "Move", "machine a login la\ndefault login d\n"},
		{"default login d\nmacdef m\nbody", codeUnterminatedMacro, "End", "default login d\nmacdef m\nbody\n\n"},
		{"machine a login la login again\n", codeDuplicateProperty, "Remove", "machine a login la\n"},
		{"machine a login la account\n", codeMissingValue, "empty", "machine a login la account \"\"\n"},
		{"machine a password machine b\n", codeKeywordValue, "Quote", "machine a password \"machine\" b\n"},
		{"machine a password machine b\n", codeKeywordValue, "empty", "machine a password \"\" machine b\n"},
		{"macdef m\nx\n\nmacdef m\ny\n\nmachine a\n", codeDuplicateMacro, "Remove", "macdef m\nx\n\nmachine a\n"},
		{"macdef m\nbody\n", codeUnterminatedMacro, "End", "macdef m\nbody\n\n"},
		{"machine a\r\nmacdef m\r\nbody", codeUnterminatedMacro, "End", "machine a\r\nmacdef m\r\nbody\r\n\r\n"},
	}
	for _, tc := range cases {
		if got := fixed(t, tc.src, tc.code, tc.title); got != tc.want {
			t.Errorf("%s %q on %q:\n got %q\nwant %q", tc.code, tc.title, tc.src, got, tc.want)
		}
	}
}

func TestDiagnosticDetails(t *testing.T) {
	d := newDocument("file:///n", 1, "machine a login la\nmachine A login lb\n")
	diags := d.diagnostics()
	if len(diags) != 1 {
		t.Fatalf("diagnostics = %+v", diags)
	}
	got := diags[0]
	if got.Code != codeDuplicateMachine || len(got.Tags) != 1 || got.Tags[0] != tagUnnecessary {
		t.Errorf("diagnostic = %+v", got)
	}
	if len(got.RelatedInformation) != 1 || got.RelatedInformation[0].Location.URI != "file:///n" || got.RelatedInformation[0].Location.Range.Start != (Position{0, 8}) {
		t.Errorf("related = %+v", got.RelatedInformation)
	}
}

func actionTitles(actions []CodeAction) []string {
	var out []string
	for _, a := range actions {
		out = append(out, a.Kind+": "+a.Title)
	}
	return out
}

func TestCodeActions(t *testing.T) {
	src := "machine a login la junk\nmacdef m\nbody"
	d := newDocument("file:///n", 1, src)
	at := strings.Index(src, "junk")
	got := actionTitles(d.codeActions(at, at, nil))
	want := []string{
		"quickfix: Remove the unknown token",
		"quickfix: Comment out the rest of the line",
		"refactor.rewrite: Put each property on its own line",
		"refactor.rewrite: Add password to machine a",
		"refactor.rewrite: Add account to machine a",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("actions:\n got %q\nwant %q", got, want)
	}

	if got := actionTitles(d.codeActions(at, at, []string{"quickfix"})); len(got) != 2 {
		t.Errorf("quickfix only = %q", got)
	}
	all := d.codeActions(0, 0, []string{"source.fixAll"})
	if len(all) != 1 || all[0].Kind != kindSourceFixAll {
		t.Fatalf("fix all = %q", actionTitles(all))
	}
	if got := apply(src, all[0].Edit.Changes["file:///n"]); got != src+"\n\n" {
		t.Errorf("fix all result = %q", got)
	}
	if got := d.codeActions(0, 0, []string{"source.organizeImports"}); len(got) != 0 {
		t.Errorf("unrelated kind = %q", actionTitles(got))
	}
}

// refactored applies the refactoring with the given title at the first
// occurrence of at.
func refactored(t *testing.T, src, at, title string) string {
	t.Helper()
	d := newDocument("file:///n", 1, src)
	off := strings.Index(src, at)
	for _, a := range d.codeActions(off, off, []string{kindRefactor}) {
		if a.Title == title {
			return apply(src, a.Edit.Changes["file:///n"])
		}
	}
	t.Fatalf("no %q at %q in %q: %q", title, at, src, actionTitles(d.codeActions(off, off, []string{kindRefactor})))
	return ""
}

func TestRefactorings(t *testing.T) {
	cases := []struct{ src, at, title, want string }{
		{"machine a login la password pa\n", "login", "Put each property on its own line", "machine a\n  login la\n  password pa\n"},
		{"machine a\n\tlogin la password pa\n", "login", "Put each property on its own line", "machine a\n\tlogin la\n\tpassword pa\n"},
		{"machine a\n  login la\n  password \"p a\"\nmachine b\n", "login", "Put the entry on one line", "machine a login la password \"p a\"\nmachine b\n"},
		{"machine a login \"la\"\n", "la", "Remove the quotes", "machine a login la\n"},
		{"machine a login la\n", "la", "Quote the value", "machine a login \"la\"\n"},
		{"machine a login #la\n", "#la", "Quote the value", "machine a login \"#la\"\n"},
		{"machine a\n  login la\n", "login", "Add password to machine a", "machine a\n  login la\n  password \"\"\n"},
		{"machine a login la\n", "login", "Add password to machine a", "machine a login la password \"\"\n"},
		{"default\n", "default", "Add login to the default entry", "default login \"\"\n"},
	}
	for _, tc := range cases {
		if got := refactored(t, tc.src, tc.at, tc.title); got != tc.want {
			t.Errorf("%q on %q:\n got %q\nwant %q", tc.title, tc.src, got, tc.want)
		}
	}

	// A comment inside an entry keeps it from being joined, and quotes that
	// are needed are not offered for removal.
	d := newDocument("file:///n", 1, "machine a\n  login la # me\n  password \"a b\"\n")
	off := strings.Index(d.text, "a b")
	for _, title := range actionTitles(d.codeActions(off, off, []string{kindRefactor})) {
		if strings.Contains(title, "one line") || strings.Contains(title, "Remove the quotes") {
			t.Errorf("unexpected action %q", title)
		}
	}
}

func TestDefinitionHighlightsReferences(t *testing.T) {
	src := "machine a login u\nmachine b login u\nmachine A login v\nmacdef m\nx\n\nmacdef m\ny\n\n"
	d := newDocument("file:///n", 1, src)
	second := strings.Index(src, "machine A") + len("machine ")
	defs := d.definition(second)
	if len(defs) != 1 || defs[0].Range.Start != (Position{0, 8}) {
		t.Errorf("definition = %+v", defs)
	}
	macro := strings.LastIndex(src, "macdef m") + len("macdef ")
	if defs := d.definition(macro); len(defs) != 1 || defs[0].Range.Start != (Position{3, 7}) {
		t.Errorf("macro definition = %+v", defs)
	}
	if defs := d.definition(strings.Index(src, "login")); len(defs) != 0 {
		t.Errorf("definition of a keyword = %+v", defs)
	}

	hl := d.highlights(second)
	if len(hl) != 2 || hl[0].Kind != highlightWrite || hl[1].Kind != highlightRead {
		t.Errorf("name highlights = %+v", hl)
	}
	if hl := d.highlights(strings.Index(src, "u\n")); len(hl) != 2 || hl[0].Kind != highlightText {
		t.Errorf("value highlights = %+v", hl)
	}
	if hl := d.highlights(strings.Index(src, "login")); len(hl) != 3 {
		t.Errorf("keyword highlights = %+v", hl)
	}
}

func TestRename(t *testing.T) {
	src := "machine a login u\nmachine A login u\nmachine b login u password p\nmacdef m\nx\n\n"
	d := newDocument("file:///n", 1, src)
	renamed := func(at, name string) (string, error) {
		edit, err := d.rename(strings.Index(src, at), name)
		if err != nil {
			return "", err
		}
		return apply(src, edit.Changes["file:///n"]), nil
	}
	if got, err := renamed("a login", "new host"); err != nil || got != "machine \"new host\" login u\nmachine \"new host\" login u\nmachine b login u password p\nmacdef m\nx\n\n" {
		t.Errorf("rename machine = %q, %v", got, err)
	}
	if got, err := renamed("u\n", "w"); err != nil || strings.Count(got, "login w") != 3 {
		t.Errorf("rename value = %q, %v", got, err)
	}
	if got, err := renamed("m\nx", "upload"); err != nil || !strings.Contains(got, "macdef upload\n") {
		t.Errorf("rename macro = %q, %v", got, err)
	}
	for _, bad := range []struct{ at, name, err string }{
		{"a login", "b", "already exists"},
		{"a login", "default", "reserved"},
		{"a login", "", "empty"},
		{"m\nx", "two words", "one word"},
		{"login", "x", "can be renamed"},
	} {
		if _, err := renamed(bad.at, bad.name); err == nil || !strings.Contains(err.Error(), bad.err) {
			t.Errorf("rename %q to %q: err = %v, want %q", bad.at, bad.name, err, bad.err)
		}
	}
	if r, err := d.prepareRename(strings.Index(src, "a login")); err != nil || r.Placeholder != "a" {
		t.Errorf("prepareRename = %+v, %v", r, err)
	}
	if _, err := newDocument("", 1, "default login d\n").prepareRename(1); err == nil {
		t.Errorf("prepareRename on default should fail")
	}
}

func TestLinksAndWorkspaceSymbols(t *testing.T) {
	d := newDocument("file:///home/u/.netrc", 1, "machine api.example.com login u\nmachine localhost login u\nmachine \"not a host\"\nmacdef init\nx\n\n")
	links := d.links()
	if len(links) != 1 || links[0].Target != "https://api.example.com" {
		t.Errorf("links = %+v", links)
	}
	syms := d.workspaceSymbols("apex")
	if len(syms) != 1 || syms[0].Name != "api.example.com" || syms[0].ContainerName != ".netrc" {
		t.Errorf("symbols = %+v", syms)
	}
	if syms := d.workspaceSymbols(""); len(syms) != 4 {
		t.Errorf("all symbols = %+v", syms)
	}
}

func TestFoldingRanges(t *testing.T) {
	src := "# one\n# two\nmachine a\n  login la\n  password pa\nmachine b login lb\nmacdef m\nl1\nl2\n\n"
	got := newDocument("", 1, src).foldingRanges()
	want := []FoldingRange{
		{StartLine: 0, EndLine: 1, Kind: foldComment},
		{StartLine: 2, EndLine: 4, Kind: foldRegion},
		{StartLine: 6, EndLine: 8, Kind: foldRegion},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("folding = %+v, want %+v", got, want)
	}
}

func TestSelectionRange(t *testing.T) {
	src := "machine a\n  login la\nmacdef m\nl1\nl2\n\n"
	d := newDocument("", 1, src)
	chain := func(offset int) []string {
		var out []string
		for s := ptr(d.selectionRange(offset)); s != nil; s = s.Parent {
			start, end := d.index.offset(s.Range.Start), d.index.offset(s.Range.End)
			out = append(out, src[start:end])
		}
		return out
	}
	got := chain(strings.Index(src, "la"))
	want := []string{"la", "login la", "machine a\n  login la", src}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("selection = %q, want %q", got, want)
	}
	got = chain(strings.Index(src, "l2"))
	want = []string{"l2", "l1\nl2", "macdef m\nl1\nl2", src}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("macro selection = %q, want %q", got, want)
	}
}

func ptr[T any](v T) *T { return &v }

func TestInlayHints(t *testing.T) {
	src := "machine a login u\nmachine A login v\ndefault login d\ndefault login e\nmacdef init\nx\n\n"
	d := newDocument("", 1, src)
	var got []string
	for _, h := range d.inlayHints(0, len(src)) {
		got = append(got, fmt.Sprintf("%d:%d %s", h.Position.Line, h.Position.Character, h.Label))
	}
	want := []string{"1:9 ignored", "2:7 fallback", "3:7 ignored", "4:11 runs after login"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("hints = %q, want %q", got, want)
	}
	if got := d.inlayHints(0, 5); len(got) != 0 {
		t.Errorf("hints outside the range = %+v", got)
	}
}

func TestSignatureHelp(t *testing.T) {
	label := func(src string) string {
		h := newDocument("", 1, src).signatureHelp(len(src))
		if h == nil {
			return ""
		}
		return h.Signatures[0].Label
	}
	cases := map[string]string{
		"machine ":             "machine <name>",
		"machine a login ":     "login <name>",
		"machine a password p": "password <string>",
		"macdef ":              "macdef <name>",
		"macdef m\nbody":       "",
		"machine a ":           "",
	}
	for src, want := range cases {
		if got := label(src); got != want {
			t.Errorf("signature at end of %q = %q, want %q", src, got, want)
		}
	}
}

func TestValueCompletion(t *testing.T) {
	labels := func(src string) []string {
		var out []string
		for _, item := range newDocument("", 1, src).completion(len(src)) {
			out = append(out, item.Label)
		}
		return out
	}
	src := "machine a login alice password secret\nmachine b login \"bob smith\"\nmachine c login "
	if got := fmt.Sprint(labels(src)); got != "[alice bob smith]" {
		t.Errorf("login completion = %s", got)
	}
	if got := fmt.Sprint(labels(src + "al")); got != "[alice]" {
		t.Errorf("login completion with prefix = %s", got)
	}
	if got := labels("machine a password secret\nmachine b password "); len(got) != 0 {
		t.Errorf("passwords should not be suggested: %v", got)
	}
	d := newDocument("", 1, src)
	if item := d.completion(len(src))[1]; item.TextEdit.NewText != `"bob smith"` {
		t.Errorf("quoted completion = %+v", item.TextEdit)
	}
	if got := fmt.Sprint(labels("macdef ")); got != "[init]" {
		t.Errorf("macro name completion = %s", got)
	}
	if got := labels("macdef init\nx\n\nmacdef "); len(got) != 0 {
		t.Errorf("init already defined: %v", got)
	}
}

func TestMinimalFormatting(t *testing.T) {
	src := "machine a\n  login la\n  password pa\n\nmachine b login lb password pb\n\nmachine c\n    login lc\n"
	d := newDocument("", 1, src)
	edits := d.formatting(nil)
	if len(edits) != 2 {
		t.Fatalf("edits = %+v", edits)
	}
	if edits[0].Range.Start.Line != 4 || edits[1].Range.Start.Line != 7 {
		t.Errorf("edits should only touch the changed lines: %+v", edits)
	}
	want := "machine a\n  login la\n  password pa\n\nmachine b\n  login lb\n  password pb\n\nmachine c\n  login lc\n"
	if got := apply(src, edits); got != want {
		t.Errorf("formatted = %q", got)
	}

	ranged := d.rangeFormatting(nil, []Range{{Start: Position{7, 0}, End: Position{7, 3}}})
	if got := apply(src, ranged); got != "machine a\n  login la\n  password pa\n\nmachine b login lb password pb\n\nmachine c\n  login lc\n" {
		t.Errorf("range formatted = %q", got)
	}

	tabs := d.formatting(&formattingOptions{InsertSpaces: false, TabSize: 4})
	if got := apply(src, tabs); !strings.Contains(got, "machine b\n\tlogin lb\n") {
		t.Errorf("tab formatted = %q", got)
	}
	four := d.formatting(&formattingOptions{InsertSpaces: true, TabSize: 4})
	if got := apply(src, four); !strings.Contains(got, "machine a\n    login la\n") {
		t.Errorf("four-space formatted = %q", got)
	}
}

func TestOnTypeFormatting(t *testing.T) {
	indent := func(src string) string {
		d := newDocument("", 1, src)
		return apply(src, d.onTypeFormatting(len(src), "\n", &formattingOptions{InsertSpaces: true, TabSize: 2}))
	}
	cases := map[string]string{
		"machine a\n":               "machine a\n  ",
		"machine a\n\tlogin la\n":   "machine a\n\tlogin la\n\t",
		"machine a\nlogin la\n    ": "machine a\nlogin la\n",
		"machine a\n  login la\n\n": "machine a\n  login la\n\n",
		"macdef m\n":                "macdef m\n",
		"machine a password\n":      "machine a password\n",
	}
	for src, want := range cases {
		if got := indent(src); got != want {
			t.Errorf("on type in %q = %q, want %q", src, got, want)
		}
	}
}

func TestSemanticTokenRangeAndDelta(t *testing.T) {
	src := "machine a login la\nmachine b login lb\n"
	d := newDocument("", 1, src)
	if got := d.semanticTokensRange(19, len(src)); len(got) != 4*5 || got[0] != 1 {
		t.Errorf("range tokens = %v", got)
	}
	prev := []uint32{1, 2, 3, 4, 5}
	next := []uint32{1, 9, 9, 4, 5}
	edits := tokenEdits(prev, next)
	if len(edits) != 1 || edits[0].Start != 1 || edits[0].DeleteCount != 2 || fmt.Sprint(edits[0].Data) != "[9 9]" {
		t.Errorf("delta = %+v", edits)
	}
	if got := tokenEdits(prev, prev); len(got) != 0 {
		t.Errorf("no change delta = %+v", got)
	}
}

func TestPositionEncodings(t *testing.T) {
	src := "é😀x"
	for enc, want := range map[string]int{encodingUTF8: 6, encodingUTF16: 3, encodingUTF32: 2} {
		x := newLineIndexEnc(src, enc)
		if got := x.position(len("é😀")).Character; got != want {
			t.Errorf("%s position = %d, want %d", enc, got, want)
		}
		if got := x.offset(Position{0, want}); got != len("é😀") {
			t.Errorf("%s offset = %d", enc, got)
		}
	}
}

func TestServeFeatures(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() {
		_ = Serve(context.Background(), inR, outW, Options{})
		outW.Close()
	}()
	c := &client{t: t, in: inW, out: bufio.NewReader(outR)}
	defer inW.Close()

	var init struct {
		Capabilities map[string]json.RawMessage `json:"capabilities"`
	}
	caps := map[string]any{
		"general":      map[string]any{"positionEncodings": []string{"utf-32", "utf-16"}},
		"textDocument": map[string]any{"diagnostic": map[string]any{}},
	}
	if err := json.Unmarshal(c.request("initialize", map[string]any{"capabilities": caps}), &init); err != nil {
		t.Fatal(err)
	}
	if string(init.Capabilities["positionEncoding"]) != `"utf-32"` || init.Capabilities["diagnosticProvider"] == nil {
		t.Fatalf("capabilities = %s %s", init.Capabilities["positionEncoding"], init.Capabilities["diagnosticProvider"])
	}

	a, b := "file:///a.netrc", "file:///b.netrc"
	// With pull diagnostics nothing is pushed, so opening needs no reply.
	c.send("textDocument/didOpen", nil, map[string]any{"textDocument": map[string]any{"uri": a, "version": 1, "text": "machine host login u junk\n"}})
	c.send("textDocument/didOpen", nil, map[string]any{"textDocument": map[string]any{"uri": b, "version": 1, "text": "machine HOST login u\n"}})

	doc := func(uri string) map[string]any { return map[string]any{"textDocument": map[string]any{"uri": uri}} }
	var report documentDiagnosticReport
	if err := json.Unmarshal(c.request("textDocument/diagnostic", doc(a)), &report); err != nil || report.Kind != "full" || len(report.Items) != 1 {
		t.Fatalf("pull diagnostics = %+v %v", report, err)
	}
	params := doc(a)
	params["previousResultId"] = report.ResultID
	if err := json.Unmarshal(c.request("textDocument/diagnostic", params), &report); err != nil || report.Kind != "unchanged" {
		t.Fatalf("unchanged report = %+v", report)
	}

	// An incremental change removes the junk token.
	c.send("textDocument/didChange", nil, map[string]any{
		"textDocument": map[string]any{"uri": a, "version": 2},
		"contentChanges": []map[string]any{{
			"range": map[string]any{"start": map[string]any{"line": 0, "character": 20}, "end": map[string]any{"line": 0, "character": 25}},
			"text":  "",
		}},
	})
	if r := c.request("workspace/diagnostic", map[string]any{"previousResultIds": []any{}}); strings.Contains(string(r), "junk") || strings.Count(string(r), `"kind":"full"`) != 2 {
		t.Errorf("workspace diagnostics = %s", r)
	}

	pos := func(uri string, line, char int) map[string]any {
		p := doc(uri)
		p["position"] = map[string]any{"line": line, "character": char}
		return p
	}
	refs := pos(a, 0, 9)
	refs["context"] = map[string]any{"includeDeclaration": true}
	if r := c.request("textDocument/references", refs); !strings.Contains(string(r), a) || !strings.Contains(string(r), b) {
		t.Errorf("references across documents = %s", r)
	}

	var tokens semanticTokens
	if err := json.Unmarshal(c.request("textDocument/semanticTokens/full", doc(a)), &tokens); err != nil || tokens.ResultID == "" {
		t.Fatalf("tokens = %+v", tokens)
	}
	delta := doc(a)
	delta["previousResultId"] = tokens.ResultID
	if r := c.request("textDocument/semanticTokens/full/delta", delta); !strings.Contains(string(r), `"edits":[]`) {
		t.Errorf("delta = %s", r)
	}

	ca := doc(a)
	ca["range"] = map[string]any{"start": map[string]any{"line": 0, "character": 0}, "end": map[string]any{"line": 0, "character": 0}}
	ca["context"] = map[string]any{"diagnostics": []any{}}
	if r := c.request("textDocument/codeAction", ca); !strings.Contains(string(r), "Put each property on its own line") {
		t.Errorf("code actions = %s", r)
	}

	rename := pos(a, 0, 9)
	rename["newName"] = "default"
	c.nextID++
	id := c.nextID
	c.send("textDocument/rename", &id, rename)
	if e := c.recv()["error"]; !strings.Contains(string(e), "-32803") {
		t.Errorf("rename error = %s", e)
	}

	for _, method := range []string{"textDocument/foldingRange", "textDocument/documentLink"} {
		if r := c.request(method, doc(a)); string(r) == "" {
			t.Errorf("%s returned nothing", method)
		}
	}
	for _, method := range []string{"textDocument/definition", "textDocument/declaration", "textDocument/documentHighlight", "textDocument/prepareRename", "textDocument/signatureHelp"} {
		c.request(method, pos(a, 0, 9))
	}
	sel := doc(a)
	sel["positions"] = []any{map[string]any{"line": 0, "character": 9}}
	if r := c.request("textDocument/selectionRange", sel); !strings.Contains(string(r), "parent") {
		t.Errorf("selection ranges = %s", r)
	}
	hints := doc(a)
	hints["range"] = ca["range"]
	c.request("textDocument/inlayHint", hints)
	c.request("textDocument/semanticTokens/range", hints)
	rf := doc(a)
	rf["range"] = ca["range"]
	rf["options"] = map[string]any{"tabSize": 2, "insertSpaces": true}
	c.request("textDocument/rangeFormatting", rf)
	ot := pos(a, 1, 0)
	ot["ch"] = "\n"
	ot["options"] = rf["options"]
	c.request("textDocument/onTypeFormatting", ot)
}
