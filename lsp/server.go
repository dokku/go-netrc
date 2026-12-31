// Package lsp is a Language Server Protocol server for netrc files.
//
// It offers pushed and pulled diagnostics with quick fixes, completion,
// hover, signature help, go to definition, references, document highlights,
// rename, a document outline, workspace symbols, folding, selection ranges,
// semantic highlighting, inlay hints, document links, refactorings and
// document, range and on-type formatting, built on the ast package. Serve
// runs it over any reader and writer, typically standard input and output:
//
//	err := lsp.Serve(ctx, os.Stdin, os.Stdout, lsp.Options{Version: version})
package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
)

// Options configure the server.
type Options struct {
	// Name and Version are reported to the client. Name defaults to "netrc".
	Name    string
	Version string
}

type server struct {
	conn        *conn
	opts        Options
	docs        map[string]*document
	initialized bool
	shutdown    bool

	// Negotiated with the client in initialize.
	encoding string
	pull     bool // the client pulls diagnostics

	// resultIDs counts document versions for pull diagnostics and
	// semantic token deltas.
	resultIDs int
	results   map[string]string   // uri -> diagnostics result id
	tokens    map[string]tokenSet // uri -> last semantic tokens sent
}

type tokenSet struct {
	id   string
	data []uint32
}

// ErrExitWithoutShutdown is returned by Serve when the client sends exit
// before shutdown, which the protocol treats as an abnormal exit.
var ErrExitWithoutShutdown = errors.New("exit received before shutdown")

// Serve runs the server until the client sends exit, the input ends or ctx
// is cancelled. It returns nil after a clean shutdown and exit.
func Serve(ctx context.Context, in io.Reader, out io.Writer, opts Options) error {
	if opts.Name == "" {
		opts.Name = "netrc"
	}
	s := &server{
		conn:     newConn(in, out),
		opts:     opts,
		docs:     map[string]*document{},
		encoding: encodingUTF16,
		results:  map[string]string{},
		tokens:   map[string]tokenSet{},
	}

	type result struct {
		msg *message
		err error
	}
	msgs := make(chan result)
	go func() {
		for {
			msg, err := s.conn.read()
			select {
			case msgs <- result{msg, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case r := <-msgs:
			if r.err != nil {
				if errors.Is(r.err, io.EOF) {
					return nil
				}
				return r.err
			}
			done, err := s.handle(r.msg)
			if err != nil {
				return err
			}
			if done {
				if !s.shutdown {
					return ErrExitWithoutShutdown
				}
				return nil
			}
		}
	}
}

// handle processes one message. It reports true when the client sent exit.
func (s *server) handle(msg *message) (bool, error) {
	if msg.Error != nil && msg.Method == "" {
		return false, s.conn.replyError(msg.ID, msg.Error.Code, msg.Error.Message)
	}
	isRequest := msg.ID != nil

	switch msg.Method {
	case "exit":
		return true, nil
	case "initialize":
		var p initializeParams
		_ = json.Unmarshal(msg.Params, &p)
		for _, enc := range p.Capabilities.General.PositionEncodings {
			if enc == encodingUTF8 || enc == encodingUTF16 || enc == encodingUTF32 {
				s.encoding = enc
				break
			}
		}
		s.pull = p.Capabilities.TextDocument.Diagnostic != nil
		s.initialized = true
		return false, s.conn.reply(msg.ID, s.capabilities())
	case "initialized", "$/cancelRequest", "$/setTrace", "workspace/didChangeConfiguration",
		"textDocument/didSave", "textDocument/willSave":
		return false, nil
	case "shutdown":
		s.shutdown = true
		return false, s.conn.reply(msg.ID, nil)
	}

	if !s.initialized {
		if isRequest {
			return false, s.conn.replyError(msg.ID, codeNotInitialized, "server not initialized")
		}
		return false, nil
	}
	if s.shutdown && isRequest {
		return false, s.conn.replyError(msg.ID, codeInvalidRequest, "server is shutting down")
	}

	switch msg.Method {
	case "textDocument/didOpen":
		var p didOpenParams
		if json.Unmarshal(msg.Params, &p) != nil {
			return false, nil
		}
		return false, s.update(newDocumentEnc(p.TextDocument.URI, p.TextDocument.Version, p.TextDocument.Text, s.encoding))
	case "textDocument/didChange":
		var p didChangeParams
		if json.Unmarshal(msg.Params, &p) != nil {
			return false, nil
		}
		text := ""
		if d, ok := s.docs[p.TextDocument.URI]; ok {
			text = d.text
		}
		for _, c := range p.ContentChanges {
			if c.Range == nil {
				text = c.Text
				continue
			}
			idx := newLineIndexEnc(text, s.encoding)
			start, end := idx.offset(c.Range.Start), idx.offset(c.Range.End)
			if start > end {
				start, end = end, start
			}
			text = text[:start] + c.Text + text[end:]
		}
		return false, s.update(newDocumentEnc(p.TextDocument.URI, p.TextDocument.Version, text, s.encoding))
	case "textDocument/didClose":
		var p didCloseParams
		if json.Unmarshal(msg.Params, &p) != nil {
			return false, nil
		}
		delete(s.docs, p.TextDocument.URI)
		delete(s.results, p.TextDocument.URI)
		delete(s.tokens, p.TextDocument.URI)
		if s.pull {
			return false, nil
		}
		return false, s.conn.notify("textDocument/publishDiagnostics", publishDiagnosticsParams{URI: p.TextDocument.URI, Diagnostics: []Diagnostic{}})
	case "textDocument/completion":
		d, offset, err := s.positionParams(msg)
		if d == nil {
			return false, err
		}
		return false, s.conn.reply(msg.ID, d.completion(offset))
	case "textDocument/hover":
		d, offset, err := s.positionParams(msg)
		if d == nil {
			return false, err
		}
		if h := d.hover(offset); h != nil {
			return false, s.conn.reply(msg.ID, h)
		}
		return false, s.conn.reply(msg.ID, nil)
	case "textDocument/documentSymbol":
		d, err := s.documentParams(msg)
		if d == nil {
			return false, err
		}
		return false, s.conn.reply(msg.ID, d.symbols())
	case "textDocument/semanticTokens/full":
		d, err := s.documentParams(msg)
		if d == nil {
			return false, err
		}
		return false, s.conn.reply(msg.ID, s.fullTokens(d))
	case "textDocument/semanticTokens/full/delta":
		var p semanticTokensDeltaParams
		d, err := s.decodeDocument(msg, &p)
		if d == nil {
			return false, err
		}
		prev, ok := s.tokens[d.uri]
		if !ok || prev.id != p.PreviousResultID {
			return false, s.conn.reply(msg.ID, s.fullTokens(d))
		}
		next := s.fullTokens(d)
		return false, s.conn.reply(msg.ID, semanticTokensDelta{ResultID: next.ResultID, Edits: tokenEdits(prev.data, next.Data)})
	case "textDocument/semanticTokens/range":
		var p rangeParams
		d, err := s.decodeDocument(msg, &p)
		if d == nil {
			return false, err
		}
		start, end := d.index.offset(p.Range.Start), d.index.offset(p.Range.End)
		return false, s.conn.reply(msg.ID, semanticTokens{Data: d.semanticTokensRange(start, end)})
	case "textDocument/formatting", "textDocument/rangeFormatting", "textDocument/rangesFormatting":
		var p formattingParams
		d, err := s.decodeDocument(msg, &p)
		if d == nil {
			return false, err
		}
		ranges := p.Ranges
		if p.Range != nil {
			ranges = append(ranges, *p.Range)
		}
		if msg.Method == "textDocument/formatting" {
			return false, s.conn.reply(msg.ID, d.formatting(p.Options))
		}
		return false, s.conn.reply(msg.ID, d.rangeFormatting(p.Options, ranges))
	case "textDocument/onTypeFormatting":
		var p onTypeFormattingParams
		d, err := s.decodeDocument(msg, &p)
		if d == nil {
			return false, err
		}
		return false, s.conn.reply(msg.ID, d.onTypeFormatting(d.index.offset(p.Position), p.Ch, p.Options))
	case "textDocument/signatureHelp":
		d, offset, err := s.positionParams(msg)
		if d == nil {
			return false, err
		}
		if h := d.signatureHelp(offset); h != nil {
			return false, s.conn.reply(msg.ID, h)
		}
		return false, s.conn.reply(msg.ID, nil)
	case "textDocument/definition", "textDocument/declaration":
		d, offset, err := s.positionParams(msg)
		if d == nil {
			return false, err
		}
		return false, s.conn.reply(msg.ID, d.definition(offset))
	case "textDocument/references":
		var p referenceParams
		d, err := s.decodeDocument(msg, &p)
		if d == nil {
			return false, err
		}
		return false, s.conn.reply(msg.ID, s.references(d, d.index.offset(p.Position), p.Context.IncludeDeclaration))
	case "textDocument/documentHighlight":
		d, offset, err := s.positionParams(msg)
		if d == nil {
			return false, err
		}
		return false, s.conn.reply(msg.ID, d.highlights(offset))
	case "textDocument/prepareRename":
		d, offset, err := s.positionParams(msg)
		if d == nil {
			return false, err
		}
		r, rerr := d.prepareRename(offset)
		if rerr != nil {
			return false, s.conn.replyError(msg.ID, codeRequestFailed, rerr.Error())
		}
		return false, s.conn.reply(msg.ID, r)
	case "textDocument/rename":
		var p renameParams
		d, err := s.decodeDocument(msg, &p)
		if d == nil {
			return false, err
		}
		edit, rerr := d.rename(d.index.offset(p.Position), p.NewName)
		if rerr != nil {
			return false, s.conn.replyError(msg.ID, codeRequestFailed, rerr.Error())
		}
		return false, s.conn.reply(msg.ID, edit)
	case "textDocument/codeAction":
		var p codeActionParams
		d, err := s.decodeDocument(msg, &p)
		if d == nil {
			return false, err
		}
		start, end := d.index.offset(p.Range.Start), d.index.offset(p.Range.End)
		return false, s.conn.reply(msg.ID, d.codeActions(start, end, p.Context.Only))
	case "textDocument/foldingRange":
		d, err := s.documentParams(msg)
		if d == nil {
			return false, err
		}
		return false, s.conn.reply(msg.ID, d.foldingRanges())
	case "textDocument/selectionRange":
		var p selectionRangeParams
		d, err := s.decodeDocument(msg, &p)
		if d == nil {
			return false, err
		}
		out := []SelectionRange{}
		for _, pos := range p.Positions {
			out = append(out, d.selectionRange(d.index.offset(pos)))
		}
		return false, s.conn.reply(msg.ID, out)
	case "textDocument/documentLink":
		d, err := s.documentParams(msg)
		if d == nil {
			return false, err
		}
		return false, s.conn.reply(msg.ID, d.links())
	case "textDocument/inlayHint":
		var p rangeParams
		d, err := s.decodeDocument(msg, &p)
		if d == nil {
			return false, err
		}
		return false, s.conn.reply(msg.ID, d.inlayHints(d.index.offset(p.Range.Start), d.index.offset(p.Range.End)))
	case "textDocument/diagnostic":
		var p documentDiagnosticParams
		d, err := s.decodeDocument(msg, &p)
		if d == nil {
			return false, err
		}
		id := s.results[d.uri]
		if p.PreviousResultID != "" && p.PreviousResultID == id {
			return false, s.conn.reply(msg.ID, documentDiagnosticReport{Kind: "unchanged", ResultID: id})
		}
		return false, s.conn.reply(msg.ID, documentDiagnosticReport{Kind: "full", ResultID: id, Items: d.diagnostics()})
	case "workspace/diagnostic":
		var p workspaceDiagnosticParams
		_ = json.Unmarshal(msg.Params, &p)
		prev := map[string]string{}
		for _, r := range p.PreviousResultIDs {
			prev[r.URI] = r.Value
		}
		items := []documentDiagnosticReport{}
		for _, uri := range s.uris() {
			d := s.docs[uri]
			version := d.version
			report := documentDiagnosticReport{Kind: "full", ResultID: s.results[uri], URI: uri, Version: &version, Items: d.diagnostics()}
			if prev[uri] == s.results[uri] {
				report.Kind, report.Items = "unchanged", nil
			}
			items = append(items, report)
		}
		return false, s.conn.reply(msg.ID, map[string]any{"items": items})
	case "workspace/symbol":
		var p workspaceSymbolParams
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			return false, s.conn.replyError(msg.ID, codeInvalidParams, err.Error())
		}
		out := []SymbolInformation{}
		for _, uri := range s.uris() {
			out = append(out, s.docs[uri].workspaceSymbols(p.Query)...)
		}
		return false, s.conn.reply(msg.ID, out)
	}

	if isRequest {
		return false, s.conn.replyError(msg.ID, codeMethodNotFound, "method not supported: "+msg.Method)
	}
	return false, nil
}

func (s *server) update(d *document) error {
	s.docs[d.uri] = d
	s.resultIDs++
	s.results[d.uri] = strconv.Itoa(s.resultIDs)
	if s.pull {
		return nil
	}
	version := d.version
	return s.conn.notify("textDocument/publishDiagnostics", publishDiagnosticsParams{
		URI:         d.uri,
		Version:     &version,
		Diagnostics: d.diagnostics(),
	})
}

// uris returns the open documents in a stable order.
func (s *server) uris() []string {
	out := make([]string, 0, len(s.docs))
	for uri := range s.docs {
		out = append(out, uri)
	}
	slices.Sort(out)
	return out
}

// fullTokens returns a document's semantic tokens and remembers them for
// later delta requests.
func (s *server) fullTokens(d *document) semanticTokens {
	s.resultIDs++
	t := tokenSet{id: strconv.Itoa(s.resultIDs), data: d.semanticTokens()}
	s.tokens[d.uri] = t
	return semanticTokens{ResultID: t.id, Data: t.data}
}

// tokenEdits returns the single edit that turns prev into next.
func tokenEdits(prev, next []uint32) []semanticTokensEdit {
	p := 0
	for p < len(prev) && p < len(next) && prev[p] == next[p] {
		p++
	}
	s := 0
	for s < len(prev)-p && s < len(next)-p && prev[len(prev)-1-s] == next[len(next)-1-s] {
		s++
	}
	if p == len(prev) && p == len(next) {
		return []semanticTokensEdit{}
	}
	data := slices.Clone(next[p : len(next)-s])
	if data == nil {
		data = []uint32{}
	}
	return []semanticTokensEdit{{Start: p, DeleteCount: len(prev) - p - s, Data: data}}
}

// references returns the occurrences of the name or value at offset in
// every open document.
func (s *server) references(d *document, offset int, includeDeclaration bool) []Location {
	t := d.locate(offset)
	out := []Location{}
	if t.kind == targetNone || t.kind == targetKeyword {
		return out
	}
	for _, uri := range s.uris() {
		doc := s.docs[uri]
		for i, n := range doc.occurrences(t) {
			if i == 0 && doc == d && !includeDeclaration && t.kind != targetValue {
				continue
			}
			out = append(out, Location{URI: uri, Range: doc.span(n)})
		}
	}
	return out
}

// decodeDocument decodes the params into p and returns the document they
// name. When it returns a nil document, the request has been answered.
func (s *server) decodeDocument(msg *message, p any) (*document, error) {
	if err := json.Unmarshal(msg.Params, p); err != nil {
		return nil, s.conn.replyError(msg.ID, codeInvalidParams, err.Error())
	}
	var id documentParams
	_ = json.Unmarshal(msg.Params, &id)
	d, ok := s.docs[id.TextDocument.URI]
	if !ok {
		return nil, s.conn.replyError(msg.ID, codeInvalidParams, "document not open: "+id.TextDocument.URI)
	}
	return d, nil
}

// documentParams returns the document a request names. When it returns a
// nil document, the request has been answered.
func (s *server) documentParams(msg *message) (*document, error) {
	var p documentParams
	if err := json.Unmarshal(msg.Params, &p); err != nil {
		return nil, s.conn.replyError(msg.ID, codeInvalidParams, err.Error())
	}
	d, ok := s.docs[p.TextDocument.URI]
	if !ok {
		return nil, s.conn.replyError(msg.ID, codeInvalidParams, "document not open: "+p.TextDocument.URI)
	}
	return d, nil
}

func (s *server) positionParams(msg *message) (*document, int, error) {
	var p textDocumentPositionParams
	if err := json.Unmarshal(msg.Params, &p); err != nil {
		return nil, 0, s.conn.replyError(msg.ID, codeInvalidParams, err.Error())
	}
	d, ok := s.docs[p.TextDocument.URI]
	if !ok {
		return nil, 0, s.conn.replyError(msg.ID, codeInvalidParams, "document not open: "+p.TextDocument.URI)
	}
	return d, d.index.offset(p.Position), nil
}

func (s *server) capabilities() map[string]any {
	caps := map[string]any{
		"positionEncoding": s.encoding,
		"textDocumentSync": map[string]any{
			"openClose": true,
			"change":    2, // incremental
		},
		"completionProvider": map[string]any{},
		"hoverProvider":      true,
		"signatureHelpProvider": map[string]any{
			"triggerCharacters": []string{" "},
		},
		"definitionProvider":        true,
		"declarationProvider":       true,
		"referencesProvider":        true,
		"documentHighlightProvider": true,
		"documentSymbolProvider":    true,
		"workspaceSymbolProvider":   true,
		"codeActionProvider": map[string]any{
			"codeActionKinds": []string{kindQuickFix, kindRefactor, kindSourceFixAll},
		},
		"documentFormattingProvider": true,
		"documentRangeFormattingProvider": map[string]any{
			"rangesSupport": true,
		},
		"documentOnTypeFormattingProvider": map[string]any{
			"firstTriggerCharacter": "\n",
		},
		"renameProvider":         map[string]any{"prepareProvider": true},
		"foldingRangeProvider":   true,
		"selectionRangeProvider": true,
		"documentLinkProvider":   map[string]any{},
		"inlayHintProvider":      true,
		"semanticTokensProvider": map[string]any{
			"legend": map[string]any{
				"tokenTypes":     TokenTypes,
				"tokenModifiers": []string{},
			},
			"full":  map[string]any{"delta": true},
			"range": true,
		},
	}
	if s.pull {
		caps["diagnosticProvider"] = map[string]any{
			"interFileDependencies": false,
			"workspaceDiagnostics":  true,
		}
	}
	return map[string]any{
		"capabilities": caps,
		"serverInfo": map[string]any{
			"name":    s.opts.Name,
			"version": s.opts.Version,
		},
	}
}
