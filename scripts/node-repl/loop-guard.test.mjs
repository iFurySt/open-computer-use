import test from "node:test";
import assert from "node:assert/strict";
import {
  createLoopGuard,
  normalizeScreenSignature,
  reverseScrollDirection,
  waitForSettledState,
} from "./loop-guard.mjs";

test("normalizeScreenSignature ignores ticking clocks and numbers", () => {
  assert.equal(
    normalizeScreenSignature("App=Clock\n1 text '12:45:01'"),
    normalizeScreenSignature("App=Clock\n1 text '12:45:02'")
  );
});

test("createLoopGuard detects stuck actions, empty scrolls, repeat limits, and circling", () => {
  const guard = createLoopGuard({ maxSameTap: 2, maxCycleRepeats: 3 });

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

  // Repeated identical clicks hit repeat_limit on 3rd click
  assert.equal(guard.record({ actionKey: "click:5", beforeTree: "Home", afterTree: "Search" }).status, "ok");
  assert.equal(guard.record({ actionKey: "click:5", beforeTree: "Search", afterTree: "Details" }).status, "ok");
  assert.equal(guard.record({ actionKey: "click:5", beforeTree: "Details", afterTree: "Cart" }).status, "repeat_limit");

  // Circling back to previously seen screens 3 times triggers circling
  const cycleGuard = createLoopGuard({ maxCycleRepeats: 3 });
  assert.equal(cycleGuard.record({ actionKey: "a", beforeTree: "Home", afterTree: "Settings" }).status, "ok");
  assert.equal(cycleGuard.record({ actionKey: "b", beforeTree: "Settings", afterTree: "Home" }).status, "ok"); // repeat 1
  assert.equal(cycleGuard.record({ actionKey: "a", beforeTree: "Home", afterTree: "Settings" }).status, "ok"); // repeat 2
  assert.equal(cycleGuard.record({ actionKey: "b", beforeTree: "Settings", afterTree: "Home" }).status, "circling"); // repeat 3
});

test("waitForSettledState resolves on fast transitions without fixed 1s sleep", async () => {
  let fakeNow = 0;
  const res = await waitForSettledState(
    async () => (fakeNow >= 30 ? "App=Editor\n1 text 'Saved'" : "App=Editor\n1 text 'Draft'"),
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
  assert.equal(res.elapsedMs, 180);
});
