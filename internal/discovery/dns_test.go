package discovery

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/router"
)

func ids(bs []*router.Backend) []string {
	out := make([]string, len(bs))
	for i, b := range bs {
		out[i] = b.ID
	}
	return out
}

func TestBackendsForSortsAndDedups(t *testing.T) {
	got := backendsFor([]string{"10.0.0.9", "10.0.0.10", "10.0.0.9", "fd00::1"}, "8000")
	want := []string{"10.0.0.10:8000", "10.0.0.9:8000", "[fd00::1]:8000"}
	if !slices.Equal(ids(got), want) {
		t.Fatalf("got %v, want %v", ids(got), want)
	}
	if got[0].URL != "http://10.0.0.10:8000" || got[2].URL != "http://[fd00::1]:8000" {
		t.Fatalf("URLs %q %q", got[0].URL, got[2].URL)
	}
}

func TestDNSResolvesLocalhost(t *testing.T) {
	lookup, err := DNS("localhost:9000")
	if err != nil {
		t.Fatal(err)
	}
	bs, err := lookup(context.Background())
	if err != nil || len(bs) == 0 {
		t.Fatalf("lookup: %v, %d backends", err, len(bs))
	}
	if _, err := DNS("no-port"); err == nil {
		t.Error("name without port accepted")
	}
}

// Watch passes on changes only, and keeps the last set when lookup fails.
func TestWatch(t *testing.T) {
	answers := []struct {
		addrs []string
		err   error
	}{
		{[]string{"a"}, nil},
		{[]string{"a"}, nil},          // same: no update
		{nil, errors.New("dns down")}, // failure: keep [a]
		{[]string{"a", "b"}, nil},     // grew
		{[]string{}, nil},             // all gone: passed on
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	i := 0
	lookup := func(context.Context) ([]*router.Backend, error) {
		if i >= len(answers) {
			cancel()
			return nil, ctx.Err()
		}
		a := answers[i]
		i++
		return backendsFor(a.addrs, "1"), a.err
	}
	var updates [][]string
	Watch(ctx, time.Millisecond, lookup, func(bs []*router.Backend) { updates = append(updates, ids(bs)) },
		slog.New(slog.NewTextHandler(io.Discard, nil)))

	want := [][]string{{"a:1"}, {"a:1", "b:1"}, {}}
	if len(updates) != len(want) {
		t.Fatalf("updates %v, want %v", updates, want)
	}
	for k := range want {
		if !slices.Equal(updates[k], want[k]) {
			t.Fatalf("update %d = %v, want %v", k, updates[k], want[k])
		}
	}
}
