package autostart

import (
	"strings"
	"testing"
)

func TestWindowsCommand(t *testing.T) {
	got, err := WindowsCommand(`C:\Users\tv\CouchMote\couchmote.exe`)
	if err != nil || got != `"C:\Users\tv\CouchMote\couchmote.exe" serve --background` {
		t.Fatalf("got %q %v", got, err)
	}
	if _, err := WindowsCommand(`C:\a"b.exe`); err == nil {
		t.Fatal("quote accepted")
	}
}

func TestDesktopEntry(t *testing.T) {
	entry, err := DesktopEntry(`/home/tv/bin/couch $mote`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(entry, `Exec="/home/tv/bin/couch \\$mote" serve --background`) {
		t.Fatalf("entry:\n%s", entry)
	}
	if _, err := DesktopEntry("/a\nExec=evil"); err == nil {
		t.Fatal("newline accepted")
	}
}
