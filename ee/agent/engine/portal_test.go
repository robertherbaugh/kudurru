package engine

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestServed(t *testing.T) {
	date := time.Date(2026, 12, 24, 18, 30, 28, 0, time.UTC)
	header := func(lines ...string) http.Header {
		h := http.Header{"Date": {date.Format(http.TimeFormat)}}
		for _, l := range lines {
			k, v, _ := strings.Cut(l, ": ")
			h.Add(k, v)
		}
		return h
	}
	for _, c := range []struct {
		name string
		h    http.Header
		want time.Time
	}{
		{"no cache", header(), date},
		{"Apple's cache", header("Age: 350436"), date.Add(350436 * time.Second)},
		{"age with spaces", header("Age:  60 "), date.Add(time.Minute)},
		{"age that is no number", header("Age: soon"), time.Time{}},
		{"negative age", header("Age: -5"), time.Time{}},
		{"two ages", header("Age: 1", "Age: 2"), time.Time{}},
		{"no date", http.Header{"Age": {"5"}}, time.Time{}},
	} {
		if got := served(c.h); !got.Equal(c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
