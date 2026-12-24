#!/usr/bin/env bash
# Full-backend race + real PostgreSQL 16 / Redis 7 gate.
# Fails on non-zero go test exit code, any DATA RACE warning, any FAIL, or any SKIP.
#
# Usage:
#   scripts/verify-race.sh [--ensure-infra] [--bench] [package patterns, default ./...]
#
# Why -p 1: testenv assigns each test binary a Redis DB by hash(binary)%16 and clears
# all msr:* keys in that DB on RedisRequired. Running two packages in parallel could
# clear each other's keys if their hashes land on the same DB.
set -uo pipefail

NETWORK="${MSR_VERIFY_NETWORK:-msr-hardening-net}"
PG_CONTAINER="${MSR_VERIFY_PG_CONTAINER:-msr-hardening-pg}"
REDIS_CONTAINER="${MSR_VERIFY_REDIS_CONTAINER:-msr-hardening-redis}"
GO_IMAGE="${MSR_VERIFY_GO_IMAGE:-golang:1.25}"
PG_USER="${MSR_VERIFY_PG_USER:-msr}"
PG_PASSWORD="${MSR_VERIFY_PG_PASSWORD:-msrtest}"
PG_DB="${MSR_VERIFY_PG_DB:-msrtest}"

ENSURE_INFRA=0
RUN_BENCH=0
PACKAGES=()
while [ "$#" -gt 0 ]; do
  case "$1" in
    --ensure-infra) ENSURE_INFRA=1; shift ;;
    --bench) RUN_BENCH=1; shift ;;
    --) shift; while [ "$#" -gt 0 ]; do PACKAGES+=("$1"); shift; done ;;
    *) PACKAGES+=("$1"); shift ;;
  esac
done
if [ "${#PACKAGES[@]}" -eq 0 ]; then
  PACKAGES=("./...")
fi

case "${PG_CONTAINER} ${REDIS_CONTAINER}" in
  *model-surge-relay*)
    echo "refusing to run verification against non-dedicated production containers" >&2
    exit 2
    ;;
esac

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
if command -v cygpath >/dev/null 2>&1; then
  MOUNT_ROOT="$(cygpath -m "$ROOT" | tr -d '\r')"
else
  MOUNT_ROOT="$ROOT"
fi

if [ -z "${MSR_VERIFY_LOG:-}" ] && [ -d /w/QoderCN ]; then
  mkdir -p /w/QoderCN/msr-verify-logs
  LOG_FILE="/w/QoderCN/msr-verify-logs/verify-race-$(date +%Y%m%d-%H%M%S).log"
else
  LOG_FILE="${MSR_VERIFY_LOG:-${TMPDIR:-/tmp}/msr-verify-race-$(date +%Y%m%d-%H%M%S).log}"
fi
PG_DSN="${MSR_VERIFY_PG_DSN:-postgres://${PG_USER}:${PG_PASSWORD}@${PG_CONTAINER}:5432/${PG_DB}?sslmode=disable}"
REDIS_ADDR="${MSR_VERIFY_REDIS_ADDR:-${REDIS_CONTAINER}:6379}"

if ! docker info >/dev/null 2>&1; then
  echo "docker daemon is not reachable" >&2
  exit 2
fi

if ! docker network inspect "$NETWORK" >/dev/null 2>&1; then
  docker network create "$NETWORK" >/dev/null || { echo "failed to create network $NETWORK" >&2; exit 2; }
fi

ensure_container() {
  local name="$1" image="$2"
  if ! docker inspect "$name" >/dev/null 2>&1; then
    if [ "$ENSURE_INFRA" -ne 1 ]; then
      echo "container $name is missing; rerun with --ensure-infra to create dedicated test infra" >&2
      exit 2
    fi
    if [ "$name" = "$PG_CONTAINER" ]; then
      MSYS2_ARG_CONV_EXCL='*' docker run -d --name "$name" --network "$NETWORK" \
        -e "POSTGRES_USER=$PG_USER" -e "POSTGRES_PASSWORD=$PG_PASSWORD" -e "POSTGRES_DB=$PG_DB" \
        "$image" >/dev/null || { echo "failed to create $name" >&2; exit 2; }
    else
      MSYS2_ARG_CONV_EXCL='*' docker run -d --name "$name" --network "$NETWORK" \
        "$image" >/dev/null || { echo "failed to create $name" >&2; exit 2; }
    fi
  fi
  local running
  running="$(docker inspect -f '{{.State.Running}}' "$name" 2>/dev/null || echo false)"
  if [ "$running" != "true" ]; then
    if [ "$ENSURE_INFRA" -ne 1 ]; then
      echo "container $name is not running; rerun with --ensure-infra" >&2
      exit 2
    fi
    docker start "$name" >/dev/null || { echo "failed to start $name" >&2; exit 2; }
  fi
  MSYS2_ARG_CONV_EXCL='*' docker network connect "$NETWORK" "$name" >/dev/null 2>&1 || true
  local peers
  peers="$(docker network inspect "$NETWORK" --format '{{range .Containers}}{{.Name}} {{end}}')"
  case " $peers " in
    *" $name "*) ;;
    *) echo "$name is not attached to network $NETWORK (peers: $peers)" >&2; exit 2 ;;
  esac
}

ensure_container "$PG_CONTAINER" "postgres:16-alpine"
ensure_container "$REDIS_CONTAINER" "redis:7-alpine"

echo "waiting for dedicated PG ($PG_CONTAINER) and Redis ($REDIS_CONTAINER)..."
pg_ready=0
for _ in $(seq 1 60); do
  if docker exec "$PG_CONTAINER" pg_isready -U "$PG_USER" -d "$PG_DB" >/dev/null 2>&1 \
    && docker exec "$PG_CONTAINER" psql -U "$PG_USER" -d "$PG_DB" -tAc 'SELECT 1' >/dev/null 2>&1; then
    pg_ready=1
    break
  fi
  sleep 1
done
[ "$pg_ready" -eq 1 ] || { echo "PG $PG_CONTAINER not ready within 60s" >&2; exit 2; }

redis_ready=0
for _ in $(seq 1 30); do
  if [ "$(docker exec "$REDIS_CONTAINER" redis-cli ping 2>/dev/null | tr -d '\r')" = "PONG" ]; then
    redis_ready=1
    break
  fi
  sleep 1
done
[ "$redis_ready" -eq 1 ] || { echo "Redis $REDIS_CONTAINER not ready within 30s" >&2; exit 2; }

MSYS2_ARG_CONV_EXCL='*' docker run --rm --network "$NETWORK" "$GO_IMAGE" \
  sh -c "getent hosts '$PG_CONTAINER' >/dev/null && getent hosts '$REDIS_CONTAINER' >/dev/null" \
  || { echo "test network $NETWORK cannot resolve $PG_CONTAINER / $REDIS_CONTAINER" >&2; exit 2; }

MSYS2_ARG_CONV_EXCL='*' docker volume create msr-hardening-gocache >/dev/null
MSYS2_ARG_CONV_EXCL='*' docker volume create msr-hardening-gomodcache >/dev/null

echo "ensuring Go module cache inside $GO_IMAGE..."
MSYS2_ARG_CONV_EXCL='*' docker run --rm \
  -e CGO_ENABLED=1 -e GOCACHE=/gocache -e GOMODCACHE=/go/pkg/mod \
  -e GOPROXY=https://goproxy.cn,direct \
  -v "${MOUNT_ROOT}:/src:ro" \
  -v msr-hardening-gocache:/gocache \
  -v msr-hardening-gomodcache:/go/pkg/mod \
  -w /src/backend "$GO_IMAGE" go mod download >/dev/null 2>"${LOG_FILE}.mod"
if [ "$?" -ne 0 ]; then
  echo "go mod download failed:" >&2
  tail -n 30 "${LOG_FILE}.mod" >&2
  exit 2
fi
rm -f "${LOG_FILE}.mod"

echo "running: go test -race -count=1 -p 1 -timeout 30m -v ${PACKAGES[*]}"
echo "log: $LOG_FILE"
MSYS2_ARG_CONV_EXCL='*' docker run --rm --network "$NETWORK" \
  -e CGO_ENABLED=1 -e GOCACHE=/gocache -e GOMODCACHE=/go/pkg/mod \
  -e GOPROXY=https://goproxy.cn,direct \
  -e "TEST_PG_DSN=$PG_DSN" -e "TEST_REDIS_ADDR=$REDIS_ADDR" \
  -v "${MOUNT_ROOT}:/src:ro" \
  -v msr-hardening-gocache:/gocache \
  -v msr-hardening-gomodcache:/go/pkg/mod \
  -w /src/backend "$GO_IMAGE" \
  go test -race -count=1 -p 1 -timeout 30m -v "${PACKAGES[@]}" >"$LOG_FILE" 2>&1
rc=$?

pass_count=$(grep -c -- '--- PASS:' "$LOG_FILE" || true)
skip_count=$(grep -c -- '--- SKIP:' "$LOG_FILE" || true)
fail_count=$(grep -c -- '--- FAIL:' "$LOG_FILE" || true)
race_count=$(grep -c 'WARNING: DATA RACE' "$LOG_FILE" || true)
pkg_ok=$(grep -c -E '^ok[[:space:]]' "$LOG_FILE" || true)
pkg_fail=$(grep -c -E '^FAIL[[:space:]]' "$LOG_FILE" || true)

echo "==================== VERIFY-RACE SUMMARY ===================="
echo "exit_code     = $rc"
echo "packages ok   = $pkg_ok"
echo "packages FAIL = $pkg_fail"
echo "PASS lines    = $pass_count"
echo "SKIP lines    = $skip_count (must be 0)"
echo "FAIL lines    = $fail_count (must be 0)"
echo "DATA RACE     = $race_count (must be 0)"
echo "log           = $LOG_FILE"
echo "============================================================="

if [ "$rc" -ne 0 ] || [ "$race_count" -ne 0 ] || [ "$skip_count" -ne 0 ] || [ "$fail_count" -ne 0 ] || [ "$pkg_fail" -ne 0 ]; then
  echo "verification FAILED; failing/error lines:" >&2
  grep -E -- '--- FAIL:|--- SKIP:|WARNING: DATA RACE|^FAIL|^panic:' "$LOG_FILE" | head -n 40 >&2
  exit 1
fi

if [ "$RUN_BENCH" -eq 1 ]; then
  BENCH_LOG="${LOG_FILE%.log}-bench.log"
  echo "running PG cost benchmarks (log: $BENCH_LOG)..."
  MSYS2_ARG_CONV_EXCL='*' docker run --rm --network "$NETWORK" \
    -e CGO_ENABLED=1 -e GOCACHE=/gocache -e GOMODCACHE=/go/pkg/mod \
    -e GOPROXY=https://goproxy.cn,direct \
    -e "TEST_PG_DSN=$PG_DSN" -e "TEST_REDIS_ADDR=$REDIS_ADDR" \
    -v "${MOUNT_ROOT}:/src:ro" \
    -v msr-hardening-gocache:/gocache \
    -v msr-hardening-gomodcache:/go/pkg/mod \
    -w /src/backend "$GO_IMAGE" \
    go test -run '^$' -bench 'BenchmarkRecordSuccessPG|BenchmarkStatesPG' -benchmem -benchtime=2s -count=1 -p 1 -timeout 15m ./runtime/... >"$BENCH_LOG" 2>&1
  brc=$?
  cat "$BENCH_LOG"
  if [ "$brc" -ne 0 ]; then
    echo "benchmarks exited with $brc" >&2
    exit "$brc"
  fi
fi

echo "VERIFY-RACE PASSED (0 race, 0 fail, 0 skip, exit 0)."
exit 0
