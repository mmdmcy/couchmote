package audio

import (
	"errors"
	"reflect"
	"testing"
)

func TestParsePactl(t *testing.T) {
	out := "Volume: front-left: 47186 /  72% / -8.56 dB,   front-right: 47186 /  72% / -8.56 dB\n        balance 0.00\n"
	if p, ok := ParsePactlPercent(out); !ok || p != 72 {
		t.Fatalf("percent %d %v", p, ok)
	}
	if p, ok := ParsePactlPercent("Volume: mono: 98304 / 150% / 10 dB"); !ok || p != 100 {
		t.Fatalf("over 100: %d %v", p, ok)
	}
	if _, ok := ParsePactlPercent("garbage"); ok {
		t.Fatal("garbage parsed")
	}
	if m, ok := ParsePactlMute("Mute: yes\n"); !ok || !m {
		t.Fatal("mute yes")
	}
	if m, ok := ParsePactlMute("Mute: no\n"); !ok || m {
		t.Fatal("mute no")
	}
	if _, ok := ParsePactlMute("?"); ok {
		t.Fatal("garbage mute parsed")
	}
}

func TestPactlCommands(t *testing.T) {
	var calls [][]string
	p := &Pactl{Run: func(args ...string) ([]byte, error) {
		calls = append(calls, args)
		switch args[0] {
		case "get-sink-volume":
			return []byte("Volume: front-left: 1 / 40% / 0 dB"), nil
		case "get-sink-mute":
			return []byte("Mute: no"), nil
		}
		return nil, nil
	}}
	if s := p.Status(); !s.Available || s.Percent != 40 || s.Muted {
		t.Fatalf("status %+v", s)
	}
	if err := p.SetVolume(55); err != nil {
		t.Fatal(err)
	}
	if err := p.SetVolume(101); err == nil {
		t.Fatal("101 accepted")
	}
	if err := p.SetVolume(-1); err == nil {
		t.Fatal("-1 accepted")
	}
	p.ToggleMute()
	want := [][]string{
		{"get-sink-volume", "@DEFAULT_SINK@"},
		{"get-sink-mute", "@DEFAULT_SINK@"},
		{"set-sink-volume", "@DEFAULT_SINK@", "55%"},
		{"set-sink-mute", "@DEFAULT_SINK@", "toggle"},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls %v", calls)
	}
}

func TestPactlUnavailable(t *testing.T) {
	p := &Pactl{Run: func(args ...string) ([]byte, error) { return nil, errors.New("pactl: not found") }}
	if s := p.Status(); s.Available || s.Error == "" {
		t.Fatalf("status %+v", s)
	}
}
