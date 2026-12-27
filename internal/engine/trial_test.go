package engine

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestTry(t *testing.T) {
	status := func(n int) http.HandlerFunc { return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(n) } }
	for _, c := range []struct {
		name          string
		first, second http.HandlerFunc
		want          string // model; empty: an error
		switched      bool
	}{
		{"first", answer, answer, "a/m", false},
		{"second", status(500), answer, "b/m", true},
		{"none", status(401), status(401), "", false},
	} {
		f := newFixture(t)
		f.add("a", upstream(t, c.first))
		f.add("b", upstream(t, c.second))
		f.route("a/m", "b/m")
		f.start()
		got, err := f.Try(t.Context())
		if c.want == "" {
			var failed *TrialError
			if !errors.As(err, &failed) || len(failed.Attempts) != 2 || strings.Contains(err.Error(), providerKey) {
				t.Errorf("%s: %v", c.name, err)
			}
			continue
		}
		if err != nil || got.Ref != ref(c.want) || got.Switched != c.switched || got.Duration <= 0 {
			t.Errorf("%s: %+v, %v", c.name, got, err)
		}
		eventually(t, "the usage record", func() bool { return len(f.usage()) == 1 })
		if u := f.usage(); u[0].Tool != "d-router" {
			t.Errorf("%s: usage %+v", c.name, u)
		}
	}
}

func TestTryBeforeStart(t *testing.T) {
	f := newFixture(t)
	_, err := f.Try(t.Context())
	wantErr(t, err, ErrNotRunning)
	f.start()
	_, err = f.Try(t.Context())
	wantErr(t, err, ErrNoModel)
	f.add("up", upstream(t, answer))
	f.route("up/m")
	f.SetPaused(true)
	_, err = f.Try(t.Context())
	wantErr(t, err, ErrNotRunning)
}

func TestTryCancelled(t *testing.T) {
	wait, release, _ := waiting()
	defer release()
	f := newFixture(t)
	f.add("up", upstream(t, wait))
	f.route("up/m")
	f.start()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	begin := time.Now()
	_, err := f.Try(ctx)
	wantErr(t, err, context.DeadlineExceeded)
	if d := time.Since(begin); d > time.Second {
		t.Errorf("took %v", d)
	}
}
