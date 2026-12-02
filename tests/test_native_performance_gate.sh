#!/usr/bin/env bash
set -euo pipefail
test_repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)
python3 - "$test_repo/scripts/check-native-performance.py" <<'PY'
import copy
import runpy
import sys

check = runpy.run_path(sys.argv[1])["check"]
report = {
    "version": 2, "complete": True,
    "trees": 20, "terminals": 61, "columns": 120, "rows": 36,
    "idle_seconds": 30, "noise_parsed_bytes": 100,
    "idle_outer_output_bytes": 0, "idle_receipt_commits": 0,
    "output_receipt_commits": 0,
    "idle_cpu_percent_one_core": {"client": .1, "control": .2, "host": .1},
    "latencies": {name: {"samples_ms": [1] * 40} for name in (
        "quiet_echo", "noisy_echo", "tab_switch_to_frame",
        "tree_cached_switch_to_frame", "sidebar_toggle_to_frame", "reconnect_three_screens",
        "tab_switch_to_output", "tree_cached_switch_to_output", "sidebar_toggle_to_output")},
}
composition = "BenchmarkNativeDispatch-2 500 1000 ns/op 0.001 p95-ms\nBenchmarkNativeCompose-2 500 1000000 ns/op 1 p95-ms\n"
assert check(report, composition) == []
for field, invalid in (
    ("version", 1), ("version", 3), ("complete", False), ("trees", 6),
    ("idle_seconds", float("nan")), ("idle_seconds", 9),
    ("noise_parsed_bytes", float("nan")), ("noise_parsed_bytes", 0),
    ("idle_receipt_commits", 1), ("idle_outer_output_bytes", False),
):
    changed = copy.deepcopy(report)
    changed[field] = invalid
    assert check(changed, composition), (field, invalid)
for name in report["latencies"]:
    for samples in ([1] * 7, [float("nan")] * 40):
        changed = copy.deepcopy(report)
        changed["latencies"][name]["samples_ms"] = samples
        assert check(changed, composition), name
changed = copy.deepcopy(report)
changed["latencies"]["tab_switch_to_output"]["samples_ms"] = [1] * 37 + [16.7] * 3
assert check(changed, composition), "p95 at the switching limit must fail"
for prefix in ("tab_switch", "tree_cached_switch", "sidebar_toggle"):
    changed = copy.deepcopy(report)
    changed["latencies"][prefix + "_to_output"]["samples_ms"] = [15] * 40
    changed["latencies"][prefix + "_to_frame"]["samples_ms"] = [20] * 40
    assert check(changed, composition) == [], "composition bound must be separate from observer parsing"
    changed["latencies"][prefix + "_to_output"]["samples_ms"] = [5] * 40
    changed["latencies"][prefix + "_to_frame"]["samples_ms"] = [4] * 40
    assert check(changed, composition), "output after its observed frame must fail"
    changed["latencies"][prefix + "_to_output"]["samples_ms"] = [1] * 41
    assert check(changed, composition), "unpaired output samples must fail"
for name in ("quiet_echo", "noisy_echo", "reconnect_three_screens"):
    changed = copy.deepcopy(report)
    changed["latencies"][name]["samples_ms"] = [300] * 40
    assert check(changed, composition), name
for cpu in (float("nan"), -.1, .8):
    changed = copy.deepcopy(report)
    changed["idle_cpu_percent_one_core"]["client"] = cpu
    assert check(changed, composition), cpu
assert check(report, ""), "missing microbenchmarks must fail"
assert check(report, composition.replace(" 1 p95-ms", " 16.7 p95-ms"))
print("PASS: native performance gate accepts complete evidence and rejects invalid or over-budget reports")
PY
