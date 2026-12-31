package netrc_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/dokku/go-netrc"
	. "gopkg.in/check.v1"
)

// SpecSuite covers how netrc files are parsed (GNU inetutils and curl
// behavior), edits on top of that, macros and saving.
type SpecSuite struct{}

var _ = Suite(&SpecSuite{})

func mustParse(c *C, contents string) *netrc.Netrc {
	n, err := netrc.ParseString(contents)
	c.Assert(err, IsNil)
	c.Assert(n.Render(), Equals, contents)
	return n
}

// Parsing

func (s *SpecSuite) TestOneLineEqualsMultiLine(c *C) {
	one := mustParse(c, "machine m login l password p account a\n")
	multi := mustParse(c, "machine m\n  login l\n  password p\n  account a\n")
	for _, key := range []string{"login", "password", "account"} {
		c.Check(one.Machine("m").Get(key), Equals, multi.Machine("m").Get(key))
	}
	c.Check(one.Machine("m").Get("account"), Equals, "a")
}

func (s *SpecSuite) TestCRLF(c *C) {
	n := mustParse(c, "machine m\r\n  login l\r\n  password p\r\n")
	m := n.Machine("m")
	c.Check(m.Get("login"), Equals, "l")
	c.Check(m.Get("password"), Equals, "p")
	m.Set("account", "a")
	n.AddMachine("n", "ln", "pn")
	c.Check(n.Render(), Equals, "machine m\r\n  login l\r\n  password p\r\n  account a\r\nmachine n\r\n  login ln\r\n  password pn\r\n")
}

func (s *SpecSuite) TestKeywordsAreCaseInsensitive(c *C) {
	n := mustParse(c, "MACHINE m\n  Login l\n  PassWord p\n")
	m := n.Machine("m")
	c.Assert(m, NotNil)
	c.Check(m.Get("login"), Equals, "l")
	c.Check(m.Get("PASSWORD"), Equals, "p")
	m.Set("password", "new")
	c.Check(n.Render(), Equals, "MACHINE m\n  Login l\n  PassWord new\n")
}

func (s *SpecSuite) TestCommentsInKeywordPosition(c *C) {
	n := mustParse(c, "# top\nmachine m login l # same line\n  # own line\n  password p\n")
	c.Check(n.Machine("m").Get("login"), Equals, "l")
	c.Check(n.Machine("m").Get("password"), Equals, "p")
}

func (s *SpecSuite) TestHashLeadingValueFromFile(c *C) {
	n := mustParse(c, "machine m\n  login l\n  password #notacomment\n")
	m := n.Machine("m")
	c.Check(m.Get("password"), Equals, "#notacomment")
	m.Set("password", "plain")
	c.Check(n.Render(), Equals, "machine m\n  login l\n  password plain\n")
}

func (s *SpecSuite) TestKeywordAsValue(c *C) {
	n := mustParse(c, "machine m login machine password default\n")
	c.Check(len(n.Machines()), Equals, 1)
	c.Check(n.Machine("m").Get("login"), Equals, "machine")
	c.Check(n.Machine("m").Get("password"), Equals, "default")
}

func (s *SpecSuite) TestBarePasswordTakesNextToken(c *C) {
	// Like curl and Python's netrc, a password with no value on its line takes
	// the next token, even a keyword.
	f, err := netrc.Parse("./examples/emptypassword.netrc")
	c.Assert(err, IsNil)
	c.Check(len(f.Machines()), Equals, 1)
	c.Check(f.Machine("api.heroku.com").Get("password"), Equals, "machine")
	body, _ := os.ReadFile(f.Path)
	c.Check(f.Render(), Equals, string(body))
}

func (s *SpecSuite) TestAccountDoesNotSwallowEntryKeywords(c *C) {
	n := mustParse(c, "machine m account\nmachine n login l password p\n")
	c.Check(len(n.Machines()), Equals, 2)
	c.Check(n.Machine("m").Get("account"), Equals, "")
	c.Check(n.Machine("n").Get("login"), Equals, "l")
}

func (s *SpecSuite) TestJunkIsIgnored(c *C) {
	n := mustParse(c, "machine m login l junk password p\n")
	c.Check(n.Machine("m").Get("password"), Equals, "p")
}

func (s *SpecSuite) TestDuplicateKeysFirstWins(c *C) {
	n := mustParse(c, "machine m login a login b\n")
	c.Check(n.Machine("m").Get("login"), Equals, "a")
	n.Machine("m").Set("login", "c")
	c.Check(n.Render(), Equals, "machine m login c login b\n")
}

func (s *SpecSuite) TestDanglingKey(c *C) {
	n := mustParse(c, "machine m\n  login l\n  password")
	c.Check(n.Machine("m").Get("password"), Equals, "")
	n.Machine("m").Set("password", "p")
	c.Check(n.Render(), Equals, "machine m\n  login l\n  password p")
}

func (s *SpecSuite) TestAppendAfterDanglingKey(c *C) {
	n := mustParse(c, "machine m\n  login l\n  password")
	n.AddMachine("n", "ln", "pn")
	c.Check(n.Render(), Equals, "machine m\n  login l\n  password \"\"\nmachine n\n  login ln\n  password pn\n")
	round := mustParse(c, n.Render())
	c.Check(round.Machine("m").Get("password"), Equals, "")
	c.Check(round.Machine("n").Get("password"), Equals, "pn")
}

func (s *SpecSuite) TestQuotedValues(c *C) {
	n := mustParse(c, `machine "my host" login "a b" password "x\"y\\z\n\q"`+"\n")
	m := n.Machine("my host")
	c.Assert(m, NotNil)
	c.Check(m.Get("login"), Equals, "a b")
	c.Check(m.Get("password"), Equals, "x\"y\\z\nq")
}

func (s *SpecSuite) TestUnterminatedQuote(c *C) {
	_, err := netrc.ParseString("machine m login \"oops\npassword p\n")
	c.Check(errors.Is(err, netrc.ErrInvalidNetrc), Equals, true)
}

func (s *SpecSuite) TestMachineWithoutName(c *C) {
	for _, contents := range []string{"machine", "machine   \n", "machine m\nmachine"} {
		_, err := netrc.ParseString(contents)
		c.Check(errors.Is(err, netrc.ErrInvalidNetrc), Equals, true, Commentf("%q", contents))
	}
}

func (s *SpecSuite) TestMachineLookupIgnoresCase(c *C) {
	n := mustParse(c, "machine Example.COM login l password p\n")
	c.Assert(n.Machine("example.com"), NotNil)
	n.RemoveMachine("EXAMPLE.com")
	c.Check(n.Render(), Equals, "")
}

func (s *SpecSuite) TestMachineOrDefault(c *C) {
	n := mustParse(c, "machine m login l password p\ndefault login dl password dp\n")
	c.Check(n.MachineOrDefault("m").Get("login"), Equals, "l")
	c.Check(n.MachineOrDefault("other").Get("login"), Equals, "dl")
	c.Check(mustParse(c, "machine m login l\n").MachineOrDefault("other"), IsNil)
}

// Limits

func (s *SpecSuite) TestLongValue(c *C) {
	long := strings.Repeat("x", 100*1024)
	path := filepath.Join(c.MkDir(), ".netrc")
	c.Assert(os.WriteFile(path, []byte("machine m\n  login l\n  password "+long+"\n"), 0600), IsNil)
	n, err := netrc.Parse(path)
	c.Assert(err, IsNil)
	c.Check(n.Machine("m").Get("password"), Equals, long)
	c.Assert(n.Save(), IsNil)
	body, _ := os.ReadFile(path)
	c.Check(string(body), Equals, "machine m\n  login l\n  password "+long+"\n")
}

func (s *SpecSuite) TestReadErrorIsReturned(c *C) {
	_, err := netrc.Parse(c.MkDir())
	c.Check(err, NotNil)
}

func (s *SpecSuite) TestEmptyValues(c *C) {
	n := netrc.New(filepath.Join(c.MkDir(), ".netrc"))
	n.AddMachine("m", "", "")
	n.Machine("m").Set("account", "")
	c.Check(n.Render(), Equals, "machine m\n  login \"\"\n  password \"\"\n  account \"\"\n")
	round := mustParse(c, n.Render())
	m := round.Machine("m")
	c.Check(m.Get("login"), Equals, "")
	c.Check(m.Get("password"), Equals, "")
	m.Set("password", "p")
	c.Check(round.Render(), Equals, "machine m\n  login \"\"\n  password p\n  account \"\"\n")
}

// Macros

func (s *SpecSuite) TestMacrosAreNotParsedAsEntries(c *C) {
	f, err := netrc.Parse("./examples/macdef.netrc")
	c.Assert(err, IsNil)
	body, _ := os.ReadFile(f.Path)
	c.Check(f.Render(), Equals, string(body))

	c.Check(f.Machine("notamachine"), IsNil)
	c.Check(len(f.Machines()), Equals, 2)
	c.Check(f.Machine("m").Get("login"), Equals, "l")
	c.Check(f.Machine("default").Get("login"), Equals, "anon")

	macros := f.Macros()
	c.Assert(len(macros), Equals, 2)
	c.Check(macros[0].Name, Equals, "init")
	c.Check(macros[0].Body, Equals, "machine notamachine login x\nbin\n")
	c.Check(macros[1].Name, Equals, "upload")
	c.Check(macros[1].Body, Equals, "  put file\nlogin notalogin\n")
}

func (s *SpecSuite) TestGoodMacros(c *C) {
	f, err := netrc.Parse("./examples/good.netrc")
	c.Assert(err, IsNil)
	c.Check(f.Macro("allput").Body, Equals, "put src/*\n")
	c.Check(f.Macro("allput2").Body, Equals, "  put src/*\nput src2/*\n")
	c.Check(f.Machine("ray").Get("login"), Equals, "demo")
	c.Check(f.Machine("weirdlogin").Get("password"), Equals, "pass#pass")
}

func (s *SpecSuite) TestSetMacro(c *C) {
	n := mustParse(c, "machine m login l password p\n")
	c.Assert(n.SetMacro("init", "bin\nput x"), IsNil)
	c.Check(n.Render(), Equals, "machine m login l password p\nmacdef init\nbin\nput x\n\n")
	c.Assert(n.SetMacro("init", "ascii\n"), IsNil)
	c.Check(n.Macro("init").Body, Equals, "ascii\n")
	c.Check(n.Render(), Equals, "machine m login l password p\nmacdef init\nascii\n\n")

	round := mustParse(c, n.Render())
	c.Check(round.Macro("init").Body, Equals, "ascii\n")
	c.Check(round.Machine("m").Get("password"), Equals, "p")

	round.RemoveMacro("init")
	c.Check(round.Render(), Equals, "machine m login l password p\n")
}

func (s *SpecSuite) TestSetEmptyMacro(c *C) {
	n := netrc.New("")
	c.Assert(n.SetMacro("noop", ""), IsNil)
	c.Check(n.Render(), Equals, "macdef noop\n\n")
	c.Check(mustParse(c, n.Render()).Macro("noop").Body, Equals, "")
}

func (s *SpecSuite) TestSetMacroValidation(c *C) {
	n := netrc.New("")
	c.Check(n.SetMacro("", "x"), NotNil)
	c.Check(n.SetMacro("two words", "x"), NotNil)
	c.Check(n.SetMacro("m", "a\n\nb"), NotNil)
	c.Check(n.SetMacro("m", "a\n\r\nb"), NotNil)
	c.Check(n.SetMacro("m", "\nb"), NotNil)
	c.Check(n.Render(), Equals, "")
}

func (s *SpecSuite) TestAppendAfterUnterminatedMacro(c *C) {
	n := mustParse(c, "macdef a\nfoo")
	n.AddMachine("m", "l", "p")
	c.Check(n.Render(), Equals, "macdef a\nfoo\n\nmachine m\n  login l\n  password p\n")
	round := mustParse(c, n.Render())
	c.Check(round.Macro("a").Body, Equals, "foo\n")
	c.Check(round.Machine("m").Get("login"), Equals, "l")
}

func (s *SpecSuite) TestMacroEndsMachineEntry(c *C) {
	// As in curl, properties after a macro do not belong to the machine
	// before it.
	n := mustParse(c, "machine m login l\nmacdef x\nbody\n\npassword stray\n")
	m := n.Machine("m")
	c.Check(m.Get("password"), Equals, "")
	m.Set("password", "p")
	c.Check(n.Render(), Equals, "machine m login l\n  password p\nmacdef x\nbody\n\npassword stray\n")
}

// Editing

func (s *SpecSuite) TestCommentAboveMachineMovesWithIt(c *C) {
	contents := "machine a\n  login la\n  password pa\n\n# about b\nmachine b\n  login lb\n  password pb\n"
	n := mustParse(c, contents)
	n.RemoveMachine("a")
	c.Check(n.Render(), Equals, "# about b\nmachine b\n  login lb\n  password pb\n")

	n = mustParse(c, contents)
	n.RemoveMachine("b")
	c.Check(n.Render(), Equals, "machine a\n  login la\n  password pa\n\n")
}

func (s *SpecSuite) TestSameLineCommentStays(c *C) {
	n := mustParse(c, "machine a login la password pa # about a\nmachine b login lb password pb\n")
	n.RemoveMachine("b")
	c.Check(n.Render(), Equals, "machine a login la password pa # about a\n")
}

func (s *SpecSuite) TestSetBeforeBlankLines(c *C) {
	n := mustParse(c, "machine a\n  login la\n  password pa\n\nmachine b\n  login lb\n")
	n.Machine("a").Set("account", "x")
	c.Check(n.Render(), Equals, "machine a\n  login la\n  password pa\n  account x\n\nmachine b\n  login lb\n")
}

func (s *SpecSuite) TestUnset(c *C) {
	n := mustParse(c, "machine a\n  login la\n  account x\n  password pa\nmachine b login lb account y password pb\n")
	n.Machine("a").Unset("account")
	n.Machine("b").Unset("ACCOUNT")
	c.Check(n.Render(), Equals, "machine a\n  login la\n  password pa\nmachine b login lb password pb\n")
	n.Machine("a").Unset("missing")
	c.Check(mustParse(c, n.Render()).Machine("a").Get("password"), Equals, "pa")
}

// Saving

func (s *SpecSuite) TestSaveFollowsSymlink(c *C) {
	dir := c.MkDir()
	real := filepath.Join(dir, "real.netrc")
	link := filepath.Join(dir, ".netrc")
	c.Assert(os.WriteFile(real, []byte("machine m login l password p\n"), 0600), IsNil)
	c.Assert(os.Symlink(real, link), IsNil)

	n, err := netrc.Parse(link)
	c.Assert(err, IsNil)
	n.Machine("m").Set("password", "new")
	c.Assert(n.Save(), IsNil)

	info, err := os.Lstat(link)
	c.Assert(err, IsNil)
	c.Check(info.Mode()&os.ModeSymlink != 0, Equals, true)
	body, _ := os.ReadFile(real)
	c.Check(string(body), Equals, "machine m login l password new\n")
}

func (s *SpecSuite) TestSaveSetsPermissionsAndLeavesNoTempFiles(c *C) {
	dir := c.MkDir()
	path := filepath.Join(dir, ".netrc")
	c.Assert(os.WriteFile(path, []byte("machine m login l password p\n"), 0644), IsNil)
	n, err := netrc.Parse(path)
	c.Assert(err, IsNil)
	c.Assert(n.Save(), IsNil)

	info, err := os.Stat(path)
	c.Assert(err, IsNil)
	c.Check(info.Mode().Perm(), Equals, os.FileMode(0600))
	entries, err := os.ReadDir(dir)
	c.Assert(err, IsNil)
	c.Check(len(entries), Equals, 1)
}

func (s *SpecSuite) TestGpgDecryptFailureIsAnError(c *C) {
	// Nobody running the tests holds the key good.netrc.gpg was encrypted
	// with, so decryption must fail rather than yield an empty file that a
	// later Save would write back.
	_, err := netrc.Parse("./examples/good.netrc.gpg")
	c.Check(err, NotNil)
}
