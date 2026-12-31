package ast_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dokku/go-netrc/ast"
)

const sample = `# credentials
machine example.com
  login alice # who
  password "s3 cret"
macdef init
bin

default login anon password me
`

func mustParse(t *testing.T, src string) *ast.File {
	t.Helper()
	f, err := ast.Parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got := f.String(); got != src {
		t.Fatalf("round trip:\n got %q\nwant %q", got, src)
	}
	return f
}

func TestTreeShape(t *testing.T) {
	f := mustParse(t, sample)
	if len(f.Entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(f.Entries))
	}
	m := f.Entries[0].(*ast.Machine)
	if m.NameText() != "example.com" || m.IsDefault() {
		t.Errorf("machine = %q default=%v", m.NameText(), m.IsDefault())
	}
	props := m.Properties()
	if len(props) != 2 || props[0].Key.Name() != "login" || props[1].Value.Text() != "s3 cret" || !props[1].Value.Quoted() {
		t.Errorf("properties = %#v", props)
	}
	var comments []string
	for _, n := range m.Body {
		if tr, ok := n.(*ast.Trivia); ok && tr.Kind == ast.Comment {
			comments = append(comments, tr.Text)
		}
	}
	if fmt.Sprint(comments) != "[# who]" {
		t.Errorf("comments = %v", comments)
	}
	mac := f.Entries[1].(*ast.Macro)
	if mac.NameText() != "init" || mac.Body() != "bin\n" || !mac.Terminated() {
		t.Errorf("macro = %q %q %v", mac.NameText(), mac.Body(), mac.Terminated())
	}
	d := f.Entries[2].(*ast.Machine)
	if !d.IsDefault() || d.Property("LOGIN").Value.Text() != "anon" {
		t.Errorf("default = %q", ast.Print(d))
	}
	if f.Header[0].(*ast.Trivia).Text != "# credentials" {
		t.Errorf("header = %#v", f.Header)
	}
}

// checkOffsets verifies that every parsed node's offsets cover its text.
func checkOffsets(t *testing.T, src string, f *ast.File) {
	t.Helper()
	var check func(n ast.Node)
	check = func(n ast.Node) {
		if n.Pos() < 0 {
			return
		}
		if got := src[n.Pos():n.End()]; got != ast.Print(n) && !hasLeading(n) {
			t.Errorf("%T at %d: source %q, printed %q", n, n.Pos(), got, ast.Print(n))
		}
	}
	for _, n := range f.Header {
		check(n)
	}
	for _, e := range f.Entries {
		switch e := e.(type) {
		case *ast.Machine:
			check(e.Keyword)
			if e.Name != nil {
				check(e.Name)
			}
			for _, n := range e.Body {
				check(n)
				if p, ok := n.(*ast.Property); ok {
					check(p.Key)
					if p.Value != nil {
						check(p.Value)
					}
				}
			}
		case *ast.Macro:
			check(e.Keyword)
			if e.ContentOffset >= 0 && src[e.ContentOffset:e.ContentOffset+len(e.Content)] != e.Content {
				t.Errorf("macro content offset %d wrong", e.ContentOffset)
			}
		}
	}
}

// hasLeading reports whether an entry's printed form includes leading
// comments that sit before its Pos.
func hasLeading(n ast.Node) bool {
	switch n := n.(type) {
	case *ast.Machine:
		return len(n.Leading) > 0
	case *ast.Macro:
		return len(n.Leading) > 0
	}
	return false
}

func TestOffsets(t *testing.T) {
	f := mustParse(t, sample)
	checkOffsets(t, sample, f)
	m := f.Machines()[0]
	if got := sample[m.Name.Pos():m.Name.End()]; got != "example.com" {
		t.Errorf("name span = %q", got)
	}
}

func TestErrorRecovery(t *testing.T) {
	src := "machine a login l\nmachine b password \"unterminated\n"
	f, err := ast.Parse(src)
	var list ast.ErrorList
	if !errors.As(err, &list) || len(list) != 1 {
		t.Fatalf("err = %v", err)
	}
	if list[0].Offset != strings.Index(src, `"`) || list[0].End != len(src) {
		t.Errorf("error span = %d-%d", list[0].Offset, list[0].End)
	}
	if !strings.HasPrefix(list[0].Error(), "line 2:") {
		t.Errorf("message = %q", list[0].Error())
	}
	if f.String() != src || len(f.Machines()) != 2 {
		t.Errorf("recovered tree = %q, %d machines", f.String(), len(f.Machines()))
	}

	f, err = ast.Parse("machine a login l\nmachine  ")
	if err == nil || f.Machines()[1].Name != nil {
		t.Errorf("nameless machine: err=%v", err)
	}
}

func TestDirectEdits(t *testing.T) {
	f := mustParse(t, "machine m\n  login l\n  password p\n  account a\n")
	m := f.Machines()[0]

	m.Property("password").Value.SetText("new pass")
	m.Keyword.Text = "MACHINE"
	// Body is [ws, login, ws, password, ws, account, ws]: drop the account
	// and the indentation before it.
	if p, ok := m.Body[5].(*ast.Property); !ok || p.Key.Name() != "account" {
		t.Fatalf("unexpected body layout: %#v", m.Body)
	}
	m.Body = append(m.Body[:4], m.Body[6:]...)
	if err := m.SetName("renamed.example.com"); err != nil {
		t.Fatal(err)
	}

	want := "MACHINE renamed.example.com\n  login l\n  password \"new pass\"\n"
	if got := f.String(); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
	if f.Default() != nil {
		t.Errorf("unexpected default entry")
	}
	if f.AddDefault().SetName("x") == nil {
		t.Errorf("SetName on the default entry should fail")
	}
}

func TestAddAndRemove(t *testing.T) {
	f := mustParse(t, "machine a login la password pa")
	b := f.AddMachine("b")
	b.Set("login", "lb")
	if _, err := f.AddMacro("init", "bin"); err != nil {
		t.Fatal(err)
	}
	d := f.AddDefault()
	d.Set("login", "anon")
	want := "machine a login la password pa\nmachine b\n  login lb\nmacdef init\nbin\n\ndefault\n  login anon\n"
	if got := f.String(); got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	f.Remove(b)
	f.Remove(f.Macro("init"))
	want = "machine a login la password pa\ndefault\n  login anon\n"
	if got := f.String(); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestFormat(t *testing.T) {
	cases := []struct{ in, want string }{
		{
			"machine a login la password pa account x\nmachine b login lb password pb\n",
			"machine a\n  login la\n  password pa\n  account x\n\nmachine b\n  login lb\n  password pb\n",
		},
		{
			"# top\nMACHINE a # about a\n\tLOGIN la   # who\n# about b\n\n\nmachine b\n    login lb",
			"# top\nmachine a # about a\n  login la # who\n\n# about b\nmachine b\n  login lb\n",
		},
		{
			"machine a login la junk password pa\nmacdef init\n  keep   this\n\ndefault login d\n",
			"machine a\n  login la\n  junk\n  password pa\n\nmacdef init\n  keep   this\n\ndefault\n  login d\n",
		},
		{
			"machine a\r\n login la\r\n",
			"machine a\r\n  login la\r\n",
		},
		{
			"machine m login l\nmacdef x\nbody\n\npassword stray\nmachine n login ln\n",
			"machine m\n  login l\n\nmacdef x\nbody\n\npassword stray\n\nmachine n\n  login ln\n",
		},
	}
	for _, tc := range cases {
		f := mustParse(t, tc.in)
		ast.Format(f)
		if got := f.String(); got != tc.want {
			t.Errorf("format %q:\n got %q\nwant %q", tc.in, got, tc.want)
		}
	}
}

// summary describes what a netrc file means, ignoring layout.
func summary(f *ast.File) string {
	var b strings.Builder
	describe := func(nodes []ast.Node) {
		for _, n := range nodes {
			switch n := n.(type) {
			case *ast.Property:
				v := "<none>"
				if n.Value != nil {
					v = n.Value.Raw
				}
				fmt.Fprintf(&b, " %s=%s", n.Key.Name(), v)
			case *ast.Trivia:
				if n.Kind != ast.Whitespace {
					fmt.Fprintf(&b, " %s:%s", n.Kind, n.Text)
				}
			}
		}
	}
	describe(f.Header)
	for _, e := range f.Entries {
		switch e := e.(type) {
		case *ast.Machine:
			name := "<none>"
			if e.Name != nil {
				name = e.Name.Raw
			}
			fmt.Fprintf(&b, "\n%s %s:", e.Keyword.Name(), name)
			describe(e.Leading)
			describe(e.Body)
		case *ast.Macro:
			fmt.Fprintf(&b, "\nmacdef %s %q:", e.NameText(), e.Body())
			describe(e.Leading)
			describe(e.Trailing)
		}
	}
	return b.String()
}

func FuzzFormat(f *testing.F) {
	paths, _ := filepath.Glob("../examples/*.netrc")
	for _, p := range paths {
		if b, err := os.ReadFile(p); err == nil {
			f.Add(string(b))
		}
	}
	f.Add(sample)
	f.Fuzz(func(t *testing.T, src string) {
		file, err := ast.Parse(src)
		if file.String() != src {
			t.Fatalf("round trip failed for %q", src)
		}
		if err != nil {
			return
		}
		checkOffsets(t, src, file)
		before := summary(file)
		ast.Format(file)
		once := file.String()
		reparsed, err := ast.Parse(once)
		if err != nil {
			t.Fatalf("formatted file does not parse: %v\n%q", err, once)
		}
		if after := summary(reparsed); after != before {
			t.Fatalf("format changed meaning:\nsrc  %q\nfmt  %q\nbefore %s\nafter  %s", src, once, before, after)
		}
		ast.Format(reparsed)
		if twice := reparsed.String(); twice != once {
			t.Fatalf("format not idempotent:\nonce  %q\ntwice %q", once, twice)
		}
	})
}
