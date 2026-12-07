package metrics

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

func scrape(t *testing.T, m *Metrics) string {
	t.Helper()
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	b, _ := io.ReadAll(rec.Body)
	return string(b)
}

func TestScrapeShowsMetrics(t *testing.T) {
	m := New()
	m.Requests.WithLabelValues("/v1/chat/completions", "200").Inc()
	m.BackendInFlight.WithLabelValues("b0").Set(3)
	m.GaugeFunc("gateway_queue_waiting", "test", func() float64 { return 7 })
	m.BackendUp(func() map[string]bool { return map[string]bool{"b1": false, "b0": true} })

	out := scrape(t, m)
	for _, want := range []string{
		`gateway_requests_total{code="200",route="/v1/chat/completions"} 1`,
		`gateway_backend_in_flight{backend="b0"} 3`,
		`gateway_queue_waiting 7`,
		`gateway_backend_up{backend="b0"} 1`,
		`gateway_backend_up{backend="b1"} 0`,
		`gateway_ttft_seconds_bucket`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("scrape lacks %q", want)
		}
	}
}

func TestForgetBackend(t *testing.T) {
	m := New()
	m.BackendRequests.WithLabelValues("gone").Inc()
	m.ForgetBackend("gone")
	if strings.Contains(scrape(t, m), `backend="gone"`) {
		t.Error("removed backend still reported")
	}
}
