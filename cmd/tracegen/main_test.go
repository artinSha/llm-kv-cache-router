package main

import "testing"

func TestPresetArg(t *testing.T) {
	cases := map[string][]string{
		"default":      {"-sessions", "5"},
		"long-context": {"-sessions", "5", "-preset", "long-context"},
		"a":            {"--preset", "a"},
		"b":            {"-preset=b", "-o", "x"},
		"c":            {"--preset=c"},
	}
	for want, args := range cases {
		if got := presetArg(args); got != want {
			t.Errorf("presetArg(%q) = %q, want %q", args, got, want)
		}
	}
}
