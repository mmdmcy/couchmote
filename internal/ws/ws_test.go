package ws_test

import (
	"bytes"
	"errors"
	"net"
	"net/url"
	"testing"
	"time"

	"github.com/mmdmcy/couchmote/internal/ws"
	"github.com/mmdmcy/couchmote/internal/ws/wstest"
)

func TestAcceptKeyMatchesRFCExample(t *testing.T) {
	// RFC 6455 section 1.3.
	if got := ws.AcceptKey("dGhlIHNhbXBsZSBub25jZQ=="); got != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatalf("AcceptKey = %q", got)
	}
}

func TestEncodeFrameLengthsAndMasking(t *testing.T) {
	mask := [4]byte{1, 2, 3, 4}
	for _, size := range []int{0, 5, 125, 126, 65535, 65536} {
		payload := bytes.Repeat([]byte{'x'}, size)
		frame := ws.EncodeFrame(0x1, payload, mask)
		fin, opcode, decoded, err := ws.ReadFrame(bytes.NewReader(frame), ws.MaxMessageSize)
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		if !fin || opcode != 0x1 || !bytes.Equal(decoded, payload) {
			t.Fatalf("size %d: round trip failed (fin=%v opcode=%d len=%d)", size, fin, opcode, len(decoded))
		}
		if frame[1]&0x80 == 0 {
			t.Fatalf("size %d: client frame not masked", size)
		}
		wantHeader := 2 + 4
		if size >= 126 && size <= 65535 {
			wantHeader += 2
		} else if size > 65535 {
			wantHeader += 8
		}
		if len(frame) != wantHeader+size {
			t.Fatalf("size %d: frame length %d, want %d", size, len(frame), wantHeader+size)
		}
	}
	// The payload is not sent in clear text.
	frame := ws.EncodeFrame(0x1, []byte("aaaa"), mask)
	if bytes.Contains(frame, []byte("aaaa")) {
		t.Fatal("masked frame contains clear payload")
	}
}

func TestReadFrameRejectsOversizedAndBadControlFrames(t *testing.T) {
	big := ws.EncodeServerFrame(true, 0x1, make([]byte, 200))
	if _, _, _, err := ws.ReadFrame(bytes.NewReader(big), 100); err == nil {
		t.Fatal("expected a size error")
	}
	ping := ws.EncodeServerFrame(true, 0x9, make([]byte, 126))
	if _, _, _, err := ws.ReadFrame(bytes.NewReader(ping), ws.MaxMessageSize); err == nil {
		t.Fatal("expected a control frame error")
	}
	reserved := []byte{0x80 | 0x40 | 0x1, 0}
	if _, _, _, err := ws.ReadFrame(bytes.NewReader(reserved), ws.MaxMessageSize); err == nil {
		t.Fatal("expected a reserved bit error")
	}
}

func TestParseLoopbackURL(t *testing.T) {
	for _, ok := range []string{
		"ws://127.0.0.1:9222/devtools/browser/abc",
		"ws://localhost:4444/session",
		"ws://[::1]:9222/x",
	} {
		if _, err := ws.ParseLoopbackURL(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"wss://127.0.0.1:9222/x",
		"ws://100.64.0.1:9222/x",
		"ws://example.com:9222/x",
		"ws://127.0.0.1/x",
		"ws://user:pw@127.0.0.1:9222/x",
		"http://127.0.0.1:9222/x",
	} {
		if _, err := ws.ParseLoopbackURL(bad); err == nil {
			t.Errorf("%s: accepted", bad)
		}
	}
}

func pipePair(t *testing.T) (*ws.Conn, *wstest.Server) {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	accepted := make(chan *wstest.Server, 1)
	failed := make(chan error, 1)
	go func() {
		s, err := wstest.Accept(server)
		if err != nil {
			failed <- err
			return
		}
		accepted <- s
	}()
	target, _ := url.Parse("ws://127.0.0.1:9222/devtools/page/1")
	conn, err := ws.Handshake(client, target, 2*time.Second)
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	select {
	case s := <-accepted:
		if s.Path != "/devtools/page/1" {
			t.Fatalf("path = %q", s.Path)
		}
		return conn, s
	case err := <-failed:
		t.Fatalf("server: %v", err)
	}
	return nil, nil
}

func TestHandshakeTextFragmentsPingAndClose(t *testing.T) {
	conn, server := pipePair(t)

	go func() {
		// A ping between two fragments of one message.
		server.WriteRaw(ws.EncodeServerFrame(false, 0x1, []byte(`{"id":`)))
		server.WriteRaw(ws.EncodeServerFrame(true, 0x9, []byte("hi")))
		server.WriteRaw(ws.EncodeServerFrame(true, 0x0, []byte(`1}`)))
	}()

	pongs := make(chan []byte, 1)
	message, err := readWithPong(conn, server, pongs)
	if err != nil {
		t.Fatal(err)
	}
	if string(message) != `{"id":1}` {
		t.Fatalf("message = %q", message)
	}
	if got := <-pongs; string(got) != "hi" {
		t.Fatalf("pong payload = %q", got)
	}

	go func() { conn.WriteText([]byte("hello")) }()
	text, err := server.ReadText()
	if err != nil || string(text) != "hello" {
		t.Fatalf("server read %q, %v", text, err)
	}

	go func() {
		server.WriteRaw(ws.EncodeServerFrame(true, 0x8, []byte{0x03, 0xE8}))
		server.ReadFrame() // the client's close reply
	}()
	if _, err := conn.ReadMessage(); !errors.Is(err, ws.ErrClosed) {
		t.Fatalf("expected ErrClosed, got %v", err)
	}
}

// readWithPong reads one message on the client while the server collects
// the pong the client sends in reply to the ping.
func readWithPong(conn *ws.Conn, server *wstest.Server, pongs chan<- []byte) ([]byte, error) {
	go func() {
		opcode, payload, err := server.ReadFrame()
		if err == nil && opcode == 0xA {
			pongs <- payload
		}
	}()
	return conn.ReadMessage()
}

func TestHandshakeRejectsWrongAccept(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	go func() {
		buf := make([]byte, 4096)
		server.Read(buf)
		server.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: wrong\r\n\r\n"))
	}()
	target, _ := url.Parse("ws://127.0.0.1:1/x")
	if _, err := ws.Handshake(client, target, time.Second); err == nil {
		t.Fatal("expected handshake failure")
	}
}
