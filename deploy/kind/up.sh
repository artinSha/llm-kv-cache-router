#!/usr/bin/env bash
# Set up the whole stack on a local kind cluster:
#   cluster, Prometheus, KEDA, images, gateway, backends, autoscaling.
#
# Usage: deploy/kind/up.sh        (tear down: kind delete cluster --name kv-router)
#
# Needs docker, kind, kubectl and helm. Chart versions are pinned so a
# later run installs the same thing.
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
CLUSTER=kv-router
PROMETHEUS_CHART_VERSION=31.0.2
KEDA_CHART_VERSION=2.21.1

if ! kind get clusters | grep -qx "$CLUSTER"; then
  kind create cluster --config "$ROOT/deploy/kind/cluster.yaml"
fi
kubectl config use-context "kind-$CLUSTER" >/dev/null

# Images: build locally and copy them into the cluster's node (no registry).
for t in gateway fakebackend loadgen; do
  docker build -q --target "$t" -t "kv-router/$t:dev" "$ROOT" >/dev/null
  kind load docker-image --name "$CLUSTER" "kv-router/$t:dev"
done

helm repo add prometheus-community https://prometheus-community.github.io/helm-charts >/dev/null
helm repo add kedacore https://kedacore.github.io/charts >/dev/null
helm repo update >/dev/null

# Just the Prometheus server, collecting every 5 s from pods annotated
# prometheus.io/scrape (the gateway). The extras are switched off.
helm upgrade --install prometheus prometheus-community/prometheus \
  --version "$PROMETHEUS_CHART_VERSION" --namespace monitoring --create-namespace \
  --set server.global.scrape_interval=5s \
  --set server.global.scrape_timeout=4s \
  --set server.persistentVolume.enabled=false \
  --set alertmanager.enabled=false \
  --set kube-state-metrics.enabled=false \
  --set prometheus-node-exporter.enabled=false \
  --set prometheus-pushgateway.enabled=false \
  --wait

helm upgrade --install keda kedacore/keda \
  --version "$KEDA_CHART_VERSION" --namespace keda --create-namespace --wait

kubectl apply -f "$ROOT/deploy/k8s/namespace.yaml"
kubectl apply -f "$ROOT/deploy/k8s/fakebackend.yaml" -f "$ROOT/deploy/k8s/gateway.yaml" \
  -f "$ROOT/deploy/k8s/keda.yaml"
kubectl -n kv-router rollout status deploy/fakebackend deploy/gateway --timeout=120s

cat <<MSG

Ready. Try:
  kubectl -n kv-router port-forward svc/gateway 8000:8000 &
  curl localhost:8000/v1/chat/completions -d '{"messages":[{"role":"user","content":"hi"}],"max_tokens":8}'
  bench/autoscale.sh bench/results/<date>-autoscale    # load test, records scaling
MSG
