package provider

import "testing"

func TestBadKey(t *testing.T) {
	for body, want := range map[string]bool{
		`[{"error":{"code":400,"message":"API key not valid. Please pass a valid API key.","status":"INVALID_ARGUMENT"}}]`: true,
		`{"error":{"code":400,"message":"x","details":[{"@type":"a"},{"reason":"API_KEY_INVALID"}]}}`:                      true,
		`{"error":{"message":"x","code":"invalid_api_key"}}`:                                                               true,
		`{"code":"invalid","error":"Incorrect API key provided: xa***."}`:                                                  true,

		`{"error":{"message":"Invalid value: 'why is my API key not valid? api_key_invalid'"}}`:                   false,
		`{"error":{"message":"Bad field"},"request":{"messages":[{"content":"API key not valid"}]}}`:              false,
		`{"error":{"message":"Bad field","details":[{"field":"API_KEY_INVALID"},1]},"message":"invalid api key"}`: false,
		`invalid api key`: false,
		``:                false,
	} {
		if got := ParseAPIError([]byte(body)).BadKey(); got != want {
			t.Errorf("%s: %t", body, got)
		}
	}
}

func TestWrappedAPIError(t *testing.T) {
	for raw, want := range map[string]string{
		`"{\"error\":{\"message\":\"inner\"}}"`: "inner",
		`{"error":{"message":"inner"}}`:         "inner",
		`"plain text"`:                          "plain text",
	} {
		e := ParseAPIError([]byte(`{"error":{"message":"outer","metadata":{"raw":` + raw + `}}}`))
		if e.Message != "outer" || e.Wrapped == nil || e.Wrapped.Message != want {
			t.Errorf("%s: %+v", raw, e)
		}
	}
}
