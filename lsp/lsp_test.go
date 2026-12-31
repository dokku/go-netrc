package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/textproto"
	"strconv"
	"strings"
	"testing"
	"time"
)

func messages(diags []Diagnostic) []string {
	var out []string
	for _, d := range diags {
		out = append(out, fmt.Sprintf("%d:%d %d %s", d.Range.Start.Line+1, d.Range.Start.Character, d.Severity, d.Message))
	}
	return out
}

func TestDiagnostics(t *testing.T) {
	src := `login early
machine a login la password pa junk
machine A login other
default login d
default login d2
machine late login x password machine
machine b login lb login again account
macdef m
x

macdef m
y

password stray
macdef
`
	got := messages(Diagnostics(src))
	want := []string{
		"1:0 2 login before the first entry is not part of a machine entry and is ignored",
		"2:31 2 unknown token \"junk\" is ignored",
		"3:8 2 machine A is already defined on line 2; netrc readers use the first entry",
		"5:0 2 there is already a default entry on line 4; netrc readers use the first one",
		"6:0 2 machine entries should come before the default entry on line 4",
		"6:30 3 the password is the keyword \"machine\"; a value may be missing before it",
		"7:0 2 machine entries should come before the default entry on line 4",
		"7:19 2 duplicate login; netrc readers use the first one",
		"7:31 2 account has no value",
		"11:7 2 macro m is already defined on line 8; netrc readers use the first one",
		"14:0 2 password after a macro is not part of a machine entry and is ignored",
		"15:0 2 macdef without a name",
		"15:0 3 macro body runs to the end of the file; end it with an empty line",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("diagnostics:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestSyntaxErrorDiagnostic(t *testing.T) {
	got := Diagnostics("machine a\n  password \"open")
	if len(got) != 1 || got[0].Severity != SeverityError || got[0].Message != "unterminated quoted string" {
		t.Fatalf("got %v", messages(got))
	}
	if got[0].Range.Start != (Position{1, 11}) || got[0].Range.End != (Position{1, 16}) {
		t.Errorf("range = %+v", got[0].Range)
	}
}

func TestCompletion(t *testing.T) {
	labels := func(src string) []string {
		d := newDocument("", 0, src)
		var out []string
		for _, item := range d.completion(len(src)) {
			out = append(out, item.Label)
		}
		return out
	}
	cases := map[string]string{
		"":                       "[machine default macdef machine entry]",
		"ma":                     "[machine macdef machine entry]",
		"machine a\n  ":          "[login password account machine default macdef machine entry]",
		"machine a\n  PA":        "[password]",
		"machine a\n  password ": "[]",
		"machine ":               "[]",
		"machine a # lo":         "[]",
		"macdef x\nlo":           "[]",
		"macdef x\nbody\n\nma":   "[machine macdef machine entry]",
	}
	for src, want := range cases {
		if got := fmt.Sprint(labels(src)); got != want {
			t.Errorf("completion at end of %q = %s, want %s", src, got, want)
		}
	}

	d := newDocument("", 0, "machine a\n  pass")
	item := d.completion(len(d.text))[0]
	if item.TextEdit.NewText != "password" || item.TextEdit.Range.Start != (Position{1, 2}) || item.TextEdit.Range.End != (Position{1, 6}) {
		t.Errorf("text edit = %+v", item.TextEdit)
	}
}

func TestHover(t *testing.T) {
	src := "machine example.com\n  login alice\n  password \"two words\"\nmacdef init\nbin\n\n"
	d := newDocument("", 0, src)
	at := func(sub string) string {
		h := d.hover(strings.Index(src, sub) + 1)
		if h == nil {
			return ""
		}
		return h.Contents.Value
	}
	if got := at("example.com"); !strings.Contains(got, "**machine example.com**") || !strings.Contains(got, "| password | `two words` |") {
		t.Errorf("machine hover = %q", got)
	}
	if got := at("login"); !strings.Contains(got, "user name") {
		t.Errorf("keyword hover = %q", got)
	}
	if got := at(`"two`); !strings.Contains(got, "two words") {
		t.Errorf("value hover = %q", got)
	}
	if got := at("init"); !strings.Contains(got, "**macro init**") || !strings.Contains(got, "bin\n") {
		t.Errorf("macro hover = %q", got)
	}
	if d.hover(len(src)) != nil {
		t.Errorf("hover past the end should be nil")
	}
}

func TestSymbols(t *testing.T) {
	src := "machine a\n  login la\n  password pa\ndefault login d\nmacdef init\nbin\n\n"
	d := newDocument("", 0, src)
	syms := d.symbols()
	if len(syms) != 3 {
		t.Fatalf("symbols = %+v", syms)
	}
	if syms[0].Name != "a" || syms[0].Kind != symbolKindModule || len(syms[0].Children) != 2 || syms[0].Children[1].Detail != "pa" {
		t.Errorf("machine symbol = %+v", syms[0])
	}
	if syms[0].Range.Start != (Position{0, 0}) || syms[0].Range.End != (Position{2, 13}) || syms[0].SelectionRange.Start != (Position{0, 8}) {
		t.Errorf("machine ranges = %+v %+v", syms[0].Range, syms[0].SelectionRange)
	}
	if syms[1].Name != "default" || syms[2].Name != "init" || syms[2].Kind != symbolKindFunction {
		t.Errorf("symbols = %+v", syms)
	}
	if syms[2].Range.End != (Position{5, 3}) {
		t.Errorf("macro range = %+v", syms[2].Range)
	}
}

func TestSemanticTokens(t *testing.T) {
	src := "# hi\nmachine é login \"a b\"\nmacdef m\nl1\nl2\n\n"
	d := newDocument("", 0, src)
	got := d.semanticTokens()
	want := []uint32{
		0, 0, 4, tokenComment, 0,
		1, 0, 7, tokenKeyword, 0,
		0, 8, 1, tokenNamespace, 0, // é is one UTF-16 unit
		0, 2, 5, tokenKeyword, 0,
		0, 6, 5, tokenString, 0,
		1, 0, 6, tokenKeyword, 0,
		0, 7, 1, tokenFunction, 0,
		1, 0, 2, tokenMacro, 0,
		1, 0, 2, tokenMacro, 0,
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("tokens:\n got %v\nwant %v", got, want)
	}
}

func TestFormatting(t *testing.T) {
	d := newDocument("", 0, "machine a login la password pa\n")
	edits := d.formatting(nil)
	if len(edits) != 1 || edits[0].NewText != "machine a\n  login la\n  password pa\n" || edits[0].Range.End != (Position{1, 0}) {
		t.Errorf("edits = %+v", edits)
	}
	if got := newDocument("", 0, edits[0].NewText).formatting(nil); len(got) != 0 {
		t.Errorf("formatted file should need no edits: %+v", got)
	}
	if got := newDocument("", 0, "machine a password \"open").formatting(nil); len(got) != 0 {
		t.Errorf("broken file should not be formatted: %+v", got)
	}
}

func TestLineIndex(t *testing.T) {
	src := "a😀b\r\nxyz"
	x := newLineIndex(src)
	cases := []struct {
		offset int
		pos    Position
	}{
		{0, Position{0, 0}},
		{1, Position{0, 1}},
		{5, Position{0, 3}}, // the emoji is two UTF-16 units
		{8, Position{1, 0}},
		{len(src), Position{1, 3}},
	}
	for _, tc := range cases {
		if got := x.position(tc.offset); got != tc.pos {
			t.Errorf("position(%d) = %+v, want %+v", tc.offset, got, tc.pos)
		}
		if got := x.offset(tc.pos); got != tc.offset {
			t.Errorf("offset(%+v) = %d, want %d", tc.pos, got, tc.offset)
		}
	}
	if got := x.offset(Position{0, 99}); got != 6 {
		t.Errorf("offset past end of line = %d, want 6", got)
	}
}

// client drives a server over pipes.
type client struct {
	t      *testing.T
	in     *io.PipeWriter
	out    *bufio.Reader
	nextID int
}

func (c *client) send(method string, id *int, params any) {
	c.t.Helper()
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	if id != nil {
		msg["id"] = *id
	}
	if params != nil {
		msg["params"] = params
	}
	body, _ := json.Marshal(msg)
	if _, err := fmt.Fprintf(c.in, "Content-Length: %d\r\n\r\n%s", len(body), body); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) recv() map[string]json.RawMessage {
	c.t.Helper()
	headers, err := textproto.NewReader(c.out).ReadMIMEHeader()
	if err != nil {
		c.t.Fatal(err)
	}
	n, _ := strconv.Atoi(headers.Get("Content-Length"))
	body := make([]byte, n)
	if _, err := io.ReadFull(c.out, body); err != nil {
		c.t.Fatal(err)
	}
	var msg map[string]json.RawMessage
	if err := json.Unmarshal(body, &msg); err != nil {
		c.t.Fatal(err)
	}
	return msg
}

func (c *client) request(method string, params any) json.RawMessage {
	c.t.Helper()
	c.nextID++
	id := c.nextID
	c.send(method, &id, params)
	msg := c.recv()
	if string(msg["id"]) != strconv.Itoa(id) {
		c.t.Fatalf("%s: reply id %s, want %d", method, msg["id"], id)
	}
	if e, ok := msg["error"]; ok {
		c.t.Fatalf("%s: %s", method, e)
	}
	return msg["result"]
}

func TestServeSession(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- Serve(context.Background(), inR, outW, Options{Version: "test"})
		outW.Close()
	}()
	c := &client{t: t, in: inW, out: bufio.NewReader(outR)}

	var init struct {
		Capabilities map[string]json.RawMessage `json:"capabilities"`
		ServerInfo   struct{ Name, Version string }
	}
	if err := json.Unmarshal(c.request("initialize", map[string]any{"capabilities": map[string]any{}}), &init); err != nil {
		t.Fatal(err)
	}
	if init.ServerInfo.Name != "netrc" || init.ServerInfo.Version != "test" || init.Capabilities["semanticTokensProvider"] == nil {
		t.Fatalf("initialize = %+v", init)
	}
	c.send("initialized", nil, map[string]any{})

	uri := "file:///home/u/.netrc"
	c.send("textDocument/didOpen", nil, map[string]any{"textDocument": map[string]any{
		"uri": uri, "languageId": "netrc", "version": 1, "text": "machine a login la junk\n",
	}})
	var diags publishDiagnosticsParams
	msg := c.recv()
	if err := json.Unmarshal(msg["params"], &diags); err != nil || string(msg["method"]) != `"textDocument/publishDiagnostics"` {
		t.Fatalf("expected diagnostics, got %v", msg)
	}
	if len(diags.Diagnostics) != 1 || *diags.Version != 1 {
		t.Fatalf("diagnostics = %+v", diags)
	}

	c.send("textDocument/didChange", nil, map[string]any{
		"textDocument":   map[string]any{"uri": uri, "version": 2},
		"contentChanges": []map[string]any{{"text": "machine a login la password pa\n"}},
	})
	if err := json.Unmarshal(c.recv()["params"], &diags); err != nil || len(diags.Diagnostics) != 0 || *diags.Version != 2 {
		t.Fatalf("diagnostics after change = %+v", diags)
	}

	pos := map[string]any{"textDocument": map[string]any{"uri": uri}, "position": map[string]any{"line": 0, "character": 9}}
	if h := c.request("textDocument/hover", pos); !strings.Contains(string(h), "machine a") {
		t.Errorf("hover = %s", h)
	}
	if r := c.request("textDocument/completion", map[string]any{"textDocument": map[string]any{"uri": uri}, "position": map[string]any{"line": 1, "character": 0}}); !strings.Contains(string(r), `"label":"login"`) {
		t.Errorf("completion = %s", r)
	}
	doc := map[string]any{"textDocument": map[string]any{"uri": uri}}
	if r := c.request("textDocument/documentSymbol", doc); !strings.Contains(string(r), `"name":"a"`) {
		t.Errorf("symbols = %s", r)
	}
	if r := c.request("textDocument/semanticTokens/full", doc); !strings.Contains(string(r), `"data":[0,0,7,0,0`) {
		t.Errorf("semantic tokens = %s", r)
	}
	if r := c.request("textDocument/formatting", doc); !strings.Contains(string(r), `machine a\n  login la\n  password pa\n`) {
		t.Errorf("formatting = %s", r)
	}

	if r := c.request("workspace/symbol", map[string]any{"query": "a"}); !strings.Contains(string(r), `"name":"a"`) {
		t.Errorf("workspace symbols = %s", r)
	}

	c.nextID++
	id := c.nextID
	c.send("textDocument/moniker", &id, doc)
	if e := c.recv()["error"]; !strings.Contains(string(e), "-32601") {
		t.Errorf("unknown method error = %s", e)
	}

	c.send("textDocument/didClose", nil, doc)
	if err := json.Unmarshal(c.recv()["params"], &diags); err != nil || len(diags.Diagnostics) != 0 {
		t.Fatalf("diagnostics after close = %+v", diags)
	}

	if r := c.request("shutdown", nil); string(r) != "null" {
		t.Errorf("shutdown result = %s", r)
	}
	c.send("exit", nil, nil)
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not exit")
	}
}

func TestExitWithoutShutdown(t *testing.T) {
	in := "Content-Length: 33\r\n\r\n{\"jsonrpc\":\"2.0\",\"method\":\"exit\"}"
	err := Serve(context.Background(), strings.NewReader(in), io.Discard, Options{})
	if err != ErrExitWithoutShutdown {
		t.Errorf("Serve = %v", err)
	}
}
