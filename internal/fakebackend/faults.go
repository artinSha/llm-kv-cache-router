package fakebackend

import (
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"sync"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
)

// Faults are ways to make the server misbehave on purpose, switched on
// while it runs, to test how the gateway copes. (To test a server dying,
// just stop the process.)
type Faults struct {
	ErrorRate  float64 `json:"error_rate"`  // share of requests (0–1) failed at once with HTTP 500
	SlowFactor float64 `json:"slow_factor"` // multiplies all timings; 1 = normal speed, minimum 1
	Unhealthy  bool    `json:"unhealthy"`   // /health reports failure, but requests are still served
}

// faultState holds the current faults. A seeded random generator picks
// which requests fail, so the same seed and request order fail the same
// requests.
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

// shouldFail decides whether to fail this request on purpose.
func (f *faultState) shouldFail() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.faults.ErrorRate > 0 && f.rng.Float64() < f.faults.ErrorRate
}

// handleFaults serves /admin/faults: GET shows the current faults, PUT
// replaces them (fields left out are reset).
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

// handleHealth answers health checks: 200 if healthy, 503 if not.
func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	if s.faults.get().Unhealthy {
		http.Error(w, "unhealthy", http.StatusServiceUnavailable)
		return
	}
	w.Write([]byte("ok\n"))
}
