package api

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/artinSha/llm-kv-cache-router/internal/router"
)

func TestMetricsRecordStreamedRequest(t *testing.T) {
	backends := startBackends(t, 1, zeroCost())
	gw := startGateway(t, router.NewRoundRobin(), backends)

	resp := postJSON(t, gw.URL+"/v1/chat/completions",
		`{"messages":[{"role":"user","content":"hello there"}],"max_tokens":4,"stream":true,"stream_options":{"include_usage":true}}`)
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	postJSON(t, gw.URL+"/v1/chat/completions", `{not json`) // a 400

	mr, err := http.Get(gw.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer mr.Body.Close()
	b, _ := io.ReadAll(mr.Body)
	out := string(b)
	for _, want := range []string{
		`gateway_requests_total{code="200",route="/v1/chat/completions"} 1`,
		`gateway_requests_total{code="400",route="/v1/chat/completions"} 1`,
		`gateway_backend_requests_total{backend="a"} 1`,
		`gateway_backend_in_flight{backend="a"} 0`,
		`gateway_ttft_seconds_count 1`,
		`gateway_inter_token_seconds_count`, // several events after the first
		`gateway_requests_active 0`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("metrics lack %q", want)
		}
	}
	if strings.Contains(out, "gateway_prompt_tokens_total 0\n") {
		t.Error("prompt tokens from the usage event not counted")
	}
}
