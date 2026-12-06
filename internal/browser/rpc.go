package browser

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mmdmcy/couchmote/internal/ws"
)

// Transport sends one protocol command and returns its result. Both the
// Chrome DevTools Protocol and WebDriver BiDi are JSON messages with an id
// over one WebSocket; sessionID is used by CDP only.
type Transport interface {
	Call(method string, params any, sessionID string) (json.RawMessage, error)
	Close() error
}

// ErrTransport marks a broken connection, as opposed to a refused command.
var ErrTransport = errors.New("browser connection lost")

type wsTransport struct {
	conn    *ws.Conn
	next    int64
	timeout time.Duration
}

// DialTransport connects to a loopback debugging endpoint.
func DialTransport(endpoint string, timeout time.Duration) (Transport, error) {
	conn, err := ws.Dial(endpoint, timeout)
	if err != nil {
		return nil, err
	}
	return NewTransport(conn, timeout), nil
}

// NewTransport wraps an open WebSocket connection.
func NewTransport(conn *ws.Conn, timeout time.Duration) Transport {
	return &wsTransport{conn: conn, timeout: timeout}
}

type request struct {
	ID        int64  `json:"id"`
	Method    string `json:"method"`
	Params    any    `json:"params"`
	SessionID string `json:"sessionId,omitempty"`
}

type response struct {
	ID      *int64          `json:"id"`
	Type    string          `json:"type"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
	Message string          `json:"message"`
}

func (t *wsTransport) Call(method string, params any, sessionID string) (json.RawMessage, error) {
	t.next++
	id := t.next
	if params == nil {
		params = struct{}{}
	}
	payload, err := json.Marshal(request{ID: id, Method: method, Params: params, SessionID: sessionID})
	if err != nil {
		return nil, err
	}
	if t.timeout > 0 {
		t.conn.SetDeadline(time.Now().Add(t.timeout))
		defer t.conn.SetDeadline(time.Time{})
	}
	if err := t.conn.WriteText(payload); err != nil {
		return nil, fmt.Errorf("%w: send %s: %v", ErrTransport, method, err)
	}
	for {
		message, err := t.conn.ReadMessage()
		if err != nil {
			return nil, fmt.Errorf("%w: waiting for %s: %v", ErrTransport, method, err)
		}
		var r response
		if err := json.Unmarshal(message, &r); err != nil {
			return nil, fmt.Errorf("%w: invalid JSON from the browser", ErrTransport)
		}
		if r.ID == nil || *r.ID != id {
			continue // an event or a late reply
		}
		if err := responseError(r); err != nil {
			return nil, fmt.Errorf("%s: %w", method, err)
		}
		if len(r.Result) == 0 {
			return json.RawMessage("{}"), nil
		}
		return r.Result, nil
	}
}

// responseError reads both error shapes: CDP's {"error":{"message":...}}
// and BiDi's {"type":"error","error":"code","message":...}.
func responseError(r response) error {
	if r.Type == "error" {
		var code string
		_ = json.Unmarshal(r.Error, &code)
		if r.Message != "" {
			return fmt.Errorf("%s: %s", code, r.Message)
		}
		return errors.New(code)
	}
	if len(r.Error) > 0 && string(r.Error) != "null" {
		var e struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		if json.Unmarshal(r.Error, &e) == nil && e.Message != "" {
			return errors.New(e.Message)
		}
		return errors.New(string(r.Error))
	}
	return nil
}

func (t *wsTransport) Close() error { return t.conn.Close() }
