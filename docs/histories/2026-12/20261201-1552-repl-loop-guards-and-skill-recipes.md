# 2026-12-01 15:52 - REPL Loop/Stuck Guards & Settle-Aware Batching Recipes

## User Request

Add reusable loop/stuck/circling detection and settle-aware polling helpers for `ocu js` / `ocu repl` scripts, and document low-latency multi-step recipes in `skills/open-computer-use/references/usage.md`.

## Main Changes

- Added `scripts/node-repl/loop-guard.mjs` (`createLoopGuard`, `waitForSettledState`, `normalizeScreenSignature`, `reverseScrollDirection`).
- Added tests in `scripts/node-repl/loop-guard.test.mjs`.
- Updated `skills/open-computer-use/references/usage.md` with settle-aware batching and loop-guard recipes.

## Affected Files

- `scripts/node-repl/loop-guard.mjs`
- `scripts/node-repl/loop-guard.test.mjs`
- `skills/open-computer-use/references/usage.md`
