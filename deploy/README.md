# Deployment

Three ways to run the stack, from simplest to most realistic.

## 1. Plain processes

See `bench/run_sweep.sh`: fake backends and the gateway as local processes,
with a static backend list (`-backends b0=http://...,b1=http://...`). This is
what the benchmarks use.

## 2. Docker compose

```sh
docker compose -f deploy/compose/compose.yaml up --build -d
curl localhost:8000/v1/chat/completions -d '{"messages":[{"role":"user","content":"hi"}],"max_tokens":8}'
docker compose -f deploy/compose/compose.yaml --profile bench build loadgen
docker compose -f deploy/compose/compose.yaml run --rm -e RATE=30 loadgen
docker compose -f deploy/compose/compose.yaml up -d --scale fakebackend=6 --no-recreate
open http://localhost:9090            # Prometheus
docker compose -f deploy/compose/compose.yaml down
```

The gateway, 4 fake backends and Prometheus. The gateway finds backends
through Docker's DNS: the service name `fakebackend` resolves to one address
per replica. That's the same mechanism it uses on Kubernetes, so scaling
the service adds backends without restarting anything.

## 3. Kubernetes (kind) with autoscaling

```sh
deploy/kind/up.sh                                   # cluster, Prometheus, KEDA, stack
bench/autoscale.sh bench/results/<date>-autoscale   # load test that makes it scale
kind delete cluster --name kv-router                # remove everything
```

`up.sh` builds the images, loads them into a local kind cluster (no
registry needed), and installs Prometheus and KEDA at pinned chart versions.

### How the pieces fit

```
             ┌────────────┐  scrapes /metrics every 5 s  ┌────────────┐
 clients ──▶ │  gateway   │ ◀─────────────────────────── │ Prometheus │
             └────────────┘                              └────────────┘
                   │ looks up DNS every 5 s                    ▲ sum(gateway_requests_active)
                   ▼                                           │
     headless Service "fakebackend" ──▶ pod IPs          ┌────────────┐
                   │                                     │    KEDA    │
                   ▼                                     └────────────┘
         backend pods (Deployment) ◀── replicas = ceil(active / 12) ──┘
```

- **Finding backends.** The backends' Service is *headless*: its DNS name
  returns every ready pod's address rather than one virtual IP. The gateway
  needs to address each backend itself, because the point of cache-aware
  routing is choosing *which* backend gets a request. A normal Service would
  spread requests itself and undo that.
- **What to scale on.** `gateway_requests_active` counts requests admitted
  and not finished: waiting in the gateway's queue or running at a backend.
  KEDA sets replicas to `ceil(active / 12)`, so each backend is aimed at 12
  of its 16 slots.
  - *Not CPU*: a backend's capacity is its slots (on a GPU server, CPU
    says little about load).
  - *Not the waiting count alone*: it's zero until every backend is full,
    so it can't say how many backends are needed, or when to remove some.
- **The queue follows the pool.** `-max-running-per-backend 20` lets the
  gateway run 20 requests per backend at once (25% above the 16 slots; see
  `bench/README.md` for why not exactly 16), adjusting as backends come
  and go.
- **Removing a backend safely (draining).** On scale-down the pod leaves the
  DNS answer; `preStop` keeps it serving for 8 s while the gateway's next
  lookup drops it; then SIGTERM lets running requests finish. A request
  that still reaches it is refused and retried on another backend.
- **Scaling down slowly.** Each removed backend takes its cache with it, so
  scale-down removes one pod per 15 s, and only once no HPA reading in the
  last minute called for more. That minute counts from the last high
  reading, not from when the load drops, so it can end sooner after a
  drop (35 s in the measured run; see `bench/README.md`).
- **One gateway.** The prefix policy's picture of the backends' caches is
  in the gateway's memory. Several gateways would each see part of the
  traffic and route worse. Sharing that state is not done yet.

To use real models, replace the fake backend's image and arguments with
vLLM's (it serves the same API), check a server with `cmd/preflight`, and
set the gateway's `-index-blocks` as preflight suggests: the gateway
counts its blocks in its own estimated tokens, so it's vLLM's cache size
converted to those, not vLLM's block count. See `bench/VLLM.md`.
