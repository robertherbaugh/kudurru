package engine

import (
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/robertherbaugh/kudurru/internal/deviceproto"
)

// TestUnknownEverywhere: a removal is believed when every endpoint that was reached has said
// so for 5 minutes (5.8). One that is shutting down was reached and did not say so; one
// that did not answer at all does not count.
func TestUnknownEverywhere(t *testing.T) {
	unknown, silent := &Denied{deviceproto.RefusalUnknown}, errors.New("no answer")
	for _, c := range []struct {
		name  string
		other error
		want  bool
	}{
		{"unknown", unknown, true},
		{"silent", silent, true},
		{"works", nil, false},
		{"disabled", &Denied{deviceproto.RefusalDisabled}, false},
		{"not ready", &Denied{deviceproto.RefusalUnavailable}, false},
		{"shutting down", errDraining, false},
	} {
		a := &Agent{log: slog.New(slog.DiscardHandler)}
		a.attempts = []attempt{{err: unknown}, {err: c.other}}
		now := time.Now()
		a.lost(unknown, now)
		a.lost(unknown, now.Add(unknownFor))
		if got := a.unknown(now.Add(unknownFor)); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
