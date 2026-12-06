package main

import "testing"

func TestParseBackends(t *testing.T) {
	bs, err := parseBackends("http://localhost:8001/, b=http://10.0.0.2:8000")
	if err != nil {
		t.Fatal(err)
	}
	if len(bs) != 2 {
		t.Fatalf("got %d backends", len(bs))
	}
	if bs[0].ID != "localhost:8001" || bs[0].URL != "http://localhost:8001" {
		t.Errorf("backend 0 = %+v", bs[0])
	}
	if bs[1].ID != "b" || bs[1].URL != "http://10.0.0.2:8000" {
		t.Errorf("backend 1 = %+v", bs[1])
	}

	for _, bad := range []string{"", "localhost:8001", "a=http://x:1,a=http://y:2"} {
		if _, err := parseBackends(bad); err == nil {
			t.Errorf("parseBackends(%q) accepted invalid input", bad)
		}
	}
}
