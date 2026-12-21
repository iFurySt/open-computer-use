# Acknowledge normal macOS screen unlocks in the app agent

Issue #250 reported that after a Locked Use stop latches `awaitingManualUnlock`,
normal macOS password unlocks fire `com.apple.screenIsUnlocked` without clearing
the latch unless a client also happens to make an OCU tool call while the Mac is
unlocked.

Added `LockedUseManualUnlockObserver` and wired it into `MacOSAppAgentRuntime`
in `MacOSAppAgentProxy.swift`. When `com.apple.screenIsUnlocked` (or
`com.apple.sessionagent.screenIsUnlocked`) arrives — and once at agent startup
if already unlocked — the observer checks that the Broker observer socket
exists, verifies via `LockedUseSession.current()` that the session is actually
`.unlocked` (with a short bounded settle poll if WindowServer lags behind the
notification), and sends a single authenticated `.observer` `.status` message
with that session.

Broker policy, peer authentication, audit-session matching, permits, and guard
release invariants are unchanged. `LockedUseManualUnlockObserverTests` verifies
real `LockedUseBrokerCoordinator` latch clearing, lagging WindowServer reads,
locked/unavailable/missing-socket short-circuits, active-lease isolation,
cross-session rejection, sibling-notification deduplication, and `stop()`
cleanup offline without locking the machine.
