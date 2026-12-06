// Package admin is the local command channel between the running remote
// and the couchmote pair, status and revoke commands: one JSON line each
// way over a Unix domain socket in the user's own state directory
// (Windows 10 1803 and later support Unix domain sockets too).
package admin

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"time"
)

// Request is one admin command.
type Request struct {
	Op string `json:"op"` // pair, revoke, status
}

// Response answers a Request.
type Response struct {
	OK        bool            `json:"ok"`
	Error     string          `json:"error,omitempty"`
	Code      string          `json:"code,omitempty"`
	ExpiresAt int64           `json:"expires_at,omitempty"`
	State     json.RawMessage `json:"state,omitempty"`
}

// Handler answers admin requests.
type Handler func(Request) Response

// Listen opens the admin socket. It refuses to start when another
// CouchMote answers on it, and replaces a stale socket file.
func Listen(path string) (net.Listener, error) {
	if conn, err := net.DialTimeout("unix", path, time.Second); err == nil {
		conn.Close()
		return nil, errors.New("CouchMote is already running for this user")
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&fs.ModeSocket == 0 {
			return nil, fmt.Errorf("refusing to replace %s: it is not a socket", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("remove stale socket %s: %w", path, err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("open admin socket %s: %w", path, err)
	}
	_ = os.Chmod(path, 0o600)
	return listener, nil
}

// Serve answers requests until the listener closes.
func Serve(listener net.Listener, handle Handler) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go func() {
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(10 * time.Second))
			line, err := bufio.NewReader(conn).ReadBytes('\n')
			if err != nil && len(line) == 0 {
				return
			}
			var req Request
			resp := Response{Error: "invalid admin request"}
			if json.Unmarshal(line, &req) == nil {
				resp = handle(req)
			}
			data, _ := json.Marshal(resp)
			conn.Write(append(data, '\n'))
		}()
	}
}

// Send sends one request to the running remote.
func Send(path string, req Request) (Response, error) {
	conn, err := net.DialTimeout("unix", path, 2*time.Second)
	if err != nil {
		return Response{}, fmt.Errorf("could not reach CouchMote at %s; is it running?", path)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	data, _ := json.Marshal(req)
	if _, err := conn.Write(append(data, '\n')); err != nil {
		return Response{}, err
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return Response{}, fmt.Errorf("no answer from CouchMote: %w", err)
	}
	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return Response{}, errors.New("invalid answer from CouchMote")
	}
	if !resp.OK {
		if resp.Error == "" {
			resp.Error = "admin request failed"
		}
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}
