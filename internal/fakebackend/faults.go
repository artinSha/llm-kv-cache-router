package fakebackend

import (
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"sync"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
)

// Faults are failure modes that can be switched on at runtime, so the
// gateway's health checks, circuit breaking and retries can be tested
// against a backend that misbehaves in controlled ways. Killing the process
// covers the "backend dies" case and needs no setting here.
type Faults struct {
	// ErrorRate is the fraction of requests, 0 to 1, that fail at once
	// with HTTP 500.
	ErrorRate float64 `json:"error_rate"`
	// SlowFactor multiplies prefill and decode time. 1 is normal speed;
	// values below 1 are treated as 1.
	SlowFactor float64 `json:"slow_factor"`
	// Unhealthy makes /health return 503. Requests are still served, so
	// a test can check the gateway stops sending them.
	Unhealthy bool `json:"unhealthy"`
}

// faultState holds the current faults and a seeded random source, so which
// requests fail is reproducible for a given seed and arrival order.
type faultState struct {
	mu     sync.Mutex
	faults Faults
	rng    *rand.Rand
}

func newFaultState(seed uint64) *faultState {
	return &faultState{
		faults: Faults{SlowFactor: 1},
		rng:    rand.New(rand.NewPCG(seed, seed)),
	}
}

func (f *faultState) get() Faults {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.faults
}

func (f *faultState) set(v Faults) {
	v.ErrorRate = min(max(v.ErrorRate, 0), 1)
	v.SlowFactor = max(v.SlowFactor, 1)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.faults = v
}

// shouldFail decides whether this request gets an injected error.
func (f *faultState) shouldFail() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.faults.ErrorRate > 0 && f.rng.Float64() < f.faults.ErrorRate
}

// handleFaults serves GET (read the current faults) and PUT (replace them)
// on /admin/faults. PUT takes the whole Faults object; fields left out
// reset to their zero value, with SlowFactor clamped to 1.
func (s *Server) handleFaults(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPut {
		var v Faults
		if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
			openai.WriteError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
			return
		}
		s.faults.set(v)
	}
	openai.WriteJSON(w, http.StatusOK, s.faults.get())
}

// handleHealth reports whether the backend wants traffic.
func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	if s.faults.get().Unhealthy {
		http.Error(w, "unhealthy", http.StatusServiceUnavailable)
		return
	}
	w.Write([]byte("ok\n"))
}
