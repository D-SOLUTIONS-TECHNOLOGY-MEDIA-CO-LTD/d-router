package toolconfig

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

var (
	secretName = regexp.MustCompile(`(?i)token|key|secret|password|helper|authorization|credential|cookie`)
	headerName = regexp.MustCompile(`(?i)headers$`)
	urlUser    = regexp.MustCompile(`://\S*@`)
	urlQuery   = regexp.MustCompile(`\?[^#\s]*`)
)

// display returns a value for people. Strings come without quotes.
func display(name, raw string, decode func(string) (any, error)) string {
	if raw == "" {
		return ""
	}
	v, err := decode(raw)
	if err != nil {
		return "****"
	}
	v = mask(name, v)
	if s, ok := v.(string); ok {
		return s
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return "****"
	}
	return strings.TrimSpace(b.String())
}

func mask(name string, v any) any {
	if headerName.MatchString(name) {
		return maskAll(v)
	}
	if secretName.MatchString(name) {
		return maskText(v)
	}
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, child := range v {
			out[k] = mask(k, child)
		}
		return out
	case []any:
		out := []any{}
		for _, child := range v {
			out = append(out, mask("", child))
		}
		return out
	case string:
		return maskURL(v)
	}
	return v
}

func maskText(v any) string {
	if s, ok := v.(string); ok && len(s) >= 12 {
		return "****" + s[len(s)-4:]
	}
	return "****"
}

// maskAll masks every value in v and keeps the names.
func maskAll(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, child := range v {
			out[k] = maskAll(child)
		}
		return out
	case []any:
		out := []any{}
		for _, child := range v {
			out = append(out, maskAll(child))
		}
		return out
	}
	return maskText(v)
}

// maskURL hides the login and the query values of addresses in s.
func maskURL(s string) string {
	if !strings.Contains(s, "://") {
		return s
	}
	s = urlUser.ReplaceAllString(s, "://****@")
	return urlQuery.ReplaceAllStringFunc(s, func(q string) string {
		parts := strings.Split(q[1:], "&")
		for i, p := range parts {
			if name, _, ok := strings.Cut(p, "="); ok {
				parts[i] = name + "=****"
			} else if p != "" {
				parts[i] = "****"
			}
		}
		return "?" + strings.Join(parts, "&")
	})
}
