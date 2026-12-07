#!/usr/bin/env bash
# Run the three-phase load test (deploy/k8s/loadgen-job.yaml) on the kind
# cluster and record how the backend pool scales.
#
# Usage: bench/autoscale.sh <out_dir>      (after deploy/kind/up.sh)
#
# Writes:
#   scaling.csv   every 5 s: desired and ready backend replicas, and the
#                 gateway's own view (backends known, requests active and
#                 waiting), read through the Kubernetes API's service proxy
#   <phase>.csv   loadgen's per-request results for each phase
#   phases.txt    phase start/end times (unix seconds)
#   meta.json
# then runs bench/autoscale.py to summarize.
set -euo pipefail
# Keep the Mac awake for the whole run: in idle sleep every process and
# clock pauses, which distorts the measurements (this happened; see
# bench/README.md). caffeinate is macOS-only; elsewhere this is skipped.
if command -v caffeinate >/dev/null && [ -z "${KV_AWAKE:-}" ]; then
  KV_AWAKE=1 exec caffeinate -i "$0" "$@"
fi
OUT=${1:?usage: autoscale.sh <out_dir>}
ROOT=$(cd "$(dirname "$0")/.." && pwd)
START=$(date +%s)  # for the sleep check at the end
NS=kv-router
mkdir -p "$OUT"
k() { kubectl -n "$NS" "$@"; }

gateway_metric() { # sum of a gateway metric, from its /metrics page
  kubectl get --raw "/api/v1/namespaces/$NS/services/gateway:8000/proxy/metrics" 2>/dev/null |
    awk -v m="$1" '$1 == m || index($1, m "{") == 1 { s += $2 } END { print s + 0 }'
}

k delete job loadgen --ignore-not-found --wait >/dev/null
k apply -f "$ROOT/deploy/k8s/loadgen-job.yaml" >/dev/null
echo "load test started; recording scaling every 5 s" >&2

echo "unix_s,desired_replicas,ready_replicas,gateway_backends,requests_active,queue_waiting" > "$OUT/scaling.csv"
while true; do
  desired=$(k get deploy fakebackend -o jsonpath='{.spec.replicas}')
  ready=$(k get deploy fakebackend -o jsonpath='{.status.readyReplicas}')
  echo "$(date +%s),$desired,${ready:-0},$(gateway_metric gateway_backends),$(gateway_metric gateway_requests_active),$(gateway_metric gateway_queue_waiting)" >> "$OUT/scaling.csv"
  status=$(k get job loadgen -o jsonpath='{.status.succeeded}{.status.failed}')
  [ -n "$status" ] && break
  sleep 5
done
# Keep recording a little longer to see the scale-down settle.
for _ in $(seq 24); do
  sleep 5
  desired=$(k get deploy fakebackend -o jsonpath='{.spec.replicas}')
  ready=$(k get deploy fakebackend -o jsonpath='{.status.readyReplicas}')
  echo "$(date +%s),$desired,${ready:-0},$(gateway_metric gateway_backends),$(gateway_metric gateway_requests_active),$(gateway_metric gateway_queue_waiting)" >> "$OUT/scaling.csv"
done

# Split the job's log into phase times and per-phase CSVs.
k logs job/loadgen > "$OUT/job.log"
grep '^phase ' "$OUT/job.log" > "$OUT/phases.txt"
awk '/^=== /{ f = out "/" $2; next } f { print > f }' out="$OUT" "$OUT/job.log"
rm "$OUT/job.log"

cat > "$OUT/meta.json" <<JSON
{
  "git_commit": "$(git -C "$ROOT" rev-parse HEAD)$(git -C "$ROOT" diff HEAD --quiet || echo "-dirty")",
  "date": "$(date -u +%Y-%m-%dT%H:%M:%SZ)",
  "cluster": "kind $(kind version | awk '{print $2}'), $(kubectl version -o json | python3 -c 'import json,sys; print(json.load(sys.stdin)["serverVersion"]["gitVersion"])')",
  "machine": "$(uname -sm), $(sysctl -n hw.ncpu) CPUs, Docker VM $(docker info --format '{{.NCPU}} CPUs {{.MemTotal}} bytes')",
  "manifests": "deploy/k8s at the commit above"
}
JSON
python3 "$ROOT/bench/autoscale.py" "$OUT"
python3 "$ROOT/bench/check_sleep.py" "$OUT" "$START"
