package youtube

import (
	"net/url"
	"strings"
	"testing"
)

func TestCanonicalWatchURL(t *testing.T) {
	cases := map[string]string{
		"dQw4w9WgXcQ": "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ&list=x": "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"  https://youtu.be/dQw4w9WgXcQ?t=20 ":               "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://m.youtube.com/watch?v=abc_DEF-123":          "https://www.youtube.com/watch?v=abc_DEF-123",
		"https://www.youtube.com/shorts/abc_DEF-123":         "https://www.youtube.com/watch?v=abc_DEF-123",
		"https://YouTube.com/live/abc_DEF-123?si=x":          "https://www.youtube.com/watch?v=abc_DEF-123",
	}
	for in, want := range cases {
		got, err := CanonicalWatchURL(in)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestCanonicalWatchURLRejects(t *testing.T) {
	for _, bad := range []string{
		"",
		"http://www.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://example.com/watch?v=dQw4w9WgXcQ",
		"https://www.youtube.com.evil.example/watch?v=dQw4w9WgXcQ",
		"https://www.youtube.com/results?search_query=x",
		"https://www.youtube.com/watch?v=short",
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ%22%3E",
		"https://user@www.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://www.youtube.com:8443/watch?v=dQw4w9WgXcQ",
		"javascript:alert(1)",
		"file:///etc/passwd",
		"dQw4w9WgXc'",
		"dQw4w9WgXcQQ",
	} {
		if got, err := CanonicalWatchURL(bad); err == nil {
			t.Errorf("%q accepted as %q", bad, got)
		}
	}
}

func TestValidateQuery(t *testing.T) {
	if q, err := ValidateQuery("  cats & dogs  "); err != nil || q != "cats & dogs" {
		t.Fatalf("got %q, %v", q, err)
	}
	if _, err := ValidateQuery(strings.Repeat("é", MaxQueryRunes)); err != nil {
		t.Fatalf("200 runes rejected: %v", err)
	}
	for _, bad := range []string{"", "   ", strings.Repeat("a", MaxQueryRunes+1), "a\x00b", "line\nbreak", "\xff\xfe"} {
		if _, err := ValidateQuery(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestSearchURLEncodes(t *testing.T) {
	query := `cats & "dogs"</script>`
	got := SearchURL(query)
	parsed, err := url.Parse(got)
	if err != nil || parsed.Host != "www.youtube.com" || parsed.Path != "/results" {
		t.Fatalf("got %q, %v", got, err)
	}
	if parsed.Query().Get("search_query") != query || len(parsed.Query()) != 1 {
		t.Fatalf("query did not round trip: %q", got)
	}
	if strings.ContainsAny(got, `"<> `) {
		t.Fatalf("query not encoded: %q", got)
	}
}

func TestSeekScriptClampsAndFormatsNumbers(t *testing.T) {
	if s := SeekScript(10); !strings.Contains(s, "+ (10)") {
		t.Fatal("seek 10 missing")
	}
	if s := SeekScript(-1000); !strings.Contains(s, "+ (-60)") {
		t.Fatal("seek not clamped low")
	}
	if s := SeekScript(1000); !strings.Contains(s, "+ (60)") {
		t.Fatal("seek not clamped high")
	}
}

func TestParseSearchResultsFiltersAndDeduplicates(t *testing.T) {
	raw := `[
	  {"title":"One","channel":" A ","duration":"1:00","url":"https://www.youtube.com/watch?v=aaaaaaaaaaa"},
	  {"title":"One again","channel":"A","duration":"1:00","url":"https://www.youtube.com/watch?v=aaaaaaaaaaa&t=3"},
	  {"title":"Bad","url":"https://example.com/watch?v=bbbbbbbbbbb"},
	  {"title":"","url":"https://www.youtube.com/watch?v=ccccccccccc"},
	  {"title":"Two","url":"https://www.youtube.com/watch?v=ddddddddddd"}
	]`
	results, err := ParseSearchResults(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || results[0].Title != "One" || results[0].Channel != "A" || results[1].Title != "Two" {
		t.Fatalf("results = %+v", results)
	}
	if results[0].ID != ResultID("https://www.youtube.com/watch?v=aaaaaaaaaaa") || len(results[0].ID) != 16 {
		t.Fatalf("id = %q", results[0].ID)
	}
	if _, err := ParseSearchResults("not json"); err == nil {
		t.Fatal("garbage accepted")
	}
}

func TestParseSearchResultsCapsAtTwelve(t *testing.T) {
	var b strings.Builder
	b.WriteString("[")
	for i := 0; i < 20; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		id := strings.Repeat(string(rune('a'+i)), 11)
		b.WriteString(`{"title":"T","url":"https://www.youtube.com/watch?v=` + id + `"}`)
	}
	b.WriteString("]")
	results, err := ParseSearchResults(b.String())
	if err != nil || len(results) != 12 {
		t.Fatalf("got %d results, %v", len(results), err)
	}
}

func TestParseProbe(t *testing.T) {
	p, err := ParseProbe(`{"url":"https://www.youtube.com/watch?v=x","title":" T ","provider":"youtube","page_kind":"watch","media":{"available":true,"playing":true,"position_seconds":-3,"duration_seconds":12.5}}`)
	if err != nil {
		t.Fatal(err)
	}
	if p.Title != "T" || p.Media.PositionSeconds != 0 || p.Media.DurationSeconds != 12.5 || p.PageKind != "watch" {
		t.Fatalf("probe = %+v", p)
	}
}
