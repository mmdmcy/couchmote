// Package ws is a minimal WebSocket client (RFC 6455) for talking to a
// browser's debugging endpoint on the loopback interface.
//
// It supports exactly what the Chrome DevTools Protocol and WebDriver BiDi
// need: one text message at a time, fragmented messages, ping/pong and close.
// It has no TLS, no extensions and no compression, and refuses any endpoint
// that is not ws:// on a loopback address.
package ws

import (
	"bufio"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// MaxMessageSize bounds the size of one received message.
const MaxMessageSize = 16 << 20

const acceptGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// Opcodes from RFC 6455 section 5.2.
const (
	opContinuation = 0x0
	opText         = 0x1
	opBinary       = 0x2
	opClose        = 0x8
	opPing         = 0x9
	opPong         = 0xA
)

// ErrClosed is returned after the peer closed the connection.
var ErrClosed = errors.New("websocket closed")

// Conn is a client WebSocket connection. Reads and writes may run in
// separate goroutines; concurrent writes are serialized.
type Conn struct {
	conn    net.Conn
	reader  *bufio.Reader
	writeMu sync.Mutex
}

// Dial connects to a ws:// URL on a loopback host.
func Dial(rawURL string, timeout time.Duration) (*Conn, error) {
	target, err := ParseLoopbackURL(rawURL)
	if err != nil {
		return nil, err
	}
	conn, err := net.DialTimeout("tcp", target.Host, timeout)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", target.Host, err)
	}
	ws, err := Handshake(conn, target, timeout)
	if err != nil {
		conn.Close()
		return nil, err
	}
	return ws, nil
}

// ParseLoopbackURL accepts only ws://127.0.0.1, ws://[::1] and
// ws://localhost URLs with an explicit port.
func ParseLoopbackURL(rawURL string) (*url.URL, error) {
	target, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid websocket URL: %w", err)
	}
	if target.Scheme != "ws" {
		return nil, fmt.Errorf("websocket URL must use ws://, got %q", target.Scheme)
	}
	if target.User != nil {
		return nil, errors.New("websocket URL must not carry credentials")
	}
	host := target.Hostname()
	if host != "localhost" {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return nil, fmt.Errorf("websocket host %q is not loopback", host)
		}
	}
	if target.Port() == "" {
		return nil, errors.New("websocket URL needs a port")
	}
	return target, nil
}

// Handshake performs the client opening handshake on an existing connection.
func Handshake(conn net.Conn, target *url.URL, timeout time.Duration) (*Conn, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(nonce[:])
	path := target.RequestURI()
	if path == "" {
		path = "/"
	}
	if timeout > 0 {
		conn.SetDeadline(time.Now().Add(timeout))
		defer conn.SetDeadline(time.Time{})
	}
	request := "GET " + path + " HTTP/1.1\r\n" +
		"Host: " + target.Host + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\n" +
		"Sec-WebSocket-Version: 13\r\n\r\n"
	if _, err := io.WriteString(conn, request); err != nil {
		return nil, fmt.Errorf("send websocket handshake: %w", err)
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodGet})
	if err != nil {
		return nil, fmt.Errorf("read websocket handshake: %w", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusSwitchingProtocols {
		return nil, fmt.Errorf("websocket handshake refused: %s", response.Status)
	}
	if !strings.EqualFold(response.Header.Get("Upgrade"), "websocket") {
		return nil, errors.New("websocket handshake: missing Upgrade header")
	}
	if response.Header.Get("Sec-WebSocket-Accept") != AcceptKey(key) {
		return nil, errors.New("websocket handshake: wrong Sec-WebSocket-Accept")
	}
	return &Conn{conn: conn, reader: reader}, nil
}

// AcceptKey computes the Sec-WebSocket-Accept value for a client key.
func AcceptKey(key string) string {
	sum := sha1.Sum([]byte(key + acceptGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// SetDeadline sets the read and write deadline of the underlying connection.
func (c *Conn) SetDeadline(t time.Time) error { return c.conn.SetDeadline(t) }

// Close sends a close frame and closes the connection.
func (c *Conn) Close() error {
	_ = c.writeFrame(opClose, []byte{0x03, 0xE8}) // 1000 normal closure
	return c.conn.Close()
}

// WriteText sends one text message.
func (c *Conn) WriteText(payload []byte) error {
	return c.writeFrame(opText, payload)
}

// ReadMessage returns the next complete text or binary message. It answers
// pings and returns ErrClosed when the peer closes.
func (c *Conn) ReadMessage() ([]byte, error) {
	var message []byte
	started := false
	for {
		fin, opcode, payload, err := ReadFrame(c.reader, MaxMessageSize)
		if err != nil {
			return nil, err
		}
		switch opcode {
		case opPing:
			if err := c.writeFrame(opPong, payload); err != nil {
				return nil, err
			}
			continue
		case opPong:
			continue
		case opClose:
			_ = c.writeFrame(opClose, payload)
			c.conn.Close()
			return nil, ErrClosed
		case opText, opBinary:
			if started {
				return nil, errors.New("websocket: new message inside a fragmented one")
			}
			started = true
			message = payload
		case opContinuation:
			if !started {
				return nil, errors.New("websocket: continuation without a message")
			}
			if len(message)+len(payload) > MaxMessageSize {
				return nil, errors.New("websocket: message too large")
			}
			message = append(message, payload...)
		default:
			return nil, fmt.Errorf("websocket: unknown opcode %#x", opcode)
		}
		if fin {
			return message, nil
		}
	}
}

func (c *Conn) writeFrame(opcode byte, payload []byte) error {
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	frame := EncodeFrame(opcode, payload, mask)
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err := c.conn.Write(frame)
	return err
}

// EncodeFrame builds one final, masked client frame.
func EncodeFrame(opcode byte, payload []byte, mask [4]byte) []byte {
	length := len(payload)
	header := make([]byte, 0, 14)
	header = append(header, 0x80|opcode)
	switch {
	case length < 126:
		header = append(header, 0x80|byte(length))
	case length <= 0xFFFF:
		header = append(header, 0x80|126)
		header = binary.BigEndian.AppendUint16(header, uint16(length))
	default:
		header = append(header, 0x80|127)
		header = binary.BigEndian.AppendUint64(header, uint64(length))
	}
	header = append(header, mask[:]...)
	frame := append(header, payload...)
	body := frame[len(header):]
	for i := range body {
		body[i] ^= mask[i%4]
	}
	return frame
}

// ReadFrame reads one frame. Masked frames are unmasked, so the same
// function serves the test server that reads client frames.
func ReadFrame(r io.Reader, limit int) (fin bool, opcode byte, payload []byte, err error) {
	var head [2]byte
	if _, err = io.ReadFull(r, head[:]); err != nil {
		return
	}
	if head[0]&0x70 != 0 {
		err = errors.New("websocket: reserved bits set")
		return
	}
	fin = head[0]&0x80 != 0
	opcode = head[0] & 0x0F
	masked := head[1]&0x80 != 0
	length := uint64(head[1] & 0x7F)
	switch length {
	case 126:
		var ext [2]byte
		if _, err = io.ReadFull(r, ext[:]); err != nil {
			return
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err = io.ReadFull(r, ext[:]); err != nil {
			return
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	if opcode >= opClose && (length > 125 || !fin) {
		err = errors.New("websocket: invalid control frame")
		return
	}
	if length > uint64(limit) {
		err = errors.New("websocket: frame too large")
		return
	}
	var mask [4]byte
	if masked {
		if _, err = io.ReadFull(r, mask[:]); err != nil {
			return
		}
	}
	payload = make([]byte, length)
	if _, err = io.ReadFull(r, payload); err != nil {
		return
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return
}

// EncodeServerFrame builds an unmasked frame as a server sends it. It is
// used by tests and fakes.
func EncodeServerFrame(fin bool, opcode byte, payload []byte) []byte {
	first := opcode
	if fin {
		first |= 0x80
	}
	length := len(payload)
	frame := []byte{first}
	switch {
	case length < 126:
		frame = append(frame, byte(length))
	case length <= 0xFFFF:
		frame = append(frame, 126)
		frame = binary.BigEndian.AppendUint16(frame, uint16(length))
	default:
		frame = append(frame, 127)
		frame = binary.BigEndian.AppendUint64(frame, uint64(length))
	}
	return append(frame, payload...)
}
