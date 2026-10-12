#!/usr/bin/env python3
"""元舆舆情平台只读端点压测器。

设计约束（来自实测计划）：
  * 只打只读端点，不发起任何写操作，不消耗任务/报告配额。
  * API Key 限流 120 次/分，本工具硬保证不越限：
      令牌桶 refill <= 110 次/分，burst 容量 <= 8，
      则任意 60s 窗口内请求数 <= 118 < 120。
  * 仅使用 Python 标准库（环境无 httpx/requests/aiohttp）。

用法:
    export YUANYU_API_KEY=yqk_xxx
    python3 api-loadtest.py            # 完整档位（约 12 分钟）
    python3 api-loadtest.py --quick    # 快速档位（约 2 分钟）
    python3 api-loadtest.py --dry-run  # 只打印档位计划，不发请求

结果写入脚本同目录 api-loadtest-results.json。
"""

from __future__ import annotations

import argparse
import json
import os
import random
import sys
import threading
import time
import urllib.error
import urllib.request
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

DEFAULT_BASE = "https://aihub.cgpool.com/yuanyu/api/v1"
DEFAULT_ROOT = "https://aihub.cgpool.com/yuanyu"

# (权重, 绝对 URL 模板)
ENDPOINT_MIX = [
    (30, "{base}/monitoring/data?task_id=16&page_size=20"),
    (20, "{base}/dashboard/overview?task_id=16"),
    (15, "{base}/dashboard/trends?days=7&task_id=16"),
    (10, "{base}/reports?page=1&page_size=10"),
    (10, "{base}/alerts?page=1&page_size=10"),
    (10, "{base}/vector/status"),
    (5, "{root}/health"),
]

# 档位定义: name, burst(并发), 时长秒 或 次数, 目标 refill(次/分)
PHASES_FULL = [
    ("baseline", 1, {"count": 60}, 110),
    ("ramp-2", 2, {"duration": 60}, 110),
    ("ramp-4", 4, {"duration": 60}, 110),
    ("ramp-8", 8, {"duration": 60}, 110),
    ("steady-100rpm", 8, {"duration": 300}, 100),
    ("spike-110rpm", 8, {"duration": 60}, 110),
    ("cooldown", 1, {"duration": 30}, 60),
]

PHASES_QUICK = [
    ("baseline", 1, {"count": 30}, 110),
    ("ramp-4", 4, {"duration": 30}, 110),
    ("steady-100rpm", 8, {"duration": 60}, 100),
]

MAX_BURST = 8
SAFE_RPM_CEILING = 120
ABORT_CONSECUTIVE_5XX = 5
ABORT_ERROR_RATE_PCT = 5.0
ABORT_P95_MS = 3000
REQUEST_TIMEOUT = 15


class TokenBucket:
    """全局令牌桶，保证任意 60s 窗口请求数 <= refill_rpm + capacity。"""

    def __init__(self, refill_rpm: float, capacity: int) -> None:
        self.capacity = float(capacity)
        self.tokens = float(capacity)
        self.rate_per_s = refill_rpm / 60.0
        self.updated = time.monotonic()
        self.lock = threading.Lock()

    def acquire(self) -> None:
        while True:
            with self.lock:
                now = time.monotonic()
                self.tokens = min(self.capacity, self.tokens + (now - self.updated) * self.rate_per_s)
                self.updated = now
                if self.tokens >= 1.0:
                    self.tokens -= 1.0
                    return
                wait = (1.0 - self.tokens) / self.rate_per_s
            time.sleep(min(wait, 0.5))


class Stats:
    def __init__(self) -> None:
        self.lock = threading.Lock()
        self.total = 0
        self.errors = 0
        self.status_counts: dict[str, int] = {}
        self.latencies: list[float] = []
        self.by_endpoint: dict[str, dict] = {}
        self.timeline: list[tuple[float, int]] = []
        self.consecutive_5xx = 0
        self.abort_reason: str | None = None
        self.start = time.monotonic()

    def record(self, endpoint: str, status: int, latency_ms: float) -> None:
        with self.lock:
            self.total += 1
            self.latencies.append(latency_ms)
            self.timeline.append((time.monotonic() - self.start, 1))
            key = str(status)
            self.status_counts[key] = self.status_counts.get(key, 0) + 1
            bucket = self.by_endpoint.setdefault(
                endpoint, {"count": 0, "errors": 0, "latencies": []}
            )
            bucket["count"] += 1
            bucket["latencies"].append(latency_ms)

            if status >= 500 or status == 0:
                self.errors += 1
                bucket["errors"] += 1
                self.consecutive_5xx = self.consecutive_5xx + 1 if status >= 500 else 0
            else:
                self.consecutive_5xx = 0
                if status >= 400:
                    self.errors += 1
                    bucket["errors"] += 1

            if self.abort_reason is None:
                if self.consecutive_5xx >= ABORT_CONSECUTIVE_5XX:
                    self.abort_reason = f"连续 {self.consecutive_5xx} 个 5xx"
                elif self.total >= 20 and self.error_rate_pct() > ABORT_ERROR_RATE_PCT:
                    self.abort_reason = f"错误率 {self.error_rate_pct():.1f}% 超过 {ABORT_ERROR_RATE_PCT}%"

    def error_rate_pct(self) -> float:
        return (self.errors / self.total * 100.0) if self.total else 0.0


def percentile(values: list[float], p: float) -> float:
    if not values:
        return 0.0
    ordered = sorted(values)
    idx = max(0, min(len(ordered) - 1, int(-(-p / 100.0 * len(ordered) // 1)) - 1))
    return round(ordered[idx], 1)


def pick_endpoint(base: str, root: str) -> tuple[str, str]:
    weights = [w for w, _ in ENDPOINT_MIX]
    _, template = random.choices(ENDPOINT_MIX, weights=weights, k=1)[0]
    url = template.format(base=base, root=root)
    label = url.replace(base, "").replace(root, "ROOT") or "/"
    return label, url


def one_request(url: str, key: str) -> tuple[int, float]:
    req = urllib.request.Request(url, method="GET")
    req.add_header("Authorization", f"Bearer {key}")
    req.add_header("Accept", "application/json")
    started = time.monotonic()
    try:
        with urllib.request.urlopen(req, timeout=REQUEST_TIMEOUT) as resp:
            resp.read(4096)
            status = resp.status
    except urllib.error.HTTPError as exc:
        status = exc.code
        try:
            exc.read(4096)
        except Exception:
            pass
    except Exception:
        status = 0
    return status, (time.monotonic() - started) * 1000.0


def peak_rpm(timeline: list[tuple[float, int]]) -> int:
    """任意滑动 60s 窗口内的最大请求数（近似：按 1s 分桶）。"""
    if not timeline:
        return 0
    span = max(t for t, _ in timeline)
    buckets = [0] * (int(span) + 2)
    for t, _ in timeline:
        buckets[int(t)] += 1
    window = 60
    if len(buckets) <= window:
        return sum(buckets)
    running = sum(buckets[:window])
    best = running
    for i in range(window, len(buckets)):
        running += buckets[i] - buckets[i - window]
        best = max(best, running)
    return best


def run_phase(
    name: str,
    burst: int,
    spec: dict,
    refill_rpm: float,
    base: str,
    root: str,
    key: str,
    stats: Stats,
) -> dict:
    capacity = max(1, min(burst, MAX_BURST))
    bucket = TokenBucket(refill_rpm, capacity)
    started = time.monotonic()
    issued = 0

    def worker() -> None:
        nonlocal issued
        while True:
            if stats.abort_reason:
                return
            if "duration" in spec and time.monotonic() - started >= spec["duration"]:
                return
            if "count" in spec and issued >= spec["count"]:
                return
            issued += 1
            bucket.acquire()
            label, url = pick_endpoint(base, root)
            status, latency = one_request(url, key)
            stats.record(label, status, latency)

    with ThreadPoolExecutor(max_workers=capacity) as pool:
        futures = [pool.submit(worker) for _ in range(capacity)]
        for fut in futures:
            fut.result()

    elapsed = time.monotonic() - started
    result = {
        "name": name,
        "burst": capacity,
        "refill_rpm_target": refill_rpm,
        "spec": spec,
        "elapsed_s": round(elapsed, 1),
        "requests": issued,
        "achieved_rpm": round(issued / elapsed * 60.0, 1) if elapsed else 0.0,
    }
    print(
        f"  {name:16} burst={capacity} 目标={refill_rpm}rpm "
        f"实发={issued} 实测={result['achieved_rpm']}rpm 用时={elapsed:.0f}s",
        flush=True,
    )
    return result


def main() -> int:
    parser = argparse.ArgumentParser(description="元舆分析平台只读压测器")
    parser.add_argument("--base", default=os.environ.get("YUANYU_BASE", DEFAULT_BASE))
    parser.add_argument("--root", default=os.environ.get("YUANYU_ROOT", DEFAULT_ROOT))
    parser.add_argument("--quick", action="store_true", help="快速档位（约 2 分钟）")
    parser.add_argument("--dry-run", action="store_true", help="只打印计划")
    parser.add_argument("--out", default=str(Path(__file__).with_name("api-loadtest-results.json")))
    args = parser.parse_args()

    phases = PHASES_QUICK if args.quick else PHASES_FULL

    if args.dry_run:
        print("档位计划:")
        for name, burst, spec, rpm in phases:
            print(f"  {name:16} burst={min(burst, MAX_BURST)} refill={rpm}rpm spec={spec}")
        print(f"\n安全上限: refill<=110rpm, burst<=8 -> 任意 60s 窗口 <=118 次 (<{SAFE_RPM_CEILING})")
        print("端点权重:")
        for weight, template in ENDPOINT_MIX:
            print(f"  {weight:>3}%  {template}")
        return 0

    key = os.environ.get("YUANYU_API_KEY", "").strip()
    if not key:
        print("ERROR: 请先 export YUANYU_API_KEY=...", file=sys.stderr)
        return 2

    stats = Stats()
    print(f"压测开始 base={args.base}")
    print(f"安全约束: refill<=110rpm, burst<=8, 任意 60s 窗口<=118 次 (上限 {SAFE_RPM_CEILING})")
    started_at = time.strftime("%F %T")

    phase_results = []
    for name, burst, spec, rpm in phases:
        if stats.abort_reason:
            print(f"  中止：{stats.abort_reason}")
            break
        phase_results.append(
            run_phase(name, burst, spec, rpm, args.base, args.root, key, stats)
        )

    lat = stats.latencies
    p95 = percentile(lat, 95)
    pk = peak_rpm(stats.timeline)
    passed = (
        stats.abort_reason is None
        and stats.error_rate_pct() <= 1.0
        and p95 <= 1000
        and pk <= SAFE_RPM_CEILING
    )

    by_endpoint = {}
    for endpoint, data in sorted(stats.by_endpoint.items()):
        lats = data["latencies"]
        by_endpoint[endpoint] = {
            "count": data["count"],
            "errors": data["errors"],
            "latency_ms": {
                "p50": percentile(lats, 50),
                "p90": percentile(lats, 90),
                "p95": percentile(lats, 95),
                "p99": percentile(lats, 99),
                "max": round(max(lats), 1) if lats else 0.0,
            },
        }

    payload = {
        "generated_at": started_at,
        "base": args.base,
        "mode": "quick" if args.quick else "full",
        "safety": {
            "refill_rpm_max": 110,
            "burst_max": MAX_BURST,
            "worst_case_per_60s": 118,
            "platform_limit_rpm": SAFE_RPM_CEILING,
        },
        "phases": phase_results,
        "summary": {
            "total_requests": stats.total,
            "errors": stats.errors,
            "error_rate_pct": round(stats.error_rate_pct(), 2),
            "status_counts": stats.status_counts,
            "latency_ms": {
                "p50": percentile(lat, 50),
                "p90": percentile(lat, 90),
                "p95": p95,
                "p99": percentile(lat, 99),
                "max": round(max(lat), 1) if lat else 0.0,
            },
            "peak_rpm": pk,
            "slo": {"p95_ms": 1000, "error_rate_pct": 1.0, "max_rpm": SAFE_RPM_CEILING},
            "passed": passed,
            "abort_reason": stats.abort_reason,
        },
        "by_endpoint": by_endpoint,
    }

    out_path = Path(args.out)
    out_path.write_text(json.dumps(payload, ensure_ascii=False, indent=2), encoding="utf-8")

    s = payload["summary"]
    print("\n=== 压测汇总 ===")
    print(f"请求总数 : {s['total_requests']}  错误 {s['errors']} ({s['error_rate_pct']}%)")
    print(f"延迟 ms  : P50={s['latency_ms']['p50']} P90={s['latency_ms']['p90']} "
          f"P95={s['latency_ms']['p95']} P99={s['latency_ms']['p99']} max={s['latency_ms']['max']}")
    print(f"峰值速率 : {pk} 次/分 (上限 {SAFE_RPM_CEILING})")
    print(f"判定     : {'通过' if passed else '未通过'}"
          + (f"  中止原因: {stats.abort_reason}" if stats.abort_reason else ""))
    print(f"结果文件 : {out_path}")
    return 0 if passed else 1


if __name__ == "__main__":
    sys.exit(main())
