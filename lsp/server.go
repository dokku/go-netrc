// Package lsp is a Language Server Protocol server for netrc files.
//
// It offers diagnostics, keyword completion, hover, a document outline,
// semantic highlighting and formatting, built on the ast package. Serve runs
// it over any reader and writer, typically standard input and output:
//
//	err := lsp.Serve(ctx, os.Stdin, os.Stdout, lsp.Options{Version: version})
package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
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
	s := &server{conn: newConn(in, out), opts: opts, docs: map[string]*document{}}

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
		s.initialized = true
		return false, s.conn.reply(msg.ID, s.capabilities())
	case "initialized", "$/cancelRequest", "$/setTrace", "workspace/didChangeConfiguration":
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
		return false, s.update(newDocument(p.TextDocument.URI, p.TextDocument.Version, p.TextDocument.Text))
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
			idx := newLineIndex(text)
			start, end := idx.offset(c.Range.Start), idx.offset(c.Range.End)
			if start > end {
				start, end = end, start
			}
			text = text[:start] + c.Text + text[end:]
		}
		return false, s.update(newDocument(p.TextDocument.URI, p.TextDocument.Version, text))
	case "textDocument/didClose":
		var p didCloseParams
		if json.Unmarshal(msg.Params, &p) != nil {
			return false, nil
		}
		delete(s.docs, p.TextDocument.URI)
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
		return false, s.conn.reply(msg.ID, semanticTokens{Data: d.semanticTokens()})
	case "textDocument/formatting":
		d, err := s.documentParams(msg)
		if d == nil {
			return false, err
		}
		return false, s.conn.reply(msg.ID, d.formatting())
	}

	if isRequest {
		return false, s.conn.replyError(msg.ID, codeMethodNotFound, "method not supported: "+msg.Method)
	}
	return false, nil
}

func (s *server) update(d *document) error {
	s.docs[d.uri] = d
	version := d.version
	return s.conn.notify("textDocument/publishDiagnostics", publishDiagnosticsParams{
		URI:         d.uri,
		Version:     &version,
		Diagnostics: d.diagnostics(),
	})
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
	return map[string]any{
		"capabilities": map[string]any{
			"positionEncoding": "utf-16",
			"textDocumentSync": map[string]any{
				"openClose": true,
				"change":    1, // full document
			},
			"completionProvider":         map[string]any{},
			"hoverProvider":              true,
			"documentSymbolProvider":     true,
			"documentFormattingProvider": true,
			"semanticTokensProvider": map[string]any{
				"legend": map[string]any{
					"tokenTypes":     TokenTypes,
					"tokenModifiers": []string{},
				},
				"full": true,
			},
		},
		"serverInfo": map[string]any{
			"name":    s.opts.Name,
			"version": s.opts.Version,
		},
	}
}
