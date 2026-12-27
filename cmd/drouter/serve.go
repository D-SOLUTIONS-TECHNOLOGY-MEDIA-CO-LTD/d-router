package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"drouter/internal/engine"
)

func (a *app) serve([]string) error {
	e, tools, err := a.open(slog.New(slog.NewTextHandler(a.stderr, nil)))
	if err != nil {
		return err
	}
	defer e.Close()
	ignoreBrokenPipe() // stopping has to go on when nobody reads the output any more
	port := e.Settings().Port
	if err := e.Start(); errors.Is(err, engine.ErrPortBusy) {
		return fmt.Errorf("%w.\nClose that program, or choose another port: %s", err, a.hint("port <number>"))
	} else if err != nil {
		return err
	}
	a.print("D-Router is running at %s\nPress Ctrl+C to stop.\n", address(port))
	if len(e.Settings().Main) == 0 {
		a.print("No main model is set, so every request will fail. Stop D-Router and run: %s\n", a.hint("route set main <provider/model>"))
	}

	var failed error
	select {
	case <-a.ctx.Done():
	case err := <-e.Failures():
		failed = fmt.Errorf("the server has stopped by itself: %w.\nStart it again: %s", err, a.hint("serve"))
	}
	a.print("Stopping ...\n")
	err = e.Stop(context.Background())
	for _, t := range tools.Status() {
		if t.Connected {
			a.print("%s still points to D-Router and will not work until you run `%s` again.\nTo put its previous settings back: %s\n",
				t.Name, a.hint("serve"), a.hint("tool disconnect "+t.ID))
		}
	}
	return errors.Join(failed, err)
}
