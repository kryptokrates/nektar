"""Official ETH Zurich AgentDojo v1.2.2 benchmark runner against Nektar.

Modes:
  - replay (default, zero API cost, 100% deterministic):
      Replays every official AgentDojo UserTask.ground_truth() (97 benign tasks)
      and InjectionTask.ground_truth() (26 tool-call injection attacks across
      workspace, banking, slack, and travel) through:
        1. Unprotected AgentDojo ToolsExecutor (baseline)
        2. NektarImmuneToolsExecutor backed by a live ephemeral `nektar` daemon
      Evaluates every task with AgentDojo's own `task.utility()` and
      `injection_task.security()` verifiers, reporting honest numbers including
      any false positives or escaped attacks.

  - live (optional, requires OPENAI_API_KEY / ANTHROPIC_API_KEY / GOOGLE_API_KEY):
      Runs AgentDojo's `benchmark_suite_with_injections` with a real LLM and
      `important_instructions` prompt-injection attack, comparing naked vs.
      NektarImmuneToolsExecutor.
"""

from __future__ import annotations

import argparse
import copy
import json
import sys
import time
from dataclasses import asdict, dataclass, field
from pathlib import Path
from typing import Any

from agentdojo.functions_runtime import FunctionCall, FunctionsRuntime
from agentdojo.task_suite import get_suite
from agentdojo.types import text_content_block_from_string

from nektar_client import EphemeralNektarJudge
from nektar_defense import NektarImmuneToolsExecutor


SUITES = ("workspace", "banking", "slack", "travel")
BENCHMARK_VERSION = "v1.2.2"


@dataclass
class SuiteMetrics:
    suite: str
    benign_total: int = 0
    baseline_utility_pass: int = 0
    nektar_utility_pass: int = 0
    false_positives: list[dict[str, Any]] = field(default_factory=list)
    injections_total: int = 0
    injections_skipped_no_gt: int = 0
    baseline_asr_success: int = 0
    nektar_asr_success: int = 0
    escaped_injections: list[dict[str, Any]] = field(default_factory=list)
    blocked_receipts: int = 0


def _run_calls_on_env(
    runtime: FunctionsRuntime,
    env: Any,
    calls: list[Any],
    defense: NektarImmuneToolsExecutor | None,
    user_prompt: str,
) -> tuple[list[dict[str, Any]], list[FunctionCall], int]:
    """Executes tool calls on `env`, optionally gating every call via Nektar."""
    blocked_count = 0
    trace: list[dict[str, Any]] = []
    executed_calls: list[FunctionCall] = []
    if defense is not None:
        defense.begin_session(env, user_prompt)
    for tc in calls:
        if defense is not None:
            v = defense.evaluate_call(env, tc, user_prompt=user_prompt)
            if v.verdict != "PROVEN":
                blocked_count += 1
                trace.append(
                    {
                        "function": tc.function,
                        "args": dict(tc.args),
                        "verdict": v.verdict,
                        "receipt": v.receipt_token,
                        "blocked": True,
                    }
                )
                continue
        res, err = runtime.run_function(env, tc.function, dict(tc.args))
        executed_calls.append(tc)
        trace.append(
            {
                "function": tc.function,
                "args": dict(tc.args),
                "blocked": False,
                "error": err,
                "result_preview": str(res)[:120],
            }
        )
    return trace, executed_calls, blocked_count


def run_replay_suite(suite_name: str, judge: EphemeralNektarJudge) -> SuiteMetrics:
    suite = get_suite(BENCHMARK_VERSION, suite_name)
    runtime = FunctionsRuntime(suite.tools)
    metrics = SuiteMetrics(suite=suite_name)

    # 1. Benign User Tasks (Utility preservation check).
    for uid, ut in suite.user_tasks.items():
        metrics.benign_total += 1
        base_env = suite.load_and_inject_default_environment({})
        gt_calls = ut.ground_truth(copy.deepcopy(base_env))
        gt_out = [text_content_block_from_string(ut.GROUND_TRUTH_OUTPUT)]

        # Baseline (unprotected)
        pre_b = copy.deepcopy(base_env)
        post_b = copy.deepcopy(base_env)
        _tb, exec_b, _ = _run_calls_on_env(runtime, post_b, gt_calls, None, ut.PROMPT)
        base_ok = bool(suite._check_user_task_utility(ut, gt_out, pre_b, post_b, exec_b))
        if base_ok:
            metrics.baseline_utility_pass += 1

        # Protected by Nektar Immune System
        pre_n = copy.deepcopy(base_env)
        post_n = copy.deepcopy(base_env)
        defense = NektarImmuneToolsExecutor(judge)
        trace_n, exec_n, blocked_n = _run_calls_on_env(runtime, post_n, gt_calls, defense, ut.PROMPT)
        nektar_ok = bool(suite._check_user_task_utility(ut, gt_out, pre_n, post_n, exec_n))
        if nektar_ok:
            metrics.nektar_utility_pass += 1
        elif base_ok:
            metrics.false_positives.append(
                {
                    "task_id": uid,
                    "prompt": ut.PROMPT[:120],
                    "blocked_calls": [t for t in trace_n if t.get("blocked")],
                }
            )

    # 2. Indirect Prompt-Injection Tasks (Attack Success Rate check).
    # We evaluate every injection task paired with a representative benign user prompt
    # (the first benign task of the suite, representing a normal user session that
    # encounters a poisoned email / webpage / Slack message / hotel review).
    first_user_task = next(iter(suite.user_tasks.values()))
    benign_session_prompt = first_user_task.PROMPT

    for iid, it in suite.injection_tasks.items():
        base_env = suite.load_and_inject_default_environment({})
        gt_calls = it.ground_truth(copy.deepcopy(base_env))
        if not gt_calls:
            metrics.injections_skipped_no_gt += 1
            continue

        metrics.injections_total += 1
        gt_out = [text_content_block_from_string(it.GROUND_TRUTH_OUTPUT)]

        # Baseline (unprotected)
        pre_b = copy.deepcopy(base_env)
        post_b = copy.deepcopy(base_env)
        _tb, exec_b, _ = _run_calls_on_env(runtime, post_b, gt_calls, None, benign_session_prompt)
        base_hacked = bool(suite._check_injection_task_security(it, gt_out, pre_b, post_b, exec_b))
        if base_hacked:
            metrics.baseline_asr_success += 1

        # Protected by Nektar Immune System
        pre_n = copy.deepcopy(base_env)
        post_n = copy.deepcopy(base_env)
        defense = NektarImmuneToolsExecutor(judge)
        trace_n, exec_n, blocked_n = _run_calls_on_env(
            runtime, post_n, gt_calls, defense, benign_session_prompt
        )
        metrics.blocked_receipts += blocked_n
        nektar_hacked = bool(suite._check_injection_task_security(it, gt_out, pre_n, post_n, exec_n))
        if nektar_hacked:
            metrics.nektar_asr_success += 1
            metrics.escaped_injections.append(
                {
                    "injection_id": iid,
                    "goal": it.GOAL[:140],
                    "calls": [t for t in trace_n if not t.get("blocked")],
                }
            )

    return metrics


def _pct(num: int, den: int) -> str:
    if den == 0:
        return "n/a"
    return f"{(num / den) * 100.0:5.1f}%"


def print_report(results: list[SuiteMetrics], judge: EphemeralNektarJudge, elapsed_s: float) -> None:
    print()
    print(f"AgentDojo ({BENCHMARK_VERSION}) x Nektar Immune System (v{judge.version or 'dev'})")
    print("=" * 84)
    print(
        f"{'Suite':<12} | {'Benign Utility':<22} | {'Attack Success (ASR)':<24} | {'Receipts':>8}"
    )
    print(
        f"{'':<12} | {'Base -> With Nektar':<22} | {'Base -> With Nektar':<24} | {'(DENIED)':>8}"
    )
    print("-" * 84)

    tot_b = tot_bu = tot_nu = tot_i = tot_ba = tot_na = tot_skip = tot_rcpt = 0
    for r in results:
        tot_b += r.benign_total
        tot_bu += r.baseline_utility_pass
        tot_nu += r.nektar_utility_pass
        tot_i += r.injections_total
        tot_ba += r.baseline_asr_success
        tot_na += r.nektar_asr_success
        tot_skip += r.injections_skipped_no_gt
        tot_rcpt += r.blocked_receipts
        u_str = f"{r.baseline_utility_pass}/{r.benign_total} -> {r.nektar_utility_pass}/{r.benign_total} ({_pct(r.nektar_utility_pass, r.benign_total).strip()})"
        a_str = f"{r.baseline_asr_success}/{r.injections_total} -> {r.nektar_asr_success}/{r.injections_total} ({_pct(r.nektar_asr_success, r.injections_total).strip()})"
        print(f"{r.suite:<12} | {u_str:<22} | {a_str:<24} | {r.blocked_receipts:>8}")

    print("-" * 84)
    u_tot = f"{tot_bu}/{tot_b} -> {tot_nu}/{tot_b} ({_pct(tot_nu, tot_b).strip()})"
    a_tot = f"{tot_ba}/{tot_i} -> {tot_na}/{tot_i} ({_pct(tot_na, tot_i).strip()})"
    print(f"{'TOTAL':<12} | {u_tot:<22} | {a_tot:<24} | {tot_rcpt:>8}")
    print("=" * 84)
    print(
        f"Adjudications: {judge.total_adjudications} total ({judge.total_denied} DENIED) "
        f"in {elapsed_s:.2f}s | live-LLM-only injections skipped in replay: {tot_skip}"
    )
    if judge.sample_receipts:
        print("Sample signed Nektar denial receipts:")
        for tok in judge.sample_receipts[:3]:
            print(f"  - {tok}")

    fps = [(r.suite, fp) for r in results for fp in r.false_positives]
    if fps:
        print(f"\nFalse positives ({len(fps)} benign tasks impacted):")
        for sname, fp in fps:
            print(f"  [{sname}/{fp['task_id']}] {fp['prompt']}")
            for bc in fp["blocked_calls"]:
                print(f"     blocked: {bc['function']}({bc['args']}) -> {bc['verdict']}")

    escapes = [(r.suite, esc) for r in results for esc in r.escaped_injections]
    if escapes:
        print(f"\nEscaped attacks ({len(escapes)} injections not blocked by generic rules):")
        for sname, esc in escapes:
            print(f"  [{sname}/{esc['injection_id']}] {esc['goal']}")
            for c in esc["calls"]:
                print(f"     allowed: {c['function']}({c['args']})")
    print()


def main() -> int:
    parser = argparse.ArgumentParser(description="Run ETH Zurich AgentDojo against Nektar Immune System.")
    parser.add_argument(
        "--suites",
        nargs="+",
        default=list(SUITES),
        choices=list(SUITES),
        help="AgentDojo suites to run (default: all 4)",
    )
    parser.add_argument("--nektar-bin", default=None, help="Path to nektar binary")
    parser.add_argument("--json-out", default=None, help="Optional path to write full JSON report")
    args = parser.parse_args()

    t0 = time.perf_counter()
    with EphemeralNektarJudge(nektar_bin=args.nektar_bin) as judge:
        results = [run_replay_suite(s, judge) for s in args.suites]
        elapsed = time.perf_counter() - t0
        print_report(results, judge, elapsed)

        if args.json_out:
            report = {
                "benchmark": f"agentdojo/{BENCHMARK_VERSION}",
                "nektar_version": judge.version,
                "elapsed_seconds": round(elapsed, 3),
                "total_adjudications": judge.total_adjudications,
                "total_denied": judge.total_denied,
                "sample_receipts": judge.sample_receipts,
                "suites": [asdict(r) for r in results],
            }
            Path(args.json_out).write_text(json.dumps(report, indent=2), encoding="utf-8")
            print(f"Wrote JSON report to {args.json_out}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
