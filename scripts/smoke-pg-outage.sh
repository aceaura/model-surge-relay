#!/usr/bin/env bash
# Real-binary PostgreSQL outage smoke test.
# Uses ONLY dedicated msr-failover-* containers on an isolated bridge network.
# Verifies:
#   1. Healthy baseline: /v1/chat/completions 200 and request_logs persisted.
#   2. During PG pause (blackhole, not just closed socket):
#      - GET /livez returns 200 {"status":"ok","process":true} fast.
#      - GET /healthz returns 503 with "database":false and "process":true.
#      - Data plane POST /v1/chat/completions keeps returning 200 from the mock upstream.
#   3. After PG unpause:
#      - /healthz returns 200 with "database":true within 15s.
#      - New gateway requests still 200.
#      - New request logs reach PostgreSQL within 15s.
#      - /metrics serves msr_postgres_up 1 and msr_postgres_up series.
set -uo pipefail

NETWORK="${MSR_SMOKE_NETWORK:-msr-hardening-net}"
GO_IMAGE="${MSR_VERIFY_GO_IMAGE:-golang:1.25}"
PG_NAME="msr-failover-pg"
REDIS_NAME="msr-failover-redis"
UP_NAME="msr-failover-upstream"
SRV_NAME="msr-failover-server"
GW_KEY="gateway-failover-secret"
ADMIN_KEY="admin-failover-secret"

case "$NETWORK" in
  *model-surge-relay*) echo "refusing production network" >&2; exit 2 ;;
esac

for name in "$PG_NAME" "$REDIS_NAME" "$UP_NAME" "$SRV_NAME"; do
  if docker inspect "$name" >/dev/null 2>&1; then
    echo "dedicated container $name already exists; refusing to overwrite unexpected container" >&2
    exit 2
  fi
done

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
if command -v cygpath >/dev/null 2>&1; then
  MOUNT_ROOT="$(cygpath -m "$ROOT" | tr -d '\r')"
else
  MOUNT_ROOT="$ROOT"
fi

if [ -d /w/QoderCN ]; then
  WORK_BASE="/w/QoderCN/msr-failover-smoke"
else
  WORK_BASE="${TMPDIR:-/tmp}/msr-failover-smoke"
fi
mkdir -p "$WORK_BASE"
WORK_UNIX="$(mktemp -d "$WORK_BASE/run.XXXXXX")"
if command -v cygpath >/dev/null 2>&1; then
  WORK_MOUNT="$(cygpath -m "$WORK_UNIX" | tr -d '\r')"
else
  WORK_MOUNT="$WORK_UNIX"
fi

cleanup() {
  for name in "$SRV_NAME" "$UP_NAME" "$PG_NAME" "$REDIS_NAME"; do
    MSYS2_ARG_CONV_EXCL='*' docker rm -f "$name" >/dev/null 2>&1 || true
  done
  rm -rf "$WORK_UNIX"
}
trap cleanup EXIT INT TERM

now_ms() { echo $(( $(date +%s%N) / 1000000 )); }

cat > "$WORK_UNIX/mock_upstream.go" <<'EOF'
package main

import (
	"encoding/json"
	"net/http"
)

func main() {
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
			return
		}
		var req struct {
			Stream bool `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"native-model\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"ok-from-mock\"}}]}\n\ndata: [DONE]\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"chatcmpl-failover","object":"chat.completion","created":1700000000,"model":"native-model","choices":[{"index":0,"message":{"role":"assistant","content":"ok-from-mock"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}` + "\n"))
	})
	_ = http.ListenAndServe(":9000", nil)
}
EOF

echo "[1/7] Building Linux server and mock upstream binaries..."
MSYS2_ARG_CONV_EXCL='*' docker run --rm \
  -e CGO_ENABLED=0 -e GOCACHE=/gocache -e GOMODCACHE=/go/pkg/mod \
  -e GOPROXY=https://goproxy.cn,direct \
  -v "${MOUNT_ROOT}:/src:ro" -v "${WORK_MOUNT}:/work" \
  -v msr-hardening-gocache:/gocache \
  -v msr-hardening-gomodcache:/go/pkg/mod \
  -w /src/backend "$GO_IMAGE" \
  sh -c 'go build -o /work/server ./cmd/server && go build -o /work/mockupstream /work/mock_upstream.go && chmod +x /work/server /work/mockupstream' \
  >"$WORK_UNIX/build.log" 2>&1
if [ "$?" -ne 0 ]; then
  echo "build failed:" >&2
  tail -n 40 "$WORK_UNIX/build.log" >&2
  exit 1
fi

if ! docker network inspect "$NETWORK" >/dev/null 2>&1; then
  MSYS2_ARG_CONV_EXCL='*' docker network create "$NETWORK" >/dev/null || exit 1
fi

echo "[2/7] Starting dedicated PostgreSQL 16, Redis 7 and mock upstream..."
MSYS2_ARG_CONV_EXCL='*' docker run -d --name "$PG_NAME" --network "$NETWORK" \
  -e POSTGRES_USER=msr -e POSTGRES_PASSWORD=msrtest -e POSTGRES_DB=msrfailover \
  postgres:16-alpine >/dev/null || exit 1
MSYS2_ARG_CONV_EXCL='*' docker run -d --name "$REDIS_NAME" --network "$NETWORK" \
  redis:7-alpine >/dev/null || exit 1
MSYS2_ARG_CONV_EXCL='*' docker run -d --name "$UP_NAME" --network "$NETWORK" \
  -v "${WORK_MOUNT}:/work:ro" "$GO_IMAGE" /work/mockupstream >/dev/null || exit 1

pg_ok=0
for _ in $(seq 1 60); do
  if docker exec "$PG_NAME" pg_isready -U msr -d msrfailover >/dev/null 2>&1 \
    && docker exec "$PG_NAME" psql -U msr -d msrfailover -tAc 'SELECT 1' >/dev/null 2>&1; then
    pg_ok=1
    break
  fi
  sleep 1
done
[ "$pg_ok" -eq 1 ] || { echo "dedicated PG failed to become ready"; docker logs --tail 40 "$PG_NAME" >&2; exit 1; }

echo "[3/7] Starting real Relay server container..."
MSYS2_ARG_CONV_EXCL='*' docker run -d --name "$SRV_NAME" --network "$NETWORK" \
  -p 127.0.0.1::12346 -p 127.0.0.1::12347 \
  -e "MSR_PG_DSN=postgres://msr:msrtest@${PG_NAME}:5432/msrfailover?sslmode=disable" \
  -e "MSR_REDIS_ADDR=${REDIS_NAME}:6379" \
  -e "MSR_GATEWAY_KEY=$GW_KEY" -e "MSR_ADMIN_KEY=$ADMIN_KEY" \
  -e MSR_ADMIN_LISTEN=:12346 -e MSR_GATEWAY_LISTEN=:12347 \
  -e MSR_PG_MIN_CONNS=1 \
  -v "${WORK_MOUNT}:/work:ro" "$GO_IMAGE" /work/server >/dev/null || exit 1

ADMIN_PORT="$(docker port "$SRV_NAME" 12346/tcp | head -n 1 | sed 's/.*://' | tr -d '\r')"
GW_PORT="$(docker port "$SRV_NAME" 12347/tcp | head -n 1 | sed 's/.*://' | tr -d '\r')"
ADMIN_URL="http://127.0.0.1:${ADMIN_PORT}"
GW_URL="http://127.0.0.1:${GW_PORT}"
echo "admin=$ADMIN_URL gateway=$GW_URL"

req() {
  # prints body + newline + status code; never fails shell on non-2xx
  local method="$1" url="$2" key="$3" body="$4"
  if [ -n "$body" ]; then
    curl -sS -m 20 -w $'\n%{http_code}' -X "$method" "$url" \
      -H "Authorization: Bearer $key" -H "Content-Type: application/json" --data-binary "$body" 2>/dev/null || printf '\n000'
  else
    curl -sS -m 20 -w $'\n%{http_code}' -X "$method" "$url" \
      -H "Authorization: Bearer $key" 2>/dev/null || printf '\n000'
  fi
}

split_resp() {
  RESP_BODY="${1%$'\n'*}"
  RESP_CODE="${1##*$'\n'}"
  RESP_CODE="$(echo "$RESP_CODE" | tr -d '\r')"
}

# Extract a TOP-LEVEL string field from a single-line JSON object. Nested upstream
# or member bindings also carry "id" keys, so greedy sed grabs the wrong ID.
json_str() {
  local field="$1" input="$2" py
  py="$(command -v python || command -v python3 || true)"
  if [ -z "$py" ]; then
    echo "python is required to parse JSON response fields" >&2
    return 1
  fi
  printf '%s' "$input" | "$py" -c \
    'import sys, json; d = json.loads(sys.stdin.buffer.read().decode("utf-8")); v = d.get(sys.argv[1], ""); sys.stdout.write(v if isinstance(v, str) else "")' \
    "$field"
}

live_ok=0
for _ in $(seq 1 60); do
  if [ "$(docker inspect -f '{{.State.Running}}' "$SRV_NAME" 2>/dev/null)" != "true" ]; then
    echo "server exited during startup:" >&2
    docker logs --tail 60 "$SRV_NAME" >&2
    exit 1
  fi
  split_resp "$(req GET "$GW_URL/livez" "$GW_KEY" "")"
  if [ "$RESP_CODE" = "200" ]; then
    live_ok=1
    break
  fi
  sleep 1
done
if [ "$live_ok" -ne 1 ]; then
  echo "server /livez never became ready" >&2
  docker logs --tail 60 "$SRV_NAME" >&2
  exit 1
fi

echo "[4/7] Seeding upstream, policy and downstream via Admin API..."
split_resp "$(req POST "$ADMIN_URL/admin/upstreams" "$ADMIN_KEY" \
  "{\"name\":\"failover-up\",\"protocol\":\"openai_chat\",\"base_url\":\"http://${UP_NAME}:9000/v1\",\"api_key\":\"sk-upstream-failover\",\"native_model\":\"native-model\",\"enabled\":true}")"
[ "$RESP_CODE" = "201" ] || { echo "create upstream failed: $RESP_CODE $RESP_BODY" >&2; exit 1; }
UP_ID="$(json_str id "$RESP_BODY")"
[ -n "$UP_ID" ] || { echo "could not parse upstream id: $RESP_BODY" >&2; exit 1; }

split_resp "$(req POST "$ADMIN_URL/admin/policies" "$ADMIN_KEY" \
  "{\"name\":\"failover-policy\",\"enabled\":true,\"mode\":\"round_robin\",\"upstreams\":[{\"upstream_id\":\"$UP_ID\",\"enabled\":true,\"weight\":1}]}")"
[ "$RESP_CODE" = "201" ] || { echo "create policy failed: $RESP_CODE $RESP_BODY" >&2; exit 1; }
POLICY_ID="$(json_str id "$RESP_BODY")"
[ -n "$POLICY_ID" ] || { echo "could not parse policy id: $RESP_BODY" >&2; exit 1; }

split_resp "$(req POST "$ADMIN_URL/admin/downstreams" "$ADMIN_KEY" \
  "{\"name\":\"public-failover-model\",\"enabled\":true,\"policy_id\":\"$POLICY_ID\",\"rpm\":0,\"max_concurrency\":0}")"
[ "$RESP_CODE" = "201" ] || { echo "create downstream failed: $RESP_CODE $RESP_BODY" >&2; exit 1; }

CHAT_BODY='{"model":"public-failover-model","messages":[{"role":"user","content":"hi"}]}'
split_resp "$(req POST "$GW_URL/v1/chat/completions" "$GW_KEY" "$CHAT_BODY")"
[ "$RESP_CODE" = "200" ] || { echo "baseline chat failed: $RESP_CODE $RESP_BODY" >&2; exit 1; }
case "$RESP_BODY" in
  *ok-from-mock*) ;;
  *) echo "baseline chat unexpected body: $RESP_BODY" >&2; exit 1 ;;
esac

sleep 3
BEFORE_COUNT="$(docker exec "$PG_NAME" psql -U msr -d msrfailover -tAc 'SELECT COUNT(*) FROM request_logs' | tr -d '\r')"
if [ "${BEFORE_COUNT:-0}" -lt 1 ]; then
  echo "baseline request_logs not persisted (count=$BEFORE_COUNT)" >&2
  exit 1
fi
split_resp "$(req GET "$ADMIN_URL/healthz" "$ADMIN_KEY" "")"
if [ "$RESP_CODE" != "200" ]; then
  echo "baseline /healthz expected 200 got $RESP_CODE $RESP_BODY" >&2
  exit 1
fi
echo "baseline OK, persisted request_logs=$BEFORE_COUNT, /healthz=200"

echo "[5/7] Pausing dedicated PG (blackhole) and testing /livez, /healthz and data plane..."
MSYS2_ARG_CONV_EXCL='*' docker pause "$PG_NAME" >/dev/null || exit 1

t0="$(now_ms)"
split_resp "$(req GET "$GW_URL/livez" "$GW_KEY" "")"
t1="$(now_ms)"
live_ms=$((t1 - t0))
[ "$RESP_CODE" = "200" ] || { echo "FAIL: /livez during PG pause = $RESP_CODE $RESP_BODY"; MSYS2_ARG_CONV_EXCL='*' docker unpause "$PG_NAME" >/dev/null; exit 1; }
case "$RESP_BODY" in *'"process":true'*) ;; *) echo "FAIL: /livez body $RESP_BODY"; MSYS2_ARG_CONV_EXCL='*' docker unpause "$PG_NAME" >/dev/null; exit 1 ;; esac

t0="$(now_ms)"
split_resp "$(req GET "$ADMIN_URL/healthz" "$ADMIN_KEY" "")"
t1="$(now_ms)"
health_ms=$((t1 - t0))
echo "during pause: /livez=${live_ms}ms body_ok=1; /healthz=${health_ms}ms code=$RESP_CODE body=$RESP_BODY"
[ "$RESP_CODE" = "503" ] || { echo "FAIL: /healthz during pause expected 503 got $RESP_CODE"; MSYS2_ARG_CONV_EXCL='*' docker unpause "$PG_NAME" >/dev/null; exit 1; }
case "$RESP_BODY" in *'"database":false'*'"process":true'*|*'"process":true'*'"database":false'*) ;; *)
  echo "FAIL: /healthz body missing database:false/process:true: $RESP_BODY"; MSYS2_ARG_CONV_EXCL='*' docker unpause "$PG_NAME" >/dev/null; exit 1 ;;
esac
if [ "$health_ms" -gt 3500 ]; then
  echo "FAIL: /healthz took ${health_ms}ms (>3500ms)"; MSYS2_ARG_CONV_EXCL='*' docker unpause "$PG_NAME" >/dev/null; exit 1
fi

for i in 1 2 3; do
  t0="$(now_ms)"
  split_resp "$(req POST "$GW_URL/v1/chat/completions" "$GW_KEY" "$CHAT_BODY")"
  t1="$(now_ms)"
  echo "during pause chat #$i: status=$RESP_CODE elapsed=$((t1 - t0))ms"
  if [ "$RESP_CODE" != "200" ]; then
    echo "FAIL: data plane failed during PG outage: $RESP_CODE $RESP_BODY" >&2
    MSYS2_ARG_CONV_EXCL='*' docker unpause "$PG_NAME" >/dev/null >/dev/null 2>&1 || true
    exit 1
  fi
  case "$RESP_BODY" in
    *ok-from-mock*) ;;
    *) echo "FAIL: unexpected upstream body during pause: $RESP_BODY" >&2; MSYS2_ARG_CONV_EXCL='*' docker unpause "$PG_NAME" >/dev/null; exit 1 ;;
  esac
  sleep 1
done

split_resp "$(req GET "$GW_URL/livez" "$GW_KEY" "")"
[ "$RESP_CODE" = "200" ] || { echo "FAIL: /livez after outage requests = $RESP_CODE"; MSYS2_ARG_CONV_EXCL='*' docker unpause "$PG_NAME" >/dev/null; exit 1; }

echo "[6/7] Unpausing PG and verifying health + log persistence recovery..."
MSYS2_ARG_CONV_EXCL='*' docker unpause "$PG_NAME" >/dev/null || exit 1

health_recovered=0
for _ in $(seq 1 30); do
  split_resp "$(req GET "$ADMIN_URL/healthz" "$ADMIN_KEY" "")"
  if [ "$RESP_CODE" = "200" ]; then
    case "$RESP_BODY" in *'"database":true'*) health_recovered=1; break ;; esac
  fi
  sleep 0.5
done
[ "$health_recovered" -eq 1 ] || { echo "FAIL: /healthz did not recover to database:true: $RESP_CODE $RESP_BODY" >&2; exit 1; }

split_resp "$(req POST "$GW_URL/v1/chat/completions" "$GW_KEY" "$CHAT_BODY")"
[ "$RESP_CODE" = "200" ] || { echo "FAIL: post-recovery chat failed: $RESP_CODE $RESP_BODY" >&2; exit 1; }

logs_recovered=0
for _ in $(seq 1 30); do
  AFTER_COUNT="$(docker exec "$PG_NAME" psql -U msr -d msrfailover -tAc 'SELECT COUNT(*) FROM request_logs' | tr -d '\r')"
  if [ "${AFTER_COUNT:-0}" -gt "$BEFORE_COUNT" ]; then
    logs_recovered=1
    break
  fi
  sleep 0.5
done
[ "$logs_recovered" -eq 1 ] || { echo "FAIL: request_logs did not grow after recovery (before=$BEFORE_COUNT after=${AFTER_COUNT:-?})" >&2; exit 1; }
echo "post-recovery request_logs=$AFTER_COUNT (before=$BEFORE_COUNT)"

sleep 5
METRICS="$(curl -sS -m 10 "$ADMIN_URL/metrics" 2>/dev/null || true)"
case "$METRICS" in
  *"msr_postgres_up 1"*) ;;
  *) echo "FAIL: /metrics missing 'msr_postgres_up 1'" >&2; exit 1 ;;
esac

echo "[7/7] SMOKE PG OUTAGE PASSED"
echo "  - /livez stayed 200 (process:true) during PG blackhole"
echo "  - /healthz returned 503 database:false in ${health_ms}ms and recovered to 200 database:true"
echo "  - data plane served 3/3 requests with 200 during PG pause and 200 after recovery"
echo "  - request_logs persisted post-recovery ($BEFORE_COUNT -> $AFTER_COUNT) and /metrics reports msr_postgres_up 1"
exit 0
