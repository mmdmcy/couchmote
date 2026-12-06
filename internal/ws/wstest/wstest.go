// Package wstest is a tiny in-memory WebSocket server side for tests. It
// runs over a net.Pipe, so tests never open a socket.
package wstest

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/http"

	"github.com/mmdmcy/couchmote/internal/ws"
)

// Server is the server end of one WebSocket connection.
type Server struct {
	conn   net.Conn
	reader *bufio.Reader
	// Path is the request path the client asked for.
	Path string
}

// Accept reads the client's opening handshake and answers it.
func Accept(conn net.Conn) (*Server, error) {
	reader := bufio.NewReader(conn)
	request, err := http.ReadRequest(reader)
	if err != nil {
		return nil, err
	}
	key := request.Header.Get("Sec-WebSocket-Key")
	if key == "" || request.Header.Get("Sec-WebSocket-Version") != "13" {
		return nil, errors.New("not a websocket request")
	}
	response := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + ws.AcceptKey(key) + "\r\n\r\n"
	if _, err := conn.Write([]byte(response)); err != nil {
		return nil, err
	}
	return &Server{conn: conn, reader: reader, Path: request.URL.RequestURI()}, nil
}

// ReadText reads one client text frame and checks that it was masked.
func (s *Server) ReadText() ([]byte, error) {
	head, err := s.reader.Peek(2)
	if err != nil {
		return nil, err
	}
	if head[1]&0x80 == 0 {
		return nil, errors.New("client frame was not masked")
	}
	_, opcode, payload, err := ws.ReadFrame(s.reader, ws.MaxMessageSize)
	if err != nil {
		return nil, err
	}
	if opcode != 0x1 {
		return nil, fmt.Errorf("expected a text frame, got opcode %#x", opcode)
	}
	return payload, nil
}

// ReadFrame reads one raw client frame.
func (s *Server) ReadFrame() (byte, []byte, error) {
	_, opcode, payload, err := ws.ReadFrame(s.reader, ws.MaxMessageSize)
	return opcode, payload, err
}

// WriteText sends one unfragmented text message.
func (s *Server) WriteText(payload []byte) error {
	_, err := s.conn.Write(ws.EncodeServerFrame(true, 0x1, payload))
	return err
}

// WriteRaw sends raw bytes, for fragmented or control frames.
func (s *Server) WriteRaw(frame []byte) error {
	_, err := s.conn.Write(frame)
	return err
}

// Close closes the connection.
func (s *Server) Close() error { return s.conn.Close() }
