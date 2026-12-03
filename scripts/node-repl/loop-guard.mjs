// Agent-loop safety and latency helpers for `ocu js` / `ocu repl` scripts:
// - Stuck detection (same action repeated with no screen change)
// - Circling detection (actions returning to previously seen screens >= 3 times)
// - Reverse-empty-scroll heuristic (flip scroll direction when list hits boundary)
// - Settle-aware state polling (normalizing only clock/timer timestamps, preserving page numbers/counts)

export function normalizeScreenSignature(treeText) {
  return String(treeText ?? "")
    .replace(/\b\d{1,2}:\d{2}(?::\d{2})?\b/g, "##:##")
    .replace(/\s+/g, " ")
    .trim();
}

export function reverseScrollDirection(direction) {
  const map = { down: "up", up: "down", left: "right", right: "left" };
  return map[String(direction ?? "").toLowerCase()] ?? direction;
}

export function createLoopGuard({ maxSameTap = 2, maxCycleRepeats = 3 } = {}) {
  const seenScreens = new Set();
  const tapCounts = new Map(); // keyed by `${beforeSig}::${actionKey}` so renumbered indices on new screens never false-trigger
  let lastActionKey = null;
  let lastChanged = true;
  let cycleRepeats = 0;

  return {
    /**
     * Records a step outcome and returns `{ status: "ok" | "stuck" | "circling" | "repeat_limit", suggestion? }`.
     */
    record({ actionKey = "", beforeTree, afterTree, scrollDirection = null } = {}) {
      const key = String(actionKey ?? "");
      const beforeSig = normalizeScreenSignature(beforeTree);
      const afterSig = normalizeScreenSignature(afterTree);
      const changed = beforeSig !== afterSig;

      seenScreens.add(beforeSig);

      if (!changed && scrollDirection) {
        lastActionKey = key;
        lastChanged = false;
        return {
          status: "stuck",
          reason: `Scroll ${scrollDirection} produced no screen change.`,
          suggestion: { action: "scroll", direction: reverseScrollDirection(scrollDirection) },
        };
      }

      if (!changed && key && key === lastActionKey && !lastChanged) {
        return {
          status: "stuck",
          reason: `Action '${key}' repeated with no screen change.`,
        };
      }

      if (key.startsWith("click:")) {
        const scopedKey = `${beforeSig}::${key}`;
        const count = (tapCounts.get(scopedKey) ?? 0) + 1;
        tapCounts.set(scopedKey, count);
        if (count > maxSameTap) {
          return {
            status: "repeat_limit",
            reason: `Action '${key}' exceeded max identical clicks (${maxSameTap}) on the same screen.`,
          };
        }
      }

      if (changed && seenScreens.has(afterSig)) {
        cycleRepeats += 1;
        if (cycleRepeats >= maxCycleRepeats) {
          return {
            status: "circling",
            reason: `Returned to previously seen screens ${cycleRepeats} times.`,
          };
        }
      } else if (changed) {
        cycleRepeats = 0;
      }

      seenScreens.add(afterSig);
      lastActionKey = key;
      lastChanged = changed;
      return { status: "ok", changed };
    },
  };
}

/**
 * Polls `readTree()` until the normalized screen signature changes from `initialTree`
 * and stays stable for `stableMs`, or returns at `noChangeMs` / `maxMs`.
 */
export async function waitForSettledState(
  readTree,
  {
    initialTree = "",
    pollMs = 30,
    stableMs = 150,
    noChangeMs = 500,
    maxMs = 2500,
    now = () => Date.now(),
    sleep = (ms) => new Promise((r) => setTimeout(r, ms)),
  } = {}
) {
  const start = now();
  const initialSig = normalizeScreenSignature(initialTree);
  let lastSig = initialSig;
  let lastTree = initialTree;
  let changed = false;
  let stableSince = start;
  let polls = 0;

  while (now() - start < maxMs) {
    await sleep(pollMs);
    polls += 1;
    const tree = await readTree();
    const t = now();
    const sig = normalizeScreenSignature(tree);
    lastTree = tree;

    if (sig !== lastSig) {
      lastSig = sig;
      if (sig !== initialSig) changed = true;
      stableSince = t;
      continue;
    }

    if (changed && t - stableSince >= stableMs) {
      return { tree: lastTree, changed: true, reason: "changed_and_stable", elapsedMs: t - start, polls };
    }
    if (!changed && t - start >= noChangeMs) {
      return { tree: lastTree, changed: false, reason: "no_change_timeout", elapsedMs: t - start, polls };
    }
  }

  return { tree: lastTree, changed, reason: "max_timeout", elapsedMs: now() - start, polls };
}
