package main

import "testing"

func TestPresetArg(t *testing.T) {
	cases := []struct {
		want string
		args []string
	}{
		{"default", []string{"-sessions", "5"}},
		{"long-context", []string{"-sessions", "5", "-preset", "long-context"}},
		{"a", []string{"--preset", "a"}},
		{"b", []string{"-preset=b", "-o", "x"}},
		{"c", []string{"--preset=c"}},
		{"default", []string{"-model", "preset", "-sessions", "5"}}, // "preset" as a value
	}
	for _, c := range cases {
		want, args := c.want, c.args
		if got := presetArg(args); got != want {
			t.Errorf("presetArg(%q) = %q, want %q", args, got, want)
		}
	}
}
