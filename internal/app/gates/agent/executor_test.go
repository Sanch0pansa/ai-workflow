package agent

import "testing"

func TestParseResponse(t *testing.T) {
	for _, input := range []string{`{"decision":"unknown","comment":""}`, `{"decision":"approve","unknown":1}`, `{"decision":"approve"} {}`, `not json`} {
		if _, err := parseResponse(input); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
	for _, input := range []string{`{"decision":"approve","comment":"ok"}`, `{"decision":"reject","comment":"fix"}`} {
		if _, err := parseResponse(input); err != nil {
			t.Errorf("rejected %s: %v", input, err)
		}
	}
}
