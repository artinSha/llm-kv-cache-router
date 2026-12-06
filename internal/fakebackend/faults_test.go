package fakebackend

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func putFaults(t *testing.T, srv *httptest.Server, body string) Faults {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPut, srv.URL+"/admin/faults", strings.NewReader(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var f Faults
	json.NewDecoder(resp.Body).Decode(&f)
	return f
}

func get(t *testing.T, srv *httptest.Server, path string) int {
	t.Helper()
	resp, err := http.Get(srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestHealthFollowsUnhealthyFault(t *testing.T) {
	srv := httptest.NewServer(New(testConfig()).Handler())
	defer srv.Close()

	if code := get(t, srv, "/health"); code != http.StatusOK {
		t.Fatalf("healthy: status %d", code)
	}
	putFaults(t, srv, `{"unhealthy":true}`)
	if code := get(t, srv, "/health"); code != http.StatusServiceUnavailable {
		t.Fatalf("unhealthy: status %d, want 503", code)
	}
}

func TestErrorRate(t *testing.T) {
	srv := httptest.NewServer(New(testConfig()).Handler())
	defer srv.Close()

	putFaults(t, srv, `{"error_rate":1}`)
	if code := post(t, srv, "/v1/completions", `{"prompt":"x","max_tokens":1}`).StatusCode; code != 500 {
		t.Fatalf("error_rate 1: status %d, want 500", code)
	}

	putFaults(t, srv, `{"error_rate":0.5}`)
	failed := 0
	for range 200 {
		if post(t, srv, "/v1/completions", `{"prompt":"x","max_tokens":1}`).StatusCode == 500 {
			failed++
		}
	}
	if failed < 70 || failed > 130 {
		t.Errorf("error_rate 0.5: %d/200 failed", failed)
	}
}

func TestSlowFactor(t *testing.T) {
	cfg := testConfig()
	cfg.DecodePerToken = 5 * time.Millisecond
	srv := httptest.NewServer(New(cfg).Handler())
	defer srv.Close()

	timeIt := func() time.Duration {
		start := time.Now()
		post(t, srv, "/v1/completions", `{"prompt":"x","max_tokens":11}`)
		return time.Since(start)
	}
	normal := timeIt()
	putFaults(t, srv, `{"slow_factor":4}`)
	slow := timeIt()
	if slow < 3*normal {
		t.Errorf("slow_factor 4: %v vs normal %v", slow, normal)
	}
}

func TestFaultsAreClamped(t *testing.T) {
	srv := httptest.NewServer(New(testConfig()).Handler())
	defer srv.Close()
	f := putFaults(t, srv, `{"error_rate":7,"slow_factor":0}`)
	if f.ErrorRate != 1 || f.SlowFactor != 1 {
		t.Fatalf("got %+v, want error_rate 1, slow_factor 1", f)
	}
}

func TestStatsCountCacheHits(t *testing.T) {
	srv := httptest.NewServer(New(testConfig()).Handler())
	defer srv.Close()

	post(t, srv, "/v1/chat/completions", chatBody("a", ""))
	post(t, srv, "/v1/chat/completions", chatBody("b", ""))

	resp, err := http.Get(srv.URL + "/stats")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var st Stats
	json.NewDecoder(resp.Body).Decode(&st)
	if st.Requests != 2 || st.CachedTokens == 0 || st.CacheHitRate <= 0 || st.CacheHitRate >= 1 {
		t.Fatalf("unexpected stats: %+v", st)
	}
}
