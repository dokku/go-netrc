package lsp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
)

// conn reads and writes JSON-RPC messages framed with Content-Length
// headers.
type conn struct {
	r  *bufio.Reader
	mu sync.Mutex
	w  io.Writer
}

func newConn(r io.Reader, w io.Writer) *conn {
	return &conn{r: bufio.NewReader(r), w: w}
}

// maxMessage bounds a single message so a bad header cannot exhaust memory.
const maxMessage = 64 << 20

func (c *conn) read() (*message, error) {
	headers, err := textproto.NewReader(c.r).ReadMIMEHeader()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, io.EOF
		}
		return nil, fmt.Errorf("reading headers: %w", err)
	}
	length, err := strconv.Atoi(strings.TrimSpace(headers.Get("Content-Length")))
	if err != nil || length < 0 || length > maxMessage {
		return nil, fmt.Errorf("invalid Content-Length %q", headers.Get("Content-Length"))
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(c.r, body); err != nil {
		return nil, fmt.Errorf("reading body: %w", err)
	}
	var msg message
	if err := json.Unmarshal(body, &msg); err != nil {
		return &message{Error: &responseError{Code: codeParseError, Message: err.Error()}}, nil
	}
	return &msg, nil
}

func (c *conn) write(msg *message) error {
	msg.JSONRPC = "2.0"
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := fmt.Fprintf(c.w, "Content-Length: %d\r\n\r\n", len(body)); err != nil {
		return err
	}
	_, err = c.w.Write(body)
	return err
}

func (c *conn) reply(id *json.RawMessage, result any) error {
	if result == nil {
		// A JSON null result must still be sent.
		result = json.RawMessage("null")
	}
	return c.write(&message{ID: id, Result: result})
}

func (c *conn) replyError(id *json.RawMessage, code int, text string) error {
	return c.write(&message{ID: id, Error: &responseError{Code: code, Message: text}})
}

func (c *conn) notify(method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.write(&message{Method: method, Params: raw})
}
