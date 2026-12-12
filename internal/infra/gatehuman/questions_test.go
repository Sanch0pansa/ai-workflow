package gatehuman

import "testing"

func TestParseAnswer(t *testing.T) {
	for _, text := range []string{`{"decision":"approve","comment":"ok"}`, `{"decision":"reject","comment":"fix"}`} {
		if _, err := ParseAnswer(text); err != nil {
			t.Errorf("%s: %v", text, err)
		}
	}
	for _, text := range []string{`{"decision":"maybe"}`, `{"decision":"approve","extra":1}`, `{"decision":"approve"} {}`} {
		if _, err := ParseAnswer(text); err == nil {
			t.Errorf("accepted %s", text)
		}
	}
}
