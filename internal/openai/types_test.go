package openai

import (
	"encoding/json"
	"testing"
)

func TestMessageContentForms(t *testing.T) {
	cases := []struct{ in, want string }{
		{`"hello"`, "hello"},
		{`null`, ""},
		{`[{"type":"text","text":"a"},{"type":"image_url"},{"type":"text","text":"b"}]`, "ab"},
	}
	for _, c := range cases {
		var m MessageContent
		if err := json.Unmarshal([]byte(c.in), &m); err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if string(m) != c.want {
			t.Errorf("%s: got %q, want %q", c.in, m, c.want)
		}
	}
	var m MessageContent
	if err := json.Unmarshal([]byte(`42`), &m); err == nil {
		t.Error("expected error for numeric content")
	}
}

func TestOutputLimitPrefersMaxCompletionTokens(t *testing.T) {
	a, b := 10, 20
	r := ChatCompletionRequest{MaxTokens: &a, MaxCompletionTokens: &b}
	if got := r.OutputLimit(); got != 20 {
		t.Fatalf("got %d, want 20", got)
	}
	r.MaxCompletionTokens = nil
	if got := r.OutputLimit(); got != 10 {
		t.Fatalf("got %d, want 10", got)
	}
	if got := (&ChatCompletionRequest{}).OutputLimit(); got != 0 {
		t.Fatalf("got %d, want 0", got)
	}
}
