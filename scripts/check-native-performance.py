#!/usr/bin/env python3
"""Check the documented 20-worktree native workload against its proposed budgets."""
import json
import math
import re
import sys
from pathlib import Path


def check(report, composition):
    failures = []
    if type(report.get("version")) is not int or report["version"] != 2:
        failures.append("unsupported workload report version")
    if report.get("complete") is not True:
        failures.append("workload did not complete")
    for field, expected in {"trees": 20, "terminals": 61, "columns": 120, "rows": 36}.items():
        if report.get(field) != expected:
            failures.append(f"{field} must be {expected} for this reference workload")
    for name, budget in {
        "quiet_echo": 50, "noisy_echo": 50,
        "tab_switch_to_output": 16.7, "tree_cached_switch_to_output": 16.7,
        "sidebar_toggle_to_output": 16.7,
        "reconnect_three_screens": 250,
    }.items():
        samples = report.get("latencies", {}).get(name, {}).get("samples_ms", [])
        if len(samples) < (8 if name == "reconnect_three_screens" else 40) or any(type(v) not in (int, float) or not math.isfinite(v) or v < 0 for v in samples):
            failures.append(f"{name}: missing, insufficient or invalid latency samples")
            continue
        p95 = sorted(samples)[math.ceil(len(samples) * .95) - 1]
        if p95 >= budget:
            failures.append(f"{name}: p95 {p95:.3f} ms exceeds {budget} ms budget")
    for prefix in ("tab_switch", "tree_cached_switch", "sidebar_toggle"):
        output = report.get("latencies", {}).get(prefix + "_to_output", {}).get("samples_ms", [])
        observed = report.get("latencies", {}).get(prefix + "_to_frame", {}).get("samples_ms", [])
        if len(output) != len(observed) or len(observed) < 40 or any(type(v) not in (int, float) or not math.isfinite(v) or v < 0 for v in output + observed):
            failures.append(f"{prefix}: missing or invalid paired output/observed samples")
        elif any(raw > parsed for raw, parsed in zip(output, observed)):
            failures.append(f"{prefix}: output arrival must precede its observed frame")
    cpu = report.get("idle_cpu_percent_one_core", {})
    values = [cpu.get(name) for name in ("client", "control", "host")]
    if any(type(v) not in (int, float) or not math.isfinite(v) or v < 0 for v in values):
        failures.append("missing or invalid idle CPU samples")
    elif sum(values) >= 1:
        failures.append(f"combined idle CPU {sum(values):.3f}% exceeds 1% of one core")
    idle = report.get("idle_seconds")
    if type(idle) not in (int, float) or not math.isfinite(idle) or idle < 10:
        failures.append("idle sample must cover at least ten seconds")
    for field in ("idle_outer_output_bytes", "idle_receipt_commits", "output_receipt_commits"):
        if type(report.get(field)) is not int or report[field] != 0:
            failures.append(f"{field} must be zero")
    noise = report.get("noise_parsed_bytes")
    if type(noise) is not int or noise <= 0:
        failures.append("hidden producer output was not observed")
    for name, budget in (("NativeDispatch", 5), ("NativeCompose", 16.7)):
        match = re.search(rf"^Benchmark{name}(?:-\d+)?\s.*?\s([\d.eE+-]+)\s+p95-ms(?:\s|$)", composition, re.M)
        if match is None:
            failures.append(f"missing {name} p95 benchmark")
        elif not math.isfinite(float(match[1])) or float(match[1]) < 0 or float(match[1]) >= budget:
            failures.append(f"{name}: p95 {match[1]} ms exceeds {budget} ms budget")
    return failures


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit("usage: check-native-performance.py workload.json composition.txt")
    try:
        failures = check(json.loads(Path(sys.argv[1]).read_text()), Path(sys.argv[2]).read_text())
    except (OSError, ValueError, TypeError, AttributeError):
        sys.exit("invalid or unreadable performance artifacts")
    if failures:
        sys.exit("\n".join("FAIL: " + failure for failure in failures))
    print("PASS: routing, composition bounds, observed echo/reconnect, idle CPU and idle-write budgets")
