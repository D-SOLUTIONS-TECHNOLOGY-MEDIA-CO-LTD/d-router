package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/zalando/go-keyring"
)

const service = "D-Router M0"

func (a *actions) serve() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /state", func(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(a.state()) })
	mux.HandleFunc("GET /sse", stream)
	do := func(name string, f func() error) {
		mux.HandleFunc("POST /do/"+name, func(w http.ResponseWriter, r *http.Request) { reply(w, "", f()) })
	}
	plain := func(f func()) func() error { return func() error { f(); return nil } }
	do("show", plain(a.show))
	do("hide", plain(a.hide))
	do("close", plain(func() { a.win.Close() }))
	do("autostart-on", a.app.Autostart.Enable)
	do("autostart-off", a.app.Autostart.Disable)
	do("update", plain(func() { go a.update() }))
	do("quit", plain(func() { time.AfterFunc(200*time.Millisecond, a.app.Quit) }))
	mux.HandleFunc("POST /do/keychain-set", func(w http.ResponseWriter, r *http.Request) {
		value, err := io.ReadAll(r.Body)
		if err == nil {
			err = keyring.Set(service, r.FormValue("name"), string(value))
		}
		reply(w, "", err)
	})
	mux.HandleFunc("GET /do/keychain-get", func(w http.ResponseWriter, r *http.Request) {
		value, err := keyring.Get(service, r.FormValue("name"))
		reply(w, value, err)
	})
	mux.HandleFunc("POST /do/keychain-delete", func(w http.ResponseWriter, r *http.Request) {
		reply(w, "", keyring.Delete(service, r.FormValue("name")))
	})

	// After an update, the old process can hold the port for a moment.
	for range 20 {
		ln, err := net.Listen("tcp", "127.0.0.1:20778")
		if err == nil {
			log.Fatal(http.Serve(ln, mux))
		}
		log.Print(err)
		time.Sleep(500 * time.Millisecond)
	}
	log.Fatal("port 20778 stays in use")
}

func reply(w http.ResponseWriter, value string, err error) {
	switch {
	case errors.Is(err, keyring.ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	case value == "":
		w.WriteHeader(http.StatusNoContent)
	default:
		io.WriteString(w, value)
	}
}

func stream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		if _, err := fmt.Fprintf(w, "data: %d\n\n", time.Now().UnixMilli()); err != nil {
			return
		}
		w.(http.Flusher).Flush()
		select {
		case <-tick.C:
		case <-r.Context().Done():
			return
		}
	}
}
