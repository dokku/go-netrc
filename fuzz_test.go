package netrc_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dokku/go-netrc"
)

// FuzzRoundTrip checks that parsing never panics, that any input which parses
// renders back byte for byte, and that edits leave a file that still parses.
func FuzzRoundTrip(f *testing.F) {
	paths, _ := filepath.Glob("examples/*.netrc")
	for _, p := range paths {
		if b, err := os.ReadFile(p); err == nil {
			f.Add(string(b))
		}
	}
	f.Add("machine m login \"a b\" password #x account\nmacdef init\nbin\n\ndefault login d")
	f.Fuzz(func(t *testing.T, contents string) {
		n, err := netrc.ParseString(contents)
		if err != nil {
			return
		}
		if got := n.Render(); got != contents {
			t.Fatalf("render mismatch:\n got %q\nwant %q", got, contents)
		}
		for _, m := range n.Machines() {
			m.Set("password", "new pass")
			m.Set("account", "")
		}
		n.AddMachine("fuzz.example.com", "l", "p")
		_ = n.SetMacro("fuzz", "bin")
		edited, err := netrc.ParseString(n.Render())
		if err != nil {
			t.Fatalf("edited file no longer parses: %v\n%q", err, n.Render())
		}
		if m := edited.Machine("fuzz.example.com"); m == nil || m.Get("password") != "p" {
			t.Fatalf("added machine lost after edit:\n%q", n.Render())
		}
		if m := edited.Macro("fuzz"); m == nil || m.Body != "bin\n" {
			t.Fatalf("added macro lost after edit:\n%q", n.Render())
		}
	})
}
