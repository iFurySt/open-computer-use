---
"@cherrystudio/computer-use": minor
---

Extend window enumeration with coverage information and add window-bound control locators with ancestor and descendant filters. Filter results before transmission and page through one bounded observation. Recheck targets before input and verify observed values with bounded, cancellable sampling. Preserve legacy capability discovery and reject redirected observations. Reject reused window IDs when AX identity changes. Distinguish field readback from submission using a separate status control and verify multiple conditions in one window snapshot.

Report the final macOS action channel on request, require per-action permission for global pointer events, and detect partial text writes and selection replacements without replaying input.

Add window-scoped incremental AX observations and replay. Negotiate compact macOS snapshots with focus information, refresh action references on every read, and return a bounded full view when comparison is unsafe or more expensive.

Allow conditional locator actions against an observer revision. Reject stale macOS keyboard targets when focus moves between controls in the same window.

Interrupt macOS input sequences on cancellation and stop typing on a detected focus change. Release held keys and buttons before app stop completes. Preserve native cleanup failures across cancellation and timeout.

Add an opt-in macOS SDK coordinator for private clients in one host. Reject conflicting writes and expire action references, cursors and AX revisions after a peer action or a trusted host input notice.

Let macOS tasks wait for a bounded gap in desktop input before disruptive operations. Reject busy or unknown activity without dispatch, and keep background reads, cancellation and stop available during the wait.

Add opt-in macOS pointer activity for observed windows. A matching external pointer event expires action references, query cursors and AX revisions and can interrupt input. The runtime only watches the target process and does not subscribe to keyboard events.

Extend native control queries, compact observations, delivery reports and private client coordination to Windows and Linux. Add optional input gaps on Windows and X11. Wayland declines this guard when desktop-wide activity cannot be established.
