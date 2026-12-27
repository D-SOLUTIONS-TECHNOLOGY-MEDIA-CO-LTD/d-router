package config

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseModelRef(t *testing.T) {
	got, err := ParseModelRef("openrouter/openai/gpt-x")
	if err != nil {
		t.Fatal(err)
	}
	want := ModelRef{Provider: "openrouter", Model: "openai/gpt-x"}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if got.String() != "openrouter/openai/gpt-x" {
		t.Fatalf("String() = %q", got.String())
	}
	for _, in := range []string{"", "abc", "/x", "x/"} {
		if _, err := ParseModelRef(in); err == nil {
			t.Errorf("ParseModelRef(%q): want error", in)
		}
	}
}

func TestSettingsJSONForm(t *testing.T) {
	ref := ModelRef{Provider: "p", Model: "m"}
	s := Settings{
		Port:      20777,
		Providers: []Provider{{ID: "p", Preset: "custom", BaseURL: "https://example.com/v1"}},
		Main:      []ModelRef{ref},
		Fast:      []ModelRef{ref},
		Extra:     []ModelRef{ref},
	}
	got, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"port":20777,` +
		`"providers":[{"id":"p","preset":"custom","base_url":"https://example.com/v1"}],` +
		`"main":[{"provider":"p","model":"m"}],` +
		`"fast":[{"provider":"p","model":"m"}],` +
		`"extra":[{"provider":"p","model":"m"}]}`
	if string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestParseModelRefErrorOmitsInput(t *testing.T) {
	_, err := ParseModelRef("sk-zq9marker")
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), "zq9") {
		t.Fatalf("error echoes input: %v", err)
	}
}

func TestDefaultPort(t *testing.T) {
	if got := Default().Port; got != 20777 {
		t.Fatalf("port = %d, want 20777", got)
	}
}

func TestValidate(t *testing.T) {
	valid := func() Settings {
		s := Default()
		s.Providers = []Provider{{ID: "openai", Preset: "openai"}}
		ref := ModelRef{Provider: "openai", Model: "m"}
		s.Main, s.Fast, s.Extra = []ModelRef{ref}, []ModelRef{ref}, []ModelRef{ref}
		return s
	}
	for name, s := range map[string]Settings{
		"fresh install": Default(),
		"configured":    valid(),
	} {
		if err := s.Validate(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, port := range []int{1024, 65535} {
		s := valid()
		s.Port = port
		if err := s.Validate(); err != nil {
			t.Errorf("port %d: %v", port, err)
		}
	}

	ghost := ModelRef{Provider: "ghost", Model: "m"}
	for name, mutate := range map[string]func(*Settings){
		"unknown provider in main":  func(s *Settings) { s.Main = []ModelRef{ghost} },
		"unknown provider in fast":  func(s *Settings) { s.Fast = []ModelRef{ghost} },
		"unknown provider in extra": func(s *Settings) { s.Extra = []ModelRef{ghost} },
		"empty model":               func(s *Settings) { s.Main = []ModelRef{{Provider: "openai"}} },
		"duplicate ID":              func(s *Settings) { s.Providers = append(s.Providers, Provider{ID: "openai"}) },
		"empty ID":                  func(s *Settings) { s.Providers = append(s.Providers, Provider{}) },
		"slash in ID":               func(s *Settings) { s.Providers = append(s.Providers, Provider{ID: "a/b"}) },
		"port too low":              func(s *Settings) { s.Port = 1023 },
		"port too high":             func(s *Settings) { s.Port = 65536 },
	} {
		s := valid()
		mutate(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}
