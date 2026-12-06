package router

import (
	"fmt"
	"math"
	"strings"
	"sync"

	"github.com/artinSha/llm-kv-cache-router/internal/prefix"
)

// PrefixConfig tunes PrefixAware.
type PrefixConfig struct {
	// IndexBlocks is the cache size, in blocks, assumed for each backend.
	// It should match the backends' real cache size.
	IndexBlocks int
	// MinMatchBlocks is the shortest cached match worth following. Many
	// prompts share a block or two of boilerplate; following such short
	// matches would bunch unrelated requests together for no gain.
	MinMatchBlocks int
	// LoadFactor (at least 1) limits how far above average a backend's
	// load may go. It's the trade-off between reusing caches and spreading
	// work: near 1, load stays almost even and cache matches are often
	// overruled; larger values let a backend with a good match get busier
	// before requests go elsewhere.
	LoadFactor float64
	// HashBlocks is how many opening blocks decide where a prompt goes
	// when no backend has a useful match.
	HashBlocks int
	// RingPoints is how many points each backend gets on the hash ring.
	RingPoints int
}

// DefaultPrefixConfig returns settings that match the fake backend's
// defaults (8192 cache blocks).
//
// LoadFactor is 1.0, the strictest limit: no backend may go above the
// average load. In benchmarks, looser limits (1.25, 1.5) reused the cache
// slightly more but queued requests behind busy backends near full load,
// which hurt tail latency (see bench/README.md).
func DefaultPrefixConfig() PrefixConfig {
	return PrefixConfig{
		IndexBlocks:    8192,
		MinMatchBlocks: 4,
		LoadFactor:     1.0,
		HashBlocks:     4,
		RingPoints:     100,
	}
}

// PrefixAware sends each request to the backend most likely to have the
// start of its prompt cached, without letting any backend get much busier
// than the rest.
//
// For each request:
//
//  1. Load limit: a backend may take the request only if its number of
//     unfinished requests is below LoadFactor × the average (counting this
//     request). At least one backend is always under the limit.
//  2. Cache match: among backends under the limit, pick the one the index
//     says holds the longest start of this prompt, if that's at least
//     MinMatchBlocks long. Ties go to the less busy backend.
//  3. Otherwise, hash the prompt's opening onto a ring of backends and
//     take the first one under the limit, going round the ring. Prompts
//     with the same opening (say, the same agent's system prompt) go to
//     the same backend, so its cache is reused even on a conversation's
//     first turn. If that backend is busy, they go to the next one on the
//     ring rather than anywhere.
//
// This is "consistent hashing with bounded loads" (Mirrokni et al., 2018)
// with a cache-match step in front.
type PrefixAware struct {
	cfg   PrefixConfig
	index *prefix.Index

	mu        sync.Mutex
	load      map[string]int // backend ID -> unfinished requests
	ring      *hashRing      // rebuilt when the set of backends changes
	ringKey   string         // which backends ring was built for
	decisions Decisions
}

// Decisions counts how PrefixAware made its choices, to show in results
// how often cache matches were followed or overruled.
type Decisions struct {
	Match    int `json:"match"`     // followed a cache match (step 2)
	Hashed   int `json:"hashed"`    // no useful match; placed by the ring (step 3)
	NoBlocks int `json:"no_blocks"` // prompt shorter than one block; sent to the least busy backend
	// Overruled counts requests whose best match was on a backend over
	// the load limit, so they went elsewhere.
	Overruled int `json:"overruled"`
}

// NewPrefixAware returns a prefix-aware policy. It panics if LoadFactor is
// below 1, which would leave no backend under the limit.
func NewPrefixAware(cfg PrefixConfig) *PrefixAware {
	if cfg.LoadFactor < 1 {
		panic(fmt.Sprintf("router: LoadFactor %v must be at least 1", cfg.LoadFactor))
	}
	cfg.MinMatchBlocks = max(cfg.MinMatchBlocks, 1)
	cfg.HashBlocks = max(cfg.HashBlocks, 1)
	cfg.RingPoints = max(cfg.RingPoints, 1)
	return &PrefixAware{
		cfg:   cfg,
		index: prefix.NewIndex(cfg.IndexBlocks),
		load:  make(map[string]int),
	}
}

func (p *PrefixAware) Name() string { return "prefix" }

// Index returns the policy's cache index, e.g. to forget a backend that
// left the pool.
func (p *PrefixAware) Index() *prefix.Index { return p.index }

// Decisions returns how choices have been made so far.
func (p *PrefixAware) Decisions() Decisions {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.decisions
}

func (p *PrefixAware) Pick(req *Request, candidates []*Backend) (*Backend, error) {
	if len(candidates) == 0 {
		return nil, ErrNoBackends
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(req.BlockHashes) == 0 {
		p.decisions.NoBlocks++
		return p.leastBusy(candidates), nil
	}

	// Step 1: the load limit.
	total := 0
	for _, b := range candidates {
		total += p.load[b.ID]
	}
	limit := int(math.Ceil(p.cfg.LoadFactor * float64(total+1) / float64(len(candidates))))
	underLimit := func(b *Backend) bool { return p.load[b.ID] < limit }

	// Step 2: the longest cache match among backends under the limit.
	var best *Backend
	bestMatch, anyMatch := 0, 0
	for _, b := range candidates {
		m := p.index.Match(b.ID, req.BlockHashes)
		anyMatch = max(anyMatch, m)
		if !underLimit(b) {
			continue
		}
		if m > bestMatch || (m == bestMatch && best != nil && p.load[b.ID] < p.load[best.ID]) {
			best, bestMatch = b, m
		}
	}
	if anyMatch >= p.cfg.MinMatchBlocks && bestMatch < anyMatch {
		p.decisions.Overruled++
	}
	if bestMatch >= p.cfg.MinMatchBlocks {
		p.decisions.Match++
		return best, nil
	}

	// Step 3: place by the prompt's opening, skipping busy backends.
	p.decisions.Hashed++
	key := req.BlockHashes[min(p.cfg.HashBlocks, len(req.BlockHashes))-1]
	for _, b := range p.ringFor(candidates).order(key) {
		if underLimit(b) {
			return b, nil
		}
	}
	return p.leastBusy(candidates), nil // not reached: some backend is always under the limit
}

// Started counts the request against b and records that b now has its
// prompt cached. Recording at the start means a conversation's next turn
// follows this one even if it arrives before this one finishes.
func (p *PrefixAware) Started(b *Backend, req *Request) {
	p.mu.Lock()
	p.load[b.ID]++
	p.mu.Unlock()
	p.index.Record(b.ID, req.BlockHashes)
}

// Finished stops counting the request against b.
func (p *PrefixAware) Finished(b *Backend, _ *Request, _ error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.load[b.ID]--
	if p.load[b.ID] <= 0 {
		delete(p.load, b.ID)
	}
}

// leastBusy returns the candidate with the fewest unfinished requests
// (the first, on a tie). Caller holds p.mu.
func (p *PrefixAware) leastBusy(candidates []*Backend) *Backend {
	best := candidates[0]
	for _, b := range candidates[1:] {
		if p.load[b.ID] < p.load[best.ID] {
			best = b
		}
	}
	return best
}

// ringFor returns the hash ring for these backends, building a new one
// if the set changed. Caller holds p.mu.
func (p *PrefixAware) ringFor(candidates []*Backend) *hashRing {
	ids := make([]string, len(candidates))
	for i, b := range candidates {
		ids[i] = b.ID
	}
	key := strings.Join(ids, "\x00")
	if p.ring == nil || p.ringKey != key {
		p.ring = newHashRing(candidates, p.cfg.RingPoints)
		p.ringKey = key
	}
	return p.ring
}
