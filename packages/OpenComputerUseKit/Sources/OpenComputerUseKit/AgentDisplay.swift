import AppKit
import ApplicationServices
import CoreGraphics
import Foundation
import OpenComputerUseVirtualDisplayShim

public enum WindowPlacement: String, CaseIterable, Sendable {
    case keep
    case agentDisplay = "agent_display"
    case restore
}

func parseWindowPlacement(_ rawValue: String?) throws -> WindowPlacement {
    let normalized = rawValue?
        .trimmingCharacters(in: .whitespacesAndNewlines)
        .lowercased() ?? WindowPlacement.keep.rawValue

    guard let placement = WindowPlacement(rawValue: normalized) else {
        let expected = WindowPlacement.allCases.map(\.rawValue).joined(separator: ", ")
        throw ComputerUseError.message(
            "Invalid window_placement '\(rawValue ?? "")'. Expected one of: \(expected)"
        )
    }

    return placement
}

/// Where a parked window goes on the agent display: inset from the top-left
/// corner, clamped so at least the top-left `minVisible` points stay inside the
/// display when the window is larger than it.
func agentDisplayPlacement(windowSize: CGSize, displayBounds: CGRect, inset: CGFloat = 40, minVisible: CGFloat = 200) -> CGPoint {
    let maxX = max(displayBounds.minX, displayBounds.maxX - max(windowSize.width, minVisible))
    let maxY = max(displayBounds.minY, displayBounds.maxY - max(windowSize.height, minVisible))
    return CGPoint(
        x: min(displayBounds.minX + inset, maxX),
        y: min(displayBounds.minY + inset, maxY)
    )
}

/// Where the agent display goes once macOS has added it, or nil to leave the
/// arrangement alone. macOS puts a new display beside the main one and can push
/// the user's other displays aside, leaving the invisible display between two
/// of theirs where the pointer crosses it. When any of theirs moved, they go
/// back to `displaysBefore` and the agent display goes past the right edge of
/// the rightmost of them. A single display never moves.
func agentDisplayOrigin(displaysBefore: [CGRect], displaysNow: [CGRect]) -> CGPoint? {
    guard displaysBefore.count == displaysNow.count,
          zip(displaysBefore, displaysNow).allSatisfy({ old, new in
              old.size == new.size && !old.isEmpty && !new.isEmpty &&
                  old.origin.x.isFinite && old.origin.y.isFinite && new.origin.x.isFinite && new.origin.y.isFinite
          }),
          displaysBefore != displaysNow, let rightmost = displaysBefore.max(by: { $0.maxX < $1.maxX }) else {
        return nil
    }
    return CGPoint(x: rightmost.maxX, y: rightmost.minY)
}

/// Windows macOS moved onto a new agent display: on one of the user's displays
/// before the agent display was created, and moved onto the agent display since.
/// Each maps to the origin it had before. A window that reached into the agent
/// display's area is pulled onto its own display instead (macOS leaves a window
/// it took off the last agent display hanging past the main display's edge, so
/// back at its origin most of it would still be on the agent display). A frame
/// on none of the user's displays is not a place to return to (frames read while
/// Spaces switch are shifted off them).
func windowsMovedOntoAgentDisplay(_ displayBounds: CGRect, userDisplays: [CGRect], before: [CGWindowID: CGRect], now: [CGWindowID: CGRect]) -> [CGWindowID: CGPoint] {
    before.reduce(into: [:]) { moved, window in
        let old = window.value
        let area = { (display: CGRect) in display.intersection(old).width * display.intersection(old).height }
        guard let home = userDisplays.filter({ $0.intersects(old) }).max(by: { area($0) < area($1) }),
              let frame = now[window.key], frame.origin != old.origin, displayBounds.intersects(frame)
        else { return }
        moved[window.key] = !displayBounds.intersects(old) ? old.origin : CGPoint(
            x: max(home.minX, min(old.minX, home.maxX - old.width)),
            y: max(home.minY, min(old.minY, home.maxY - old.height))
        )
    }
}

/// The agent's own display: a virtual display (the mechanism behind Screen
/// Sharing's headless sessions) that the user never sees. A window parked on it
/// is genuinely on screen for WindowServer, so its app renders it, exposes its
/// full accessibility tree and accepts input, while the user's Space, foreground
/// app and pointer are untouched. Parking moves the window's frame (AX
/// position, no activation); the original position is restored on `restore`
/// and at process exit, and the display is removed once nothing is parked.
final class AgentDisplay: @unchecked Sendable {
    static let shared = AgentDisplay()

    static let displaySize = CGSize(width: 1920, height: 1080)
    // Upper bounds for the polls; the observed values are far lower and are
    // logged with OPEN_COMPUTER_USE_DEBUG_TIMING=1.
    static let displaySettle: TimeInterval = 3.0
    static let moveSettle: TimeInterval = 2.0
    // Fallback sleeps when the observation SPIs are unavailable.
    static let displayFallbackSettle: TimeInterval = 0.5
    static let moveFallbackSettle: TimeInterval = 1.0

    struct ParkedWindow {
        let pid: pid_t
        let element: AXUIElement
        let originalPosition: CGPoint
        /// The other Space the window came from; restore returns it there.
        let originalSpace: UInt64?
    }

    private let lock = NSLock()
    private var handle: UnsafeMutableRawPointer?
    private(set) var displayID: CGDirectDisplayID = 0
    private(set) var displaySpaceIDs: Set<UInt64> = []
    private var parked: [CGWindowID: ParkedWindow] = [:]
    private var exitHookInstalled = false

    var isSupported: Bool {
        ocu_virtual_display_is_supported() != 0
    }

    var displayBounds: CGRect? {
        displayID == 0 ? nil : CGDisplayBounds(displayID)
    }

    func isParked(windowID: CGWindowID) -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return parked[windowID] != nil
    }

    func parkedWindowIDs(pid: pid_t) -> [CGWindowID] {
        lock.lock()
        defer { lock.unlock() }
        return parked.filter { $0.value.pid == pid }.map(\.key)
    }

    /// Move `window` onto the agent display. Returns the display bounds.
    @discardableResult
    func park(windowID: CGWindowID, pid: pid_t, window: AXUIElement) throws -> CGRect {
        lock.lock()
        defer { lock.unlock() }

        let bounds = try ensureDisplay()
        if parked[windowID] != nil {
            return bounds
        }

        guard let position = axPoint(window, kAXPositionAttribute as String) else {
            throw ComputerUseError.stateUnavailable("window_placement 'agent_display' could not read the window position")
        }
        let size = axSize(window) ?? CGSize(width: 800, height: 600)
        let target = agentDisplayPlacement(windowSize: size, displayBounds: bounds)
        let start = TimingLog.now()
        try setAXPosition(window, target)
        parked[windowID] = ParkedWindow(pid: pid, element: window, originalPosition: position, originalSpace: Self.otherSpace(of: windowID))
        installExitHookIfNeeded()
        waitForWindow(windowID, toLandOn: displaySpaceIDs, or: bounds)
        TimingLog.log("agent_display.park", since: start)
        return bounds
    }

    /// Wait until the window's frame sits inside the display and, when the
    /// Space SPI is available, WindowServer also reports it on one of the
    /// display's Spaces. Space membership alone precedes the frame update.
    private func waitForWindow(_ windowID: CGWindowID, toLandOn spaceIDs: Set<UInt64>, or bounds: CGRect) {
        let spi = SkyLightSPI.shared
        let landed = waitUntil(timeout: Self.moveSettle) {
            guard let frame = Self.windowFrame(windowID),
                  bounds.contains(CGPoint(x: frame.minX + 1, y: frame.minY + 1))
            else { return false }
            if !spaceIDs.isEmpty, let spaces = spi.spaces(forWindow: windowID) {
                return spaces.contains(where: spaceIDs.contains)
            }
            return true
        }
        if landed == nil {
            Thread.sleep(forTimeInterval: Self.moveFallbackSettle)
        }
    }

    private static func windowFrame(_ windowID: CGWindowID) -> CGRect? {
        let infoList = CGWindowListCopyWindowInfo([.optionAll], kCGNullWindowID) as? [[String: Any]] ?? []
        for info in infoList {
            guard let number = info[kCGWindowNumber as String] as? NSNumber, number.uint32Value == windowID,
                  let dictionary = info[kCGWindowBounds as String] as? NSDictionary,
                  let bounds = CGRect(dictionaryRepresentation: dictionary) else { continue }
            return bounds
        }
        return nil
    }

    static func isRestored(frame: CGRect, to originalPosition: CGPoint, tolerance: CGFloat = 1) -> Bool {
        abs(frame.minX - originalPosition.x) < tolerance
            && abs(frame.minY - originalPosition.y) < tolerance
    }

    /// Put a parked window back where it was.
    func restore(windowID: CGWindowID) throws {
        lock.lock()
        defer { lock.unlock() }
        guard let entry = parked[windowID] else {
            return
        }
        let start = TimingLog.now()
        // A frame moved back lands on the display's current Space. Assigning the
        // process to the window's own Space first keeps it there; only when no
        // other window of the app would move along.
        let space = entry.originalSpace.flatMap { canReturn(pid: entry.pid, to: $0, excluding: windowID) ? $0 : nil }
        if let space { SkyLightSPI.shared.assignProcess(entry.pid, toSpace: space) }
        defer { if space != nil { SkyLightSPI.shared.assignProcess(entry.pid, toSpace: 0) } }
        do {
            try setAXPosition(entry.element, entry.originalPosition)
        } catch {
            // A closed target no longer needs restoration. Forget it so the
            // virtual display can still be removed. Keep live failures for a
            // later retry instead of losing the original position.
            if Self.windowFrame(windowID) == nil {
                parked.removeValue(forKey: windowID)
                destroyDisplayIfIdle()
                return
            }
            throw error
        }
        let back = waitUntil(timeout: Self.moveSettle) {
            guard let frame = Self.windowFrame(windowID) else { return false }
            return Self.isRestored(frame: frame, to: entry.originalPosition)
        }
        if back == nil {
            Thread.sleep(forTimeInterval: Self.moveFallbackSettle)
            guard let frame = Self.windowFrame(windowID) else {
                parked.removeValue(forKey: windowID)
                destroyDisplayIfIdle()
                return
            }
            guard Self.isRestored(frame: frame, to: entry.originalPosition) else {
                throw ComputerUseError.stateUnavailable(
                    "window_placement 'restore' could not confirm that the window returned to its original position"
                )
            }
        }
        parked.removeValue(forKey: windowID)
        TimingLog.log("agent_display.restore", since: start)
        destroyDisplayIfIdle()
    }

    func restoreAll() {
        lock.lock()
        let windowIDs = Array(parked.keys)
        lock.unlock()
        for windowID in windowIDs {
            try? restore(windowID: windowID)
        }
    }

    /// Restore every window parked for one application. Unlike process-exit
    /// cleanup, an explicit restore reports a live failure to the caller after
    /// attempting the remaining windows.
    func restoreAll(pid: pid_t) throws {
        let windowIDs = parkedWindowIDs(pid: pid)
        var firstError: Error?
        for windowID in windowIDs {
            do {
                try restore(windowID: windowID)
            } catch {
                firstError = firstError ?? error
            }
        }
        if let firstError {
            throw firstError
        }
    }

    // MARK: - Display lifecycle (call with lock held)

    private func ensureDisplay() throws -> CGRect {
        try VirtualDisplayConfig.current.requireEnabled()
        if displayID != 0, let bounds = displayBounds, !bounds.isEmpty {
            return bounds
        }
        guard isSupported else {
            throw ComputerUseError.message("window_placement 'agent_display' is unavailable: CGVirtualDisplay is not present on this macOS")
        }
        let spi = SkyLightSPI.shared
        let spacesBefore = Set((spi.managedDisplaySpaces() ?? [:]).values.flatMap { $0 })
        let mainDisplayBefore = CGMainDisplayID()
        let displaysBefore = Self.activeDisplays().map { (id: $0, bounds: CGDisplayBounds($0), mirror: CGDisplayMirrorsDisplay($0)) }
        let windowsBefore = Self.appWindows()
        let start = TimingLog.now()
        var newHandle: UnsafeMutableRawPointer?
        let id = ocu_virtual_display_create("Open Computer Use", UInt32(Self.displaySize.width), UInt32(Self.displaySize.height), 60, &newHandle)
        guard id != 0, let newHandle else {
            throw ComputerUseError.message("window_placement 'agent_display' could not create the agent display")
        }
        handle = newHandle
        displayID = id
        TimingLog.log("agent_display.create", since: start)

        // Ready means WindowServer reports the display's bounds and has given
        // it a Space; without the Space SPI, fall back to a fixed settle.
        var newSpaces: Set<UInt64> = []
        let ready = waitUntil(timeout: Self.displaySettle) {
            guard let bounds = self.displayBounds, !bounds.isEmpty else { return false }
            guard let displays = spi.managedDisplaySpaces() else { return true }
            newSpaces = Set(displays.values.flatMap { $0 }).subtracting(spacesBefore)
            return !newSpaces.isEmpty
        }
        if ready == nil, displayBounds?.isEmpty != false {
            destroyDisplay()
            throw ComputerUseError.message("window_placement 'agent_display' timed out waiting for the agent display")
        }
        if newSpaces.isEmpty {
            Thread.sleep(forTimeInterval: Self.displayFallbackSettle)
        }
        displaySpaceIDs = newSpaces
        placeBesideUserDisplays(id, displaysBefore: displaysBefore, mainDisplayBefore: mainDisplayBefore)
        returnRememberedWindows(windowsBefore, userDisplays: displaysBefore.map(\.bounds))
        TimingLog.log("agent_display.ready", since: start)
        return displayBounds ?? .zero
    }

    /// Put the user's displays back where they were when macOS pushed them
    /// aside for the agent display, and the agent display past the rightmost
    /// (see `agentDisplayOrigin`). A display mirroring another is left alone:
    /// setting its origin would take it out of the mirror set.
    private func placeBesideUserDisplays(_ id: CGDirectDisplayID, displaysBefore: [(id: CGDirectDisplayID, bounds: CGRect, mirror: CGDirectDisplayID)], mainDisplayBefore: CGDirectDisplayID) {
        // A hotplug, mode change, mirror change or main-display switch is not the
        // automatic origin shift we intend to undo.
        guard CGMainDisplayID() == mainDisplayBefore,
              Set(Self.activeDisplays()) == Set(displaysBefore.map(\.id) + [id]),
              displaysBefore.allSatisfy({ CGDisplayMirrorsDisplay($0.id) == $0.mirror && CGDisplayBounds($0.id).size == $0.bounds.size }) else { return }
        let theirs = displaysBefore.filter { $0.mirror == kCGNullDirectDisplay }
        guard let origin = agentDisplayOrigin(displaysBefore: theirs.map(\.bounds), displaysNow: theirs.map { CGDisplayBounds($0.id) }) else {
            return
        }
        var config: CGDisplayConfigRef?
        guard CGBeginDisplayConfiguration(&config) == .success, let config else { return }
        var completed = false
        defer { if !completed { CGCancelDisplayConfiguration(config) } }
        for display in theirs {
            guard let x = Int32(exactly: display.bounds.minX), let y = Int32(exactly: display.bounds.minY),
                  CGConfigureDisplayOrigin(config, display.id, x, y) == .success else { return }
        }
        guard let x = Int32(exactly: origin.x), let y = Int32(exactly: origin.y),
              CGConfigureDisplayOrigin(config, id, x, y) == .success else { return }
        completed = true
        // Best effort: on failure the arrangement stays as macOS made it. The
        // configuration is invalid on return either way.
        _ = CGCompleteDisplayConfiguration(config, .forSession)
    }

    /// macOS remembers windows on a display it has seen before, and the agent
    /// display has the same identity every time: a window still on an earlier
    /// one when it went away (the process was killed before restoring) is moved
    /// onto every new one, off the user's screen. Each goes back where it was.
    private func returnRememberedWindows(_ before: [CGWindowID: (pid: pid_t, frame: CGRect)], userDisplays: [CGRect]) {
        guard let bounds = displayBounds else { return }
        let current = Self.appWindows()
        let moved = windowsMovedOntoAgentDisplay(
            bounds,
            userDisplays: userDisplays,
            before: before.filter { parked[$0.key] == nil }.mapValues(\.frame),
            now: current.filter { before[$0.key]?.pid == $0.value.pid }.mapValues(\.frame)
        )
        let deadline = ProcessInfo.processInfo.systemUptime + 0.5
        for (windowID, origin) in moved {
            guard ProcessInfo.processInfo.systemUptime < deadline else { break }
            var windows: CFTypeRef?
            guard let pid = before[windowID]?.pid,
                  Self.windowFrame(windowID) == current[windowID]?.frame else { continue }
            let app = AXUIElementCreateApplication(pid)
            AXUIElementSetMessagingTimeout(app, 0.1)
            guard AXUIElementCopyAttributeValue(app, kAXWindowsAttribute as CFString, &windows) == .success,
                  let element = (windows as? [AXUIElement])?.first(where: { SkyLightSPI.shared.windowID(for: $0) == windowID })
            else { continue }
            // Do not undo a later user/app move while AX enumeration was pending.
            guard Self.windowFrame(windowID) == current[windowID]?.frame else { continue }
            AXUIElementSetMessagingTimeout(element, 0.1)
            try? setAXPosition(element, origin)
        }
    }

    /// Whether a window now on another Space would come back there on restore.
    func returnsToOwnSpace(windowID: CGWindowID, pid: pid_t) -> Bool {
        guard let space = Self.otherSpace(of: windowID) else { return true }
        lock.lock()
        defer { lock.unlock() }
        return canReturn(pid: pid, to: space, excluding: windowID)
    }

    private static func otherSpace(of windowID: CGWindowID) -> UInt64? {
        let spi = SkyLightSPI.shared
        guard let spaces = spi.spaces(forWindow: windowID), spaces.count == 1,
              spi.windowIsOnCurrentSpace(windowID) == false else { return nil }
        return spaces[0]
    }

    /// Assigning moves every window of the process: allowed only when its other
    /// shown windows, apart from parked ones, are already on `space`.
    private func canReturn(pid: pid_t, to space: UInt64, excluding windowID: CGWindowID) -> Bool {
        Self.appWindows().filter { $0.value.pid == pid && $0.key != windowID && parked[$0.key] == nil }.keys.allSatisfy {
            let spaces = SkyLightSPI.shared.spaces(forWindow: $0) ?? []
            return spaces.isEmpty || spaces == [space]
        }
    }

    private static func activeDisplays() -> [CGDirectDisplayID] {
        var count: UInt32 = 0
        guard CGGetActiveDisplayList(0, nil, &count) == .success, count > 0 else { return [] }
        var ids = [CGDirectDisplayID](repeating: 0, count: Int(count))
        guard CGGetActiveDisplayList(count, &ids, &count) == .success else { return [] }
        return Array(ids.prefix(Int(count)))
    }

    /// App windows and their frames, keyed by window ID, on every Space: macOS
    /// also moves a window on a Space the user is not looking at (behind a
    /// full-screen app) onto the agent display.
    private static func appWindows() -> [CGWindowID: (pid: pid_t, frame: CGRect)] {
        let infoList = CGWindowListCopyWindowInfo([.optionAll, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]] ?? []
        var windows: [CGWindowID: (pid: pid_t, frame: CGRect)] = [:]
        for info in infoList where (info[kCGWindowLayer as String] as? Int) == 0 {
            guard let number = info[kCGWindowNumber as String] as? NSNumber,
                  let pid = info[kCGWindowOwnerPID as String] as? pid_t,
                  let dictionary = info[kCGWindowBounds as String] as? NSDictionary,
                  let frame = CGRect(dictionaryRepresentation: dictionary), !frame.isEmpty,
                  frame.minX.isFinite, frame.minY.isFinite, frame.width.isFinite, frame.height.isFinite else { continue }
            windows[number.uint32Value] = (pid, frame)
        }
        return windows
    }

    private func destroyDisplayIfIdle() {
        if parked.isEmpty {
            destroyDisplay()
        }
    }

    private func destroyDisplay() {
        if let handle {
            ocu_virtual_display_destroy(handle)
        }
        handle = nil
        displayID = 0
        displaySpaceIDs = []
    }

    private func installExitHookIfNeeded() {
        guard !exitHookInstalled else { return }
        exitHookInstalled = true
        atexit {
            AgentDisplay.shared.restoreAll()
        }
    }

    // MARK: - AX helpers

    private func axPoint(_ element: AXUIElement, _ attribute: String) -> CGPoint? {
        var value: CFTypeRef?
        guard AXUIElementCopyAttributeValue(element, attribute as CFString, &value) == .success, let value else { return nil }
        var point = CGPoint.zero
        guard AXValueGetValue(value as! AXValue, .cgPoint, &point) else { return nil }
        return point
    }

    private func axSize(_ element: AXUIElement) -> CGSize? {
        var value: CFTypeRef?
        guard AXUIElementCopyAttributeValue(element, kAXSizeAttribute as CFString, &value) == .success, let value else { return nil }
        var size = CGSize.zero
        guard AXValueGetValue(value as! AXValue, .cgSize, &size) else { return nil }
        return size
    }

    private func setAXPosition(_ element: AXUIElement, _ point: CGPoint) throws {
        var mutable = point
        guard let value = AXValueCreate(.cgPoint, &mutable) else {
            throw ComputerUseError.message("could not encode the window position")
        }
        let result = AXUIElementSetAttributeValue(element, kAXPositionAttribute as CFString, value)
        guard result == .success else {
            throw ComputerUseError.stateUnavailable("window_placement could not move the window (AXError \(result.rawValue))")
        }
    }
}
