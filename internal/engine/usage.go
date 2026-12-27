package engine

import (
	"fmt"
	"net/http"
	"regexp"
	"time"

	"drouter/internal/router"
	"drouter/internal/store"
)

// fieldName matches the names that are logged. A tool could send anything as a name.
var fieldName = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)

// record stores and logs one request.
func (e *Engine) record(tool string, o router.Outcome, d time.Duration) {
	err := e.store.AddUsage(store.Usage{
		At: time.Now().Add(-d), Provider: o.Ref.Provider, Model: o.Ref.Model, Tool: tool,
		InTokens: o.Usage.In, OutTokens: o.Usage.Out, Status: o.Status, DurationMS: int(d.Milliseconds()),
		Switched: switched(o),
	})
	if err != nil {
		e.log.Error("usage was not recorded", "error", err)
	}

	e.learn(tool, o)
	defer e.changed()

	attrs := []any{"tool", tool, "status", o.Status, "ms", d.Milliseconds()}
	if o.Ref.Provider != "" {
		attrs = append(attrs, "model", o.Ref.String())
	}
	if len(o.Attempts) > 0 {
		var failed []string
		for _, a := range o.Attempts {
			failed = append(failed, fmt.Sprintf("%s: %s (%d)", a.Ref, a.Reason, a.Status))
		}
		attrs = append(attrs, "failed", failed)
	}
	var dropped []string
	for _, name := range o.Dropped {
		if fieldName.MatchString(name) {
			dropped = append(dropped, name)
		}
	}
	if dropped != nil {
		attrs = append(attrs, "dropped", dropped)
	}
	e.log.Info("request", attrs...)
}

// switched reports that the answer came from another entry than the first tried.
func switched(o router.Outcome) bool {
	return o.Status == http.StatusOK && len(o.Attempts) > 0 && o.Attempts[0].Ref != o.Ref
}
