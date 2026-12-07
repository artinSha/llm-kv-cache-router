// Package discovery finds backends by looking up a DNS name that lists
// one address per backend.
//
// On Kubernetes, a "headless" Service gives exactly that: its name
// resolves to the addresses of the Service's ready pods. As the autoscaler
// adds and removes backend pods, the answer changes, and the gateway picks
// up the change on its next lookup. This needs only the standard library,
// not a Kubernetes client.
package discovery

import (
	"cmp"
	"context"
	"log/slog"
	"net"
	"slices"
	"time"

	"github.com/artinSha/llm-kv-cache-router/internal/router"
)

// LookupFunc returns the current backends.
type LookupFunc func(ctx context.Context) ([]*router.Backend, error)

// DNS returns a LookupFunc for hostPort ("name:port"): one backend per
// address name resolves to, with ID "address:port", sorted by ID so the
// order is stable (routing policies depend on it).
func DNS(hostPort string) (LookupFunc, error) {
	host, port, err := net.SplitHostPort(hostPort)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) ([]*router.Backend, error) {
		addrs, err := net.DefaultResolver.LookupHost(ctx, host)
		if err != nil {
			return nil, err
		}
		return backendsFor(addrs, port), nil
	}, nil
}

func backendsFor(addrs []string, port string) []*router.Backend {
	out := make([]*router.Backend, 0, len(addrs))
	for _, a := range addrs {
		id := net.JoinHostPort(a, port)
		out = append(out, &router.Backend{ID: id, URL: "http://" + id})
	}
	slices.SortFunc(out, func(a, b *router.Backend) int { return cmp.Compare(a.ID, b.ID) })
	return slices.CompactFunc(out, func(a, b *router.Backend) bool { return a.ID == b.ID })
}

// Watch calls lookup now and then every interval until ctx ends, and calls
// update whenever the set of backends changes.
//
// A failed lookup keeps the last known set: a DNS hiccup shouldn't empty
// the pool. An empty answer is a real change, though (all pods gone), and
// is passed on.
func Watch(ctx context.Context, interval time.Duration, lookup LookupFunc, update func([]*router.Backend), log *slog.Logger) {
	var current []string // IDs last passed to update; nil = none yet
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		backends, err := lookup(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			log.Warn("backend lookup failed; keeping the last known backends", "err", err)
		case err == nil:
			ids := make([]string, len(backends))
			for i, b := range backends {
				ids[i] = b.ID
			}
			if current == nil || !slices.Equal(ids, current) {
				current = ids
				log.Info("backends changed", "backends", ids)
				update(backends)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
