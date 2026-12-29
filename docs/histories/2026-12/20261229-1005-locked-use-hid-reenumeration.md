# Tolerate transient USB HID re-enumeration during Locked Use display wake

When `LockedUseDisplayPreflight` wakes sleeping external monitors before
starting a Locked Use episode, USB hubs built into external displays can
briefly stop and re-enumerate attached keyboards or mice (~2 seconds after
wake). Previously `NativePhysicalInputBackend` treated every HID matching or
removal callback as a fatal topology change, which latched
`PhysicalInputMonitor` to `.failed`, triggered `guardLost`, and left the
Broker stuck in `awaitingManualUnlock` even while built-in keyboard/trackpad
input remained continuously observed.

`PhysicalInputBackend` now reports structured topology events (`.added`,
`.removed`, `.failed`) and exposes an idempotent `close(_:)`.
`NativePhysicalInputBackend` assigns monotonic device IDs, dynamically opens
and observes newly enumerated HID devices, and removes only the detached
device on removal. `PhysicalInputMonitor` recomputes required vs. observed
input categories on each change, keeps full fail-closed guarantees for
non-transient open errors or unrecovered category loss, and applies a 500 ms
re-enumeration grace window (`defaultReEnumerationGrace`) when transient
disconnects temporarily drop a category.

`PhysicalInputMonitorTests` adds coverage for USB hub hotplug re-enumeration
with built-in coverage, transient category loss recovering within the grace
window, unrecovered category loss failing after grace expiry, transient vs.
fatal open errors, and cancelling pending grace timers on `stop()`.
