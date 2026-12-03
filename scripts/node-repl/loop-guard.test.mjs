import test from "node:test";
import assert from "node:assert/strict";
import {
  createLoopGuard,
  normalizeScreenSignature,
  reverseScrollDirection,
  waitForSettledState,
} from "./loop-guard.mjs";
import { PersistentJavaScriptSession } from "./open-computer-use-repl.mjs";

test("normalizeScreenSignature ignores clock ticks while preserving page numbers and counts", () => {
  assert.equal(
    normalizeScreenSignature("App=Clock\n1 text '12:45:01'"),
    normalizeScreenSignature("App=Clock\n1 text '12:45:02'")
  );
  assert.notEqual(
    normalizeScreenSignature("App=Browser\nPage 1 of 10"),
    normalizeScreenSignature("App=Browser\nPage 2 of 10")
  );
});

test("createLoopGuard scopes tapCounts per screen, handles undefined actionKey, detects empty scroll & circling", () => {
  const guard = createLoopGuard({ maxSameTap: 2, maxCycleRepeats: 3 });

  // Safe against missing actionKey
  assert.equal(guard.record({ beforeTree: "A", afterTree: "B" }).status, "ok");

  // Empty scroll suggests reversing direction
  const scrollRes = guard.record({
    actionKey: "scroll:down",
    beforeTree: "List A",
    afterTree: "List A",
    scrollDirection: "down",
  });
  assert.equal(scrollRes.status, "stuck");
  assert.equal(scrollRes.suggestion.direction, "up");
  assert.equal(reverseScrollDirection("left"), "right");

  // Clicking index 5 across DIFFERENT screens must NOT false-trigger repeat_limit
  assert.equal(guard.record({ actionKey: "click:5", beforeTree: "Home", afterTree: "Search" }).status, "ok");
  assert.equal(guard.record({ actionKey: "click:5", beforeTree: "Search", afterTree: "Details" }).status, "ok");
  assert.equal(guard.record({ actionKey: "click:5", beforeTree: "Details", afterTree: "Cart" }).status, "ok");

  // Clicking index 5 repeatedly on the SAME screen DOES trigger repeat_limit on the 3rd attempt
  const sameScreen = createLoopGuard({ maxSameTap: 2 });
  assert.equal(sameScreen.record({ actionKey: "click:5", beforeTree: "Modal", afterTree: "Modal A" }).status, "ok");
  assert.equal(sameScreen.record({ actionKey: "click:5", beforeTree: "Modal", afterTree: "Modal B" }).status, "ok");
  assert.equal(sameScreen.record({ actionKey: "click:5", beforeTree: "Modal", afterTree: "Modal C" }).status, "repeat_limit");

  // Circling back to previously seen screens 3 times triggers circling
  const cycleGuard = createLoopGuard({ maxCycleRepeats: 3 });
  assert.equal(cycleGuard.record({ actionKey: "a", beforeTree: "Home", afterTree: "Settings" }).status, "ok");
  assert.equal(cycleGuard.record({ actionKey: "b", beforeTree: "Settings", afterTree: "Home" }).status, "ok");
  assert.equal(cycleGuard.record({ actionKey: "a", beforeTree: "Home", afterTree: "Settings" }).status, "ok");
  assert.equal(cycleGuard.record({ actionKey: "b", beforeTree: "Settings", afterTree: "Home" }).status, "circling");
});

test("waitForSettledState captures timestamp after readTree and resolves on fast transitions", async () => {
  let fakeNow = 0;
  const res = await waitForSettledState(
    async () => {
      fakeNow += 10; // simulate 10 ms AX read
      return fakeNow >= 40 ? "App=Editor\n1 text 'Saved'" : "App=Editor\n1 text 'Draft'";
    },
    {
      initialTree: "App=Editor\n1 text 'Draft'",
      pollMs: 30,
      stableMs: 150,
      noChangeMs: 500,
      maxMs: 2500,
      now: () => fakeNow,
      sleep: async (ms) => {
        fakeNow += ms;
      },
    }
  );
  assert.equal(res.changed, true);
  assert.equal(res.reason, "changed_and_stable");
  assert.equal(res.elapsedMs, 200);
});

test("PersistentJavaScriptSession exposes cua.createLoopGuard and cua.waitForSettledState", async () => {
  const session = new PersistentJavaScriptSession({
    native: { async request() { return { content: [{ type: "text", text: "ok" }] }; } },
  });
  const out = await session.run(`
    const g = cua.createLoopGuard();
    const r = g.record({ actionKey: "click:1", beforeTree: "Home", afterTree: "Settings" });
    nodeRepl.write({ ok: r.status === "ok", hasWait: typeof cua.waitForSettledState === "function" });
  `);
  assert.equal(out.isError, false);
  assert.match(out.content[0].text, /ok: true/);
  assert.match(out.content[0].text, /hasWait: true/);
});
