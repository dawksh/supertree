#!/usr/bin/env bash
# Opt-in workload. The isolated runner owns every fixture process and socket.
set -euo pipefail
[ "$#" -le 1 ] || { printf 'usage: bash scripts/benchmark-native.sh [output-directory]\n' >&2; exit 2; }
bench_repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)
bench_output=${1:-"$bench_repo/.dev/native-performance/$(date -u +%Y%m%dT%H%M%SZ)"}
mkdir -p "$bench_output"
bench_output=$(cd "$bench_output" && pwd -P)
bench_build=$(mktemp -d /tmp/st-native-bench.XXXXXX)
trap 'rm -rf "$bench_build"' EXIT
go -C "$bench_repo" build -o "$bench_build/st-next" ./cmd/st-next
go -C "$bench_repo" test -c -o "$bench_build/workload.test" ./cmd/st-next
bench_env=("ST_TEST_NATIVE_BINARY=$bench_build/st-next" "ST_NATIVE_PERF=1"
  "ST_NATIVE_PERF_OUTPUT=$bench_output/workload.json"
  "ST_NATIVE_PERF_REVISION=$(git -C "$bench_repo" rev-parse HEAD)"
  "ST_NATIVE_PERF_MOTION=${ST_NATIVE_PERF_MOTION:-off}"
  "ST_NATIVE_PERF_SOAK_SECONDS=${ST_NATIVE_PERF_SOAK_SECONDS:-0}"
  "ST_NATIVE_PERF_TREES=${ST_NATIVE_PERF_TREES:-6}"
  "ST_NATIVE_PERF_SAMPLES=${ST_NATIVE_PERF_SAMPLES:-40}"
  "ST_NATIVE_PERF_IDLE_SECONDS=${ST_NATIVE_PERF_IDLE_SECONDS:-3}")
if [ -n "$(git -C "$bench_repo" status --porcelain)" ]; then
  bench_env+=(ST_NATIVE_PERF_DIRTY=1)
else
  bench_env+=(ST_NATIVE_PERF_DIRTY=0)
fi
cd "$bench_repo/cmd/st-next"
bash "$bench_repo/scripts/test-local.sh" -- env "${bench_env[@]}" "$bench_build/workload.test" \
  -test.run='^TestNativePerformanceWorkload$' -test.v -test.timeout=40m \
  > "$bench_output/workload.log" 2>&1
python3 - "$bench_output/workload.json" <<'PY'
import json, sys
with open(sys.argv[1]) as stream:
    report = json.load(stream)
if report.get('complete') is not True:
    raise SystemExit('native benchmark did not finish; inspect workload.log')
PY
bash "$bench_repo/scripts/test-local.sh" -- go -C "$bench_repo" test \
  ./internal/muxui -run='^$' -bench='^BenchmarkNative' -benchtime=500x -count=1 \
  > "$bench_output/composition.txt" 2>&1
printf 'Native measurements: %s\n' "$bench_output"
