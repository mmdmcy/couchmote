package admin

import (
	"os"
	"path/filepath"
	"testing"
)

// The admin channel is a Unix socket file in a temporary directory: local
// inter-process communication, no network.
func TestRoundTripAndSingleInstance(t *testing.T) {
	dir, err := os.MkdirTemp("", "cm")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "a.sock")
	listener, err := Listen(path)
	if err != nil {
		t.Skipf("unix sockets unavailable: %v", err)
	}
	defer listener.Close()
	go Serve(listener, func(r Request) Response {
		if r.Op == "pair" {
			return Response{OK: true, Code: "12345678", ExpiresAt: 99}
		}
		return Response{Error: "unknown op"}
	})
	resp, err := Send(path, Request{Op: "pair"})
	if err != nil || resp.Code != "12345678" || resp.ExpiresAt != 99 {
		t.Fatalf("pair: %+v %v", resp, err)
	}
	if _, err := Send(path, Request{Op: "nope"}); err == nil || err.Error() != "unknown op" {
		t.Fatalf("unknown op: %v", err)
	}
	if _, err := Listen(path); err == nil {
		t.Fatal("a second instance started")
	}
}

func TestListenRefusesRegularFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-a-socket")
	os.WriteFile(path, []byte("keep me"), 0o600)
	if _, err := Listen(path); err == nil {
		t.Fatal("replaced a regular file")
	}
	if data, _ := os.ReadFile(path); string(data) != "keep me" {
		t.Fatal("regular file changed")
	}
}
