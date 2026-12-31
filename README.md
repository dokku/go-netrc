# go-netrc [![Go Reference](https://pkg.go.dev/badge/github.com/dokku/go-netrc.svg)](https://pkg.go.dev/github.com/dokku/go-netrc) [![CI](https://github.com/dokku/go-netrc/actions/workflows/ci.yml/badge.svg)](https://github.com/dokku/go-netrc/actions/workflows/ci.yml)

A netrc parser for Go. This is a maintained fork of [jdx/go-netrc](https://github.com/jdx/go-netrc), which is archived.

```shell
go get github.com/dokku/go-netrc
```

## Usage

Getting credentials for a host.

```go
usr, err := user.Current()
n, err := netrc.Parse(filepath.Join(usr.HomeDir, ".netrc"))
fmt.Println(n.Machine("api.heroku.com").Get("password"))
```

`MachineOrDefault` falls back to the `default` entry when no machine matches, the way netrc clients look up credentials.

Setting credentials on a host.

```go
usr, err := user.Current()
n, err := netrc.Parse(filepath.Join(usr.HomeDir, ".netrc"))
n.Machine("api.heroku.com").Set("password", "newapikey")
n.Save()
```

`Save` replaces the file atomically with `0600` permissions and follows a symlink at the path instead of replacing it. Paths ending in `.gpg` are decrypted and encrypted with `gpg`.

## File format

Parsing follows the format described by [GNU inetutils](https://www.gnu.org/software/inetutils/manual/html_node/The-_002enetrc-file.html) and implemented by curl:

- Tokens are separated by spaces, tabs and newlines, which otherwise carry no meaning, so `machine m login l password p` on one line is the same as one property per line. `\r\n` line endings are supported.
- The keywords `machine`, `default`, `login`, `password`, `account` and `macdef` match case-insensitively. Machine names also match case-insensitively, as hostnames do.
- `login` and `password` take the next token as their value, whatever it looks like, so `password #secret` and `login machine` are values, not a comment or a new entry. `account` takes the next token unless it is `machine`, `default` or `macdef`.
- Where a keyword is expected, a token starting with `#` begins a comment that runs to the end of the line. Any other unknown token is ignored.
- When a machine or property appears more than once, the first one wins.
- Edits keep every byte of the file they don't touch, including comments, junk tokens and indentation. New properties use the indentation the entry already has.

Malformed input that can't be represented, such as an unterminated quoted string or `machine` with no name, returns an error wrapping `ErrInvalidNetrc`.

## Quoting

Values that contain whitespace, double quotes, or backslashes can be wrapped in double quotes:

```
machine example.com
  login alice
  password "my pass with spaces"
```

Inside a quoted value, `\n`, `\r` and `\t` decode to a newline, carriage return and tab, and any other escaped character stands for itself (`\"` is `"`, `\\` is `\`), as in curl 7.84+. `Get` returns the decoded value. `Set` and `AddMachine` quote values only when needed, so simple values are written bare and existing files round-trip unchanged.

Quoting is also how empty values are written: `Set("password", "")` writes `password ""`.

Older `.netrc` parsers may not recognize quoted values, so portability across tools varies.

## Macros

A `macdef` entry defines an ftp macro. Its name is on the `macdef` line, and its body runs from the next line to the first empty line. Nothing inside a body is parsed as netrc, so a body line starting with `machine` doesn't create a machine.

```go
for _, m := range n.Macros() {
	fmt.Println(m.Name, m.Body)
}
n.Macro("init")                     // nil when there is no such macro
err := n.SetMacro("init", "bin\n")  // adds the macro, or replaces its body
n.RemoveMacro("init")
```

`SetMacro` rejects a name that isn't a single word and a body containing an empty line, since an empty line would end the macro early.

## Syntax tree

The `ast` package parses a file into a lossless, editable tree. Printing an unmodified tree reproduces the source byte for byte, every node records its byte offset, and parsing recovers from syntax errors so tools still get a tree for a broken file.

```go
f, err := ast.Parse(src) // err is an ast.ErrorList; f is usable either way
for _, m := range f.Machines() {
	if p := m.Property("password"); p != nil && p.Value != nil {
		fmt.Println(m.NameText(), p.Value.Text(), p.Value.Pos())
	}
}
f.Machine("example.com").Property("login").Value.SetText("new-user")
ast.Format(f) // one property per line, a blank line between entries
fmt.Print(f.String())
```

`netrc.Netrc` is built on the same tree: `AST()` returns it and `FromAST` wraps one.

## Language server

The `lsp` package is a Language Server Protocol server for netrc files, with diagnostics (syntax errors, duplicate entries and properties, a misplaced or repeated `default`, properties outside an entry, unknown tokens, missing values and unterminated macros), keyword completion, hover, a document outline, semantic highlighting and formatting.

```go
err := lsp.Serve(ctx, os.Stdin, os.Stdout, lsp.Options{Version: version})
```

The [netrc](https://github.com/dokku/netrc) CLI serves it with `netrc lsp`.
