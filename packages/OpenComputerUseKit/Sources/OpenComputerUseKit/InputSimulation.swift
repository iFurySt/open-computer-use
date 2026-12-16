import AppKit
import ApplicationServices
import CoreGraphics
import Foundation

enum MouseButtonKind: String {
    case left
    case right
    case middle

    var cgButton: CGMouseButton {
        switch self {
        case .left:
            return .left
        case .right:
            return .right
        case .middle:
            return .center
        }
    }

    var downEvent: CGEventType {
        switch self {
        case .left:
            return .leftMouseDown
        case .right:
            return .rightMouseDown
        case .middle:
            return .otherMouseDown
        }
    }

    var upEvent: CGEventType {
        switch self {
        case .left:
            return .leftMouseUp
        case .right:
            return .rightMouseUp
        case .middle:
            return .otherMouseUp
        }
    }
}

enum InputSimulation {
    static let maxKeyboardUnicodeChunkLength = 64

    static func prepareAppForGlobalPointerInput(_ app: RunningAppDescriptor) throws {
        try SDKInputGuard.current?.check()
        if try raiseAppWindowViaAccessibility(pid: app.pid) {
            Thread.sleep(forTimeInterval: 0.12)
            return
        }

        try requireUsableComputerUseSession()
        _ = app.runningApplication.activate(options: [.activateAllWindows])
        Thread.sleep(forTimeInterval: 0.25)
    }

    static func clickGlobally(at point: CGPoint, button: MouseButtonKind, clickCount: Int) throws {
        guard let source = CGEventSource(stateID: .hidSystemState) else {
            throw ComputerUseError.message("Failed to create HID event source.")
        }

        for _ in 0..<max(clickCount, 1) {
            try postMouseEvent(type: .mouseMoved, source: source, point: point, button: button.cgButton, clickState: clickCount)
            let release = try mouseRelease(source: source, point: point, button: button, clickState: clickCount)
            try withPressedMouseButton(press: {
                try postMouseEvent(type: button.downEvent, source: source, point: point, button: button.cgButton, clickState: clickCount)
            }, release: { postPreparedRelease(release) }) {}
        }
    }

    static func clickTargeted(at point: CGPoint, button: MouseButtonKind, clickCount: Int, pid: pid_t) throws {
        guard let source = CGEventSource(stateID: .combinedSessionState) else {
            throw ComputerUseError.message("Failed to create app-post event source.")
        }

        for _ in 0..<max(clickCount, 1) {
            try postMouseEventToPid(type: .mouseMoved, source: source, point: point, button: button.cgButton, clickState: clickCount, pid: pid)
            let release = try mouseRelease(source: source, point: point, button: button, clickState: clickCount)
            try withPressedMouseButton(press: {
                try postMouseEventToPid(type: button.downEvent, source: source, point: point, button: button.cgButton, clickState: clickCount, pid: pid)
            }, release: { postPreparedRelease(release, pid: pid) }) {}
        }
    }

    static func clickWithSkyLight(
        at screenPoint: CGPoint,
        windowPoint: CGPoint,
        windowBounds: CGRect,
        windowID: CGWindowID,
        clickCount: Int,
        pid: pid_t
    ) throws {
        try SkyClickDispatcher.click(
            target: SkyClickTarget(
                screenPoint: screenPoint,
                windowPoint: windowPoint,
                windowBounds: windowBounds,
                windowID: windowID,
                pid: pid
            ),
            clickCount: clickCount
        )
    }

    static func typeTextWithSkyLight(_ text: String, windowID: CGWindowID, pid: pid_t, expectedFocus: AXUIElement? = nil) throws {
        try SkyKeyboardDispatcher.typeText(
            target: SkyKeyboardTarget(windowID: windowID, pid: pid),
            text: text, expectedFocus: expectedFocus
        )
    }

    static func pressKeyWithSkyLight(_ specification: String, windowID: CGWindowID, pid: pid_t) throws {
        try SkyKeyboardDispatcher.pressKey(
            target: SkyKeyboardTarget(windowID: windowID, pid: pid),
            key: specification
        )
    }

    static func scrollTargeted(at point: CGPoint, direction: String, pages: Double, pid: pid_t) throws {
        try requireUsableComputerUseSession()
        guard let event = CGEvent(scrollWheelEvent2Source: nil, units: .line, wheelCount: 2, wheel1: wheel1(direction: direction, pages: pages), wheel2: wheel2(direction: direction, pages: pages), wheel3: 0) else {
            throw ComputerUseError.message("Failed to create scroll event.")
        }

        event.location = point
        event.postToPid(pid)
        Thread.sleep(forTimeInterval: 0.1)
    }

    static func scrollGlobally(at point: CGPoint, direction: String, pages: Double) throws {
        try requireUsableComputerUseSession()
        guard let event = CGEvent(scrollWheelEvent2Source: nil, units: .line, wheelCount: 2, wheel1: wheel1(direction: direction, pages: pages), wheel2: wheel2(direction: direction, pages: pages), wheel3: 0) else {
            throw ComputerUseError.message("Failed to create scroll event.")
        }

        event.location = point
        event.post(tap: .cghidEventTap)
        Thread.sleep(forTimeInterval: 0.1)
    }

    // The release is allocated before pressing and is only posted after our own
    // press succeeds. Cleanup must not require a still-valid action lease.
    static func withPressedMouseButton(press: () throws -> Void, release: () -> Void, body: () throws -> Void) throws {
        try press()
        defer { release() }
        try body()
    }

    private static func mouseRelease(source: CGEventSource?, point: CGPoint, button: MouseButtonKind, clickState: Int, eventNumber: Int64? = nil) throws -> CGEvent {
        guard let event = CGEvent(mouseEventSource: source, mouseType: button.upEvent, mouseCursorPosition: point, mouseButton: button.cgButton) else {
            throw ComputerUseError.message("Failed to prepare mouse release before pressing.")
        }
        event.setIntegerValueField(.mouseEventClickState, value: Int64(clickState))
        applyDragMotionFields(to: event, delta: nil, eventNumber: eventNumber)
        return event
    }

    private static func postPreparedRelease(_ event: CGEvent, pid: pid_t? = nil) {
        // Creation preceded the press; delivery must carry the current time.
        event.timestamp = DispatchTime.now().uptimeNanoseconds
        if let pid { event.postToPid(pid) } else { event.post(tap: .cghidEventTap) }
        Thread.sleep(forTimeInterval: 0.03)
    }

    static func dragTargeted(from start: CGPoint, to end: CGPoint, pid: pid_t) throws {
        guard let source = CGEventSource(stateID: .combinedSessionState) else {
            throw ComputerUseError.message("Failed to create targeted event source.")
        }
        let release = try mouseRelease(source: source, point: start, button: .left, clickState: 1)
        try postMouseEventToPid(type: .mouseMoved, source: source, point: start, button: .left, clickState: 1, pid: pid)
        try withPressedMouseButton(press: {
            try postMouseEventToPid(type: .leftMouseDown, source: source, point: start, button: .left, clickState: 1, pid: pid)
        }, release: { postPreparedRelease(release, pid: pid) }) {
            for step in 1...10 {
                let progress = CGFloat(step) / 10
                let point = CGPoint(x: start.x + ((end.x - start.x) * progress), y: start.y + ((end.y - start.y) * progress))
                try postMouseEventToPid(type: .leftMouseDragged, source: source, point: point, button: .left, clickState: 1, pid: pid)
                release.location = point
            }
        }
    }

    static func dragGlobally(from start: CGPoint, to end: CGPoint) throws {
        let gesture = dragGestureEventNumber()
        let release = try mouseRelease(source: nil, point: start, button: .left, clickState: 1, eventNumber: gesture)
        try postMouseEvent(type: .mouseMoved, source: nil, point: start, button: .left, clickState: 1)
        try withPressedMouseButton(press: {
            try postMouseEvent(type: .leftMouseDown, source: nil, point: start, button: .left, clickState: 1, eventNumber: gesture)
        }, release: { postPreparedRelease(release) }) {
            Thread.sleep(forTimeInterval: 0.05)
            var previous = start
            let steps = dragStepCount(from: start, to: end)
            for step in 1...steps {
                let progress = CGFloat(step) / CGFloat(steps)
                let point = CGPoint(x: start.x + ((end.x - start.x) * progress), y: start.y + ((end.y - start.y) * progress))
                let delta = CGSize(width: point.x - previous.x, height: point.y - previous.y)
                try postMouseEvent(type: .leftMouseDragged, source: nil, point: point, button: .left, clickState: 1, delta: delta, eventNumber: gesture)
                previous = point
                release.location = point
            }
        }
    }

    static func typeText(_ text: String, pid: pid_t, expectedFocus: AXUIElement? = nil) throws {
        for chunk in keyboardUnicodeChunks(for: text, maxUTF16Units: 1) {
            try requireUsableComputerUseSession()
            if let expectedFocus {
                let actual = ComputerUseService.focusedElement(pid: pid)
                try SDKInputGuard.current?.check()
                guard let actual, CFEqual(expectedFocus, actual) else {
                    throw SDKDomainError("STALE_SNAPSHOT", "Text focus changed during input", effect: "possible")
                }
            }
            if chunk == [10] || chunk == [13] || chunk == [13, 10] {
                try pressKey("Return", pid: pid)
                continue
            }
            var mutableChunk = chunk
            guard let down = CGEvent(keyboardEventSource: nil, virtualKey: 0, keyDown: true),
                  let up = CGEvent(keyboardEventSource: nil, virtualKey: 0, keyDown: false) else {
                throw ComputerUseError.message("Failed to create keyboard event.")
            }

            mutableChunk.withUnsafeMutableBufferPointer { buffer in
                guard let baseAddress = buffer.baseAddress else {
                    return
                }

                down.keyboardSetUnicodeString(stringLength: buffer.count, unicodeString: baseAddress)
                up.keyboardSetUnicodeString(stringLength: buffer.count, unicodeString: baseAddress)
            }
            down.postToPid(pid)
            up.postToPid(pid)
            if InputTiming.typeChunkDelay > 0 {
                Thread.sleep(forTimeInterval: InputTiming.typeChunkDelay)
            }
        }
    }

    static func keyboardUnicodeChunks(for text: String, maxUTF16Units: Int = maxKeyboardUnicodeChunkLength) -> [[UniChar]] {
        precondition(maxUTF16Units > 0, "maxUTF16Units must be positive")

        var chunks: [[UniChar]] = []
        var current: [UniChar] = []

        for character in text {
            let units = Array(String(character).utf16)
            if !current.isEmpty, current.count + units.count > maxUTF16Units {
                chunks.append(current)
                current.removeAll(keepingCapacity: true)
            }

            current.append(contentsOf: units)
        }

        if !current.isEmpty {
            chunks.append(current)
        }

        return chunks
    }

    static func pressKey(_ specification: String, pid: pid_t) throws {
        try postKey(KeyPressParser.parse(specification)) { $0.postToPid(pid) }
        if InputTiming.pressKeySettle > 0 {
            Thread.sleep(forTimeInterval: InputTiming.pressKeySettle)
        }
    }

    static func postKey(_ parsed: ParsedKeyPress, validate: () throws -> Void = { try requireUsableComputerUseSession() },
                        post: (CGEvent) -> Void) throws {
        var activeFlags: CGEventFlags = []
        var releases: [CGEvent] = []
        defer {
            for release in releases.reversed() {
                release.timestamp = DispatchTime.now().uptimeNanoseconds
                post(release)
            }
        }

        func press(_ code: CGKeyCode, adding flag: CGEventFlags = []) throws {
            guard let down = CGEvent(keyboardEventSource: nil, virtualKey: code, keyDown: true),
                  let up = CGEvent(keyboardEventSource: nil, virtualKey: code, keyDown: false) else {
                throw ComputerUseError.message("Failed to create key event pair.")
            }
            // Modifier events are flagsChanged. Release restores the flags before this press.
            up.flags = activeFlags
            activeFlags.formUnion(flag)
            down.flags = activeFlags
            try validate()
            post(down)
            releases.append(up)
        }

        for modifier in parsed.modifiers {
            try press(modifier.keyCode, adding: modifier.flag)
        }
        try press(parsed.keyCode)
    }

    private static func postMouseEvent(type: CGEventType, source: CGEventSource?, point: CGPoint, button: CGMouseButton, clickState: Int, delta: CGSize? = nil, eventNumber: Int64? = nil) throws {
        try requireUsableComputerUseSession()
        guard let event = CGEvent(mouseEventSource: source, mouseType: type, mouseCursorPosition: point, mouseButton: button) else {
            throw ComputerUseError.message("Failed to create mouse event \(type.rawValue).")
        }

        event.setIntegerValueField(.mouseEventClickState, value: Int64(clickState))
        applyDragMotionFields(to: event, delta: delta, eventNumber: eventNumber)
        event.post(tap: .cghidEventTap)
        Thread.sleep(forTimeInterval: 0.03)
    }

    /// A synthetic macOS drag registers only when each dragged event carries the
    /// per-step movement delta: macOS reads kCGMouseEventDeltaX/Y (both the integer
    /// and double fields), not the absolute position, to decide the pointer moved.
    /// Applied only to drag events (delta != nil); clicks are unchanged.
    private static func applyDragMotionFields(to event: CGEvent, delta: CGSize?, eventNumber: Int64? = nil) {
        if eventNumber != nil || delta != nil {
            event.flags = []
        }
        if let eventNumber {
            event.setIntegerValueField(.mouseEventNumber, value: eventNumber)
        }
        guard let delta else { return }
        let dx = Int64(delta.width.rounded())
        let dy = Int64(delta.height.rounded())
        event.setIntegerValueField(.mouseEventDeltaX, value: dx)
        event.setIntegerValueField(.mouseEventDeltaY, value: dy)
        event.setDoubleValueField(.mouseEventDeltaX, value: Double(dx))
        event.setDoubleValueField(.mouseEventDeltaY, value: Double(dy))
    }

    /// Whether synthetic drag events need a matching gesture event number. Older
    /// macOS ignores it; recent releases require it (codex#43047 reports 26/27).
    static func needsDragEventNumber(majorVersion: Int) -> Bool { majorVersion >= 26 }

    /// A gesture identity shared by the down/dragged/up sequence, seeded above the
    /// system's last event number so recent macOS treats the sequence as one drag.
    private static func dragGestureEventNumber() -> Int64? {
        guard needsDragEventNumber(majorVersion: ProcessInfo.processInfo.operatingSystemVersion.majorVersion) else { return nil }
        let hid = CGEventSourceStateID.hidSystemState
        let base = Int64(CGEventSource.counterForEventType(hid, eventType: .leftMouseDown))
            + Int64(CGEventSource.counterForEventType(hid, eventType: .rightMouseDown))
            + Int64(CGEventSource.counterForEventType(hid, eventType: .otherMouseDown))
        return base + 1
    }

    /// Coarse interpolation makes large per-event jumps that macOS drag recognition
    /// can miss, so scale step count with distance (~4px/step) within a sane range.
    static func dragStepCount(from start: CGPoint, to end: CGPoint) -> Int {
        let distance = hypot(end.x - start.x, end.y - start.y)
        return min(max(Int((distance / 4).rounded(.up)), 10), 60)
    }

    private static func postMouseEventToPid(type: CGEventType, source: CGEventSource, point: CGPoint, button: CGMouseButton, clickState: Int, pid: pid_t) throws {
        try requireUsableComputerUseSession()
        guard let event = CGEvent(mouseEventSource: source, mouseType: type, mouseCursorPosition: point, mouseButton: button) else {
            throw ComputerUseError.message("Failed to create mouse event \(type.rawValue).")
        }

        event.setIntegerValueField(.mouseEventClickState, value: Int64(clickState))
        event.postToPid(pid)
        Thread.sleep(forTimeInterval: 0.03)
    }

    private static func raiseAppWindowViaAccessibility(pid: pid_t) throws -> Bool {
        let appElement = AXUIElementCreateApplication(pid)
        guard let window = preferredWindow(for: appElement) else {
            return false
        }

        if try performAction(named: kAXRaiseAction as String, on: window) {
            return true
        }

        if try setBoolAttribute(named: kAXMainAttribute as String, on: window) {
            return true
        }

        if try setBoolAttribute(named: kAXFocusedAttribute as String, on: window) {
            return true
        }

        return false
    }

    private static func preferredWindow(for appElement: AXUIElement) -> AXUIElement? {
        copyElement(appElement, attribute: kAXFocusedWindowAttribute)
            ?? copyArray(appElement, attribute: kAXWindowsAttribute)?.first
    }

    private static func performAction(named action: String, on element: AXUIElement) throws -> Bool {
        guard availableActions(for: element).contains(where: { $0.caseInsensitiveCompare(action) == .orderedSame }) else {
            return false
        }

        try requireUsableComputerUseSession()
        return AXUIElementPerformAction(element, action as CFString) == .success
    }

    private static func setBoolAttribute(named attribute: String, on element: AXUIElement) throws -> Bool {
        guard isSettable(element: element, attribute: attribute) else {
            return false
        }

        try requireUsableComputerUseSession()
        return AXUIElementSetAttributeValue(element, attribute as CFString, kCFBooleanTrue) == .success
    }

    private static func isSettable(element: AXUIElement, attribute: String) -> Bool {
        var settable: DarwinBoolean = false
        let result = AXUIElementIsAttributeSettable(element, attribute as CFString, &settable)
        return result == .success && settable.boolValue
    }

    private static func availableActions(for element: AXUIElement) -> [String] {
        var actions: CFArray?
        let result = AXUIElementCopyActionNames(element, &actions)
        guard result == .success, let actions else {
            return []
        }

        return actions as? [String] ?? []
    }

    private static func copyElement(_ element: AXUIElement, attribute: String) -> AXUIElement? {
        var value: CFTypeRef?
        let result = AXUIElementCopyAttributeValue(element, attribute as CFString, &value)
        guard result == .success, let value else {
            return nil
        }

        return (value as! AXUIElement)
    }

    private static func copyArray(_ element: AXUIElement, attribute: String) -> [AXUIElement]? {
        var value: CFTypeRef?
        let result = AXUIElementCopyAttributeValue(element, attribute as CFString, &value)
        guard result == .success, let value else {
            return nil
        }

        return value as? [AXUIElement]
    }

    private static func wheel1(direction: String, pages: Double) -> Int32 {
        switch direction {
        case "up":
            return scrollWheelDelta(for: pages)
        case "down":
            return -scrollWheelDelta(for: pages)
        default:
            return 0
        }
    }

    private static func wheel2(direction: String, pages: Double) -> Int32 {
        switch direction {
        case "left":
            return scrollWheelDelta(for: pages)
        case "right":
            return -scrollWheelDelta(for: pages)
        default:
            return 0
        }
    }

    private static func scrollWheelDelta(for pages: Double) -> Int32 {
        let rawValue = (12.0 * pages).rounded(.toNearestOrAwayFromZero)
        let clamped = min(Double(Int32.max), max(1, rawValue))
        return Int32(clamped)
    }
}
