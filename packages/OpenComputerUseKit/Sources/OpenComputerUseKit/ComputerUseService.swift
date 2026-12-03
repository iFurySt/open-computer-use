import AppKit
import ApplicationServices
import Foundation
import ImageIO

struct VisualCursorTarget: Equatable {
    let point: CGPoint
    let window: CursorTargetWindow?
    /// The same point expressed relative to the window frame the snapshot
    /// reported. The overlay keeps it so a window that moves before or during
    /// the action can be re-derived instead of drawing on the display the
    /// window just left.
    var anchor: CursorRestingAnchor? = nil
}

public enum ClickMethod: String, CaseIterable, Sendable {
    case auto
    case accessibility
    case appPost = "app_post"
    case skyClick = "sky_click"
    case global
}

func clickActionSnapshotRecoveryPolicy(for method: ClickMethod) -> SnapshotRecoveryPolicy {
    method == .skyClick ? .readOnly : .allowActivation
}

func parseClickMethod(_ rawValue: String?) throws -> ClickMethod {
    let normalized = rawValue?
        .trimmingCharacters(in: .whitespacesAndNewlines)
        .lowercased() ?? ClickMethod.auto.rawValue

    guard let method = ClickMethod(rawValue: normalized) else {
        let expected = ClickMethod.allCases.map(\.rawValue).joined(separator: ", ")
        throw ComputerUseError.message(
            "Invalid click_method '\(rawValue ?? "")'. Expected one of: \(expected)"
        )
    }

    return method
}

func validateClickMethod(
    _ method: ClickMethod,
    hasElementIndex: Bool,
    environment: [String: String]
) throws {
    if method == .accessibility, !hasElementIndex {
        throw ComputerUseError.message("click_method 'accessibility' requires element_index")
    }

    if method == .global, !globalPointerFallbacksEnabled(environment: environment) {
        throw ComputerUseError.message(
            "click_method 'global' requires OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1 because it may move the system pointer and change foreground focus"
        )
    }
}

public enum KeyMethod: String, CaseIterable, Sendable {
    case auto
    case skyKey = "sky_key"
}

func keyActionSnapshotRecoveryPolicy(for method: KeyMethod) -> SnapshotRecoveryPolicy {
    method == .skyKey ? .readOnly : .allowActivation
}

func parseKeyMethod(_ rawValue: String?) throws -> KeyMethod {
    let normalized = rawValue?
        .trimmingCharacters(in: .whitespacesAndNewlines)
        .lowercased() ?? KeyMethod.auto.rawValue

    guard let method = KeyMethod(rawValue: normalized) else {
        let expected = KeyMethod.allCases.map(\.rawValue).joined(separator: ", ")
        throw ComputerUseError.message(
            "Invalid key_method '\(rawValue ?? "")'. Expected one of: \(expected)"
        )
    }

    return method
}

func validateSkyClickArguments(
    method: ClickMethod,
    mouseButton: String,
    clickCount: Int
) throws {
    guard method == .skyClick else {
        return
    }

    guard mouseButton.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() == MouseButtonKind.left.rawValue else {
        throw ComputerUseError.message(
            "click_method 'sky_click' only supports mouse_button 'left'"
        )
    }

    guard (1...2).contains(clickCount) else {
        throw ComputerUseError.message(
            "click_method 'sky_click' supports click_count 1 or 2"
        )
    }
}

struct VisualCursorScreenMapping: Equatable {
    let screenStateFrame: CGRect
    let appKitFrame: CGRect
}

func currentVisualCursorScreenMappings() -> [VisualCursorScreenMapping] {
    NSScreen.screens.compactMap { screen in
        guard let screenNumber = screen.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? NSNumber else {
            return nil
        }

        return VisualCursorScreenMapping(
            screenStateFrame: CGDisplayBounds(CGDirectDisplayID(screenNumber.uint32Value)),
            appKitFrame: screen.frame
        )
    }
}

func screenStatePointToAppKitGlobalPoint(
    fromScreenStatePoint point: CGPoint,
    screenMappings: [VisualCursorScreenMapping] = currentVisualCursorScreenMappings()
) -> CGPoint {
    guard let mapping = screenMappings.first(where: { $0.screenStateFrame.contains(point) }) else {
        return point
    }

    let localX = point.x - mapping.screenStateFrame.minX
    let localY = point.y - mapping.screenStateFrame.minY

    return CGPoint(
        x: mapping.appKitFrame.minX + localX,
        y: mapping.appKitFrame.maxY - localY
    )
}

func visualCursorAppKitPoint(
    fromScreenStatePoint point: CGPoint,
    screenMappings: [VisualCursorScreenMapping] = currentVisualCursorScreenMappings()
) -> CGPoint {
    screenStatePointToAppKitGlobalPoint(
        fromScreenStatePoint: point,
        screenMappings: screenMappings
    )
}

func inputEventPoint(
    fromScreenStatePoint point: CGPoint,
    screenMappings: [VisualCursorScreenMapping] = currentVisualCursorScreenMappings()
) -> CGPoint {
    point
}

/// Anchor for a cursor target built from a window-local point.
///
/// The click paths derive their point from the snapshot, so they carry the
/// window frame that point belongs to; the overlay needs both to follow the
/// window if it moves before or during the action.
func makeCursorWindowAnchor(snapshot: AppSnapshot, windowLocalPoint: CGPoint) -> CursorRestingAnchor? {
    guard let windowID = snapshot.targetWindowID, let windowBounds = snapshot.windowBounds else {
        return nil
    }

    // Registering here keeps the live-frame source next to the anchor that
    // depends on it: the window list can lag a move by about a second, so the
    // accessibility element is what makes the re-derivation immediate. It goes
    // through the cursor queue so an earlier queued action that clears tracking
    // cannot drop it.
    nonisolated(unsafe) let element = snapshot.windowElement
    VisualCursorSupport.performOnMain {
        CursorWindowFrameTracker.register(windowID: windowID, element: element)
    }

    return CursorRestingAnchor(
        windowID: windowID,
        layer: snapshot.targetWindowLayer ?? 0,
        windowLocalPoint: windowLocalPoint,
        windowBounds: windowBounds
    )
}

func makeVisualCursorTarget(
    at point: CGPoint,
    targetWindowID: CGWindowID?,
    targetWindowLayer: Int?,
    screenMappings: [VisualCursorScreenMapping] = currentVisualCursorScreenMappings(),
    anchor: CursorRestingAnchor? = nil
) -> VisualCursorTarget {
    VisualCursorTarget(
        point: screenStatePointToAppKitGlobalPoint(
            fromScreenStatePoint: point,
            screenMappings: screenMappings
        ),
        window: targetWindowID.map { CursorTargetWindow(windowID: $0, layer: targetWindowLayer ?? 0) },
        anchor: anchor
    )
}

func makeVisualCursorTarget(
    localFrame: CGRect?,
    windowBounds: CGRect?,
    targetWindowID: CGWindowID?,
    targetWindowLayer: Int?,
    screenMappings: [VisualCursorScreenMapping] = currentVisualCursorScreenMappings()
) -> VisualCursorTarget? {
    guard let localFrame, let windowBounds else {
        return nil
    }

    let point = CGPoint(
        x: windowBounds.minX + localFrame.midX,
        y: windowBounds.minY + localFrame.midY
    )
    return makeVisualCursorTarget(
        at: point,
        targetWindowID: targetWindowID,
        targetWindowLayer: targetWindowLayer,
        screenMappings: screenMappings,
        anchor: targetWindowID.map { windowID in
            CursorRestingAnchor(
                windowID: windowID,
                layer: targetWindowLayer ?? 0,
                windowLocalPoint: CGPoint(x: localFrame.midX, y: localFrame.midY),
                windowBounds: windowBounds
            )
        }
    )
}

func inputFallbackDebugEnabled(environment: [String: String]) -> Bool {
    guard let rawValue = environment["OPEN_COMPUTER_USE_DEBUG_INPUT_FALLBACKS"]?
        .trimmingCharacters(in: .whitespacesAndNewlines)
        .lowercased()
    else {
        return false
    }

    return ["1", "true", "yes", "on"].contains(rawValue)
}

func globalPointerFallbacksEnabled(environment: [String: String]) -> Bool {
    guard let rawValue = environment["OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS"]?
        .trimmingCharacters(in: .whitespacesAndNewlines)
        .lowercased()
    else {
        return false
    }

    return ["1", "true", "yes", "on"].contains(rawValue)
}

/// Whether an action's result reads the window back (settle, then a full snapshot).
/// A program driving the tools (the `js` REPL adapter) reads state explicitly and
/// sets `OPEN_COMPUTER_USE_ACTION_READ_BACK=0`, so its actions return a short status.
func actionReadBackEnabled(environment: [String: String]) -> Bool {
    guard let rawValue = environment["OPEN_COMPUTER_USE_ACTION_READ_BACK"]?
        .trimmingCharacters(in: .whitespacesAndNewlines)
        .lowercased()
    else {
        return true
    }

    return !["0", "false", "no", "off"].contains(rawValue)
}

/// How a `drag` is delivered. `drag` has no method argument; the path is decided
/// by the same process-level gate that authorizes `click_method=global`.
enum DragDeliveryPath: String, CaseIterable {
    /// `CGEvent.postToPid`: never moves the system pointer, but the events do not
    /// pass through the window server, so window-server drag sessions (window
    /// moves, text selection, Finder drag-and-drop) are not driven.
    case appPost = "app_post"
    /// `.cghidEventTap`: drives window-server drag sessions and may move the
    /// real pointer or change foreground focus.
    case global
}

func dragDeliveryPath(environment: [String: String]) -> DragDeliveryPath {
    globalPointerFallbacksEnabled(environment: environment) ? .global : .appPost
}

func dragDeliveryNote(for path: DragDeliveryPath) -> String {
    switch path {
    case .appPost:
        return "Drag delivered via app_post: mouse events were posted directly to the target process and the system pointer did not move. This path cannot drive window-server drag sessions such as window moves, text selection, or Finder drag-and-drop. If the drag had no effect, set OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1 in the server process environment to use the global pointer path, which may move the real pointer and change foreground focus."
    case .global:
        return "Drag delivered via global pointer path: OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS is enabled, so the real pointer may have moved and foreground focus may have changed."
    }
}

/// Inserts the delivery note after the snapshot text and before any screenshot,
/// so `primaryText` remains the snapshot for existing consumers.
func appendingDragDeliveryNote(to result: ToolCallResult, path: DragDeliveryPath) -> ToolCallResult {
    var content = result.content
    let insertIndex = content.firstIndex { $0.dictionary["type"] as? String == "image" } ?? content.endIndex
    content.insert(.text(dragDeliveryNote(for: path)), at: insertIndex)
    return ToolCallResult(content: content, isError: result.isError)
}

/// 与 `appendingDragDeliveryNote` 同样的插入位置：快照文本之后、截图之前，`primaryText` 仍是快照。
func appendingResultNote(_ note: String, to result: ToolCallResult) -> ToolCallResult {
    var content = result.content
    let insertIndex = content.firstIndex { $0.dictionary["type"] as? String == "image" } ?? content.endIndex
    content.insert(.text(note), at: insertIndex)
    return ToolCallResult(content: content, isError: result.isError)
}

let clickFocusDeliveredUnverifiedNote = "Click delivered a focus request to the text field, but the app did not "
    + "confirm the focus within 300 ms. Run get_app_state before typing."
let clickRowSelectionDeliveredUnverifiedNote = "Click delivered a row selection, but the app did not confirm it "
    + "within 400 ms. Run get_app_state to verify the selection."

/// 一次 AX 写入 / 动作的结论：核实到效果、发出去但没核实到、或者可以证明没生效。
enum AccessibilityWriteOutcome: Equatable {
    case verified
    case delivered
    case notApplied
}

enum AccessibilityWriteDelivery: Equatable {
    case delivered
    case notApplied
}

/// 只有这些错误码能证明写入 / 动作没有生效。`.failure` 与 `.cannotComplete`（-25205）不算：
/// AppKit 对已经执行的 AXConfirm / AXScrollDownByPage 也会答 -25205，Notes 创建备忘录时同样如此。
func accessibilityWriteProvesNothingApplied(_ error: AXError) -> Bool {
    switch error {
    case .attributeUnsupported, .actionUnsupported, .illegalArgument, .noValue, .notImplemented, .invalidUIElement:
        return true
    default:
        return false
    }
}

/// 行里的 checkbox / 展开三角 / 按钮有自己的 AXPress，点它们是要按下去，不是选行。
/// 只有目标就是行 / 单元格本身，或目标没有 AXPress（静态文本、图片）时，点击才等于选中所在行。
func clickShouldSelectContainingRow(role: String?, actions: [String]) -> Bool {
    if role == kAXRowRole as String || role == kAXCellRole as String {
        return true
    }
    return !actions.contains { $0.caseInsensitiveCompare(kAXPressAction as String) == .orderedSame }
}

func selectTextErrorMessage(_ error: TextSelectionResolverError, elementIndex: String) -> String {
    switch error {
    case .emptyText:
        return "select_text requires non-empty text"
    case .notFound:
        return "select_text could not find the requested text in element \(elementIndex); pass text exactly as it appears in the accessibility tree"
    case .ambiguous(let occurrenceCount):
        return "select_text found \(occurrenceCount) matches in element \(elementIndex); provide prefix or suffix to disambiguate the target"
    }
}

func selectTextUnreadableValueErrorMessage(elementIndex: String) -> String {
    return "element \(elementIndex) has no readable accessibility text value, so select_text cannot locate the requested text"
}

/// Inserts a verification note after the snapshot text and before any screenshot, matching
/// `appendingDragDeliveryNote` so `primaryText` stays the snapshot for existing consumers.
func screenshotPixelScale(
    screenshotPixelSize: CGSize?,
    windowBounds: CGRect?
) -> CGSize {
    guard
        let screenshotPixelSize,
        let windowBounds,
        windowBounds.width > 0,
        windowBounds.height > 0,
        screenshotPixelSize.width > 0,
        screenshotPixelSize.height > 0
    else {
        return CGSize(width: 1, height: 1)
    }

    return CGSize(
        width: screenshotPixelSize.width / windowBounds.width,
        height: screenshotPixelSize.height / windowBounds.height
    )
}

func screenshotPixelToWindowPoint(
    _ point: CGPoint,
    screenshotPixelSize: CGSize?,
    windowBounds: CGRect?
) -> CGPoint {
    let scale = screenshotPixelScale(
        screenshotPixelSize: screenshotPixelSize,
        windowBounds: windowBounds
    )
    return CGPoint(
        x: point.x / scale.width,
        y: point.y / scale.height
    )
}

/// AX ranges use UTF-16. Reject unavailable, out-of-bounds or split-surrogate ranges.
func typedTextReplacement(value: String, selection: CFRange, text: String) -> (value: String, caret: Int)? {
    let units = Array(value.utf16)
    guard selection.location >= 0, selection.location <= units.count,
          selection.length >= 0, selection.length <= units.count - selection.location
    else { return nil }
    let end = selection.location + selection.length
    func splitsSurrogate(_ offset: Int) -> Bool {
        offset > 0 && offset < units.count
            && (0xD800...0xDBFF).contains(units[offset - 1]) && (0xDC00...0xDFFF).contains(units[offset])
    }
    guard !splitsSurrogate(selection.location), !splitsSurrogate(end) else { return nil }
    let range = NSRange(location: selection.location, length: selection.length)
    return ((value as NSString).replacingCharacters(in: range, with: text), selection.location + text.utf16.count)
}

let nonSettableSetValueErrorMessage = "Cannot set a value for an element that is not settable"

func setValueAttributeIsSettable(result: AXError, settable: Bool, attribute: String) throws -> Bool {
    guard result == .success else {
        throw ComputerUseError.message("AXUIElementIsAttributeSettable(\(attribute)) failed with \(result.rawValue)")
    }

    return settable
}

func invalidSecondaryActionErrorMessage(action: String, elementIndex: Int) -> String {
    "\(action) is not a valid secondary action for \(elementIndex)"
}

func localClickActionPoints(frame: CGRect, isSyntheticText: Bool) -> [CGPoint] {
    let center = CGPoint(x: frame.midX, y: frame.midY)
    let leading = CGPoint(
        x: frame.minX + min(max(frame.width * 0.3, 20), max(frame.width - 4, 20)),
        y: frame.midY
    )

    if isSyntheticText {
        return [leading]
    }

    if abs(leading.x - center.x) < 1 {
        return [center]
    }

    return [center, leading]
}

func isLikelySyntheticSideActionCandidate(
    parentFrame: CGRect?,
    candidateFrame: CGRect?,
    hasPrimaryAction: Bool,
    labels: [String]
) -> Bool {
    let hasSideActionLabel = labels.contains { label in
        let normalized = label.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !normalized.isEmpty else {
            return false
        }

        if normalized == "完成" || normalized == "done" || normalized == "complete" || normalized == "archive" {
            return true
        }

        if normalized.count <= 24 {
            if normalized.contains("完成") {
                return true
            }

            if normalized.contains("mark") && (normalized.contains("done") || normalized.contains("complete")) {
                return true
            }
        }

        return false
    }

    guard let parentFrame, let candidateFrame else {
        return false
    }

    let trailingBandWidth = min(max(parentFrame.width * 0.22, 56), 140)
    let isTrailing = candidateFrame.midX >= parentFrame.maxX - trailingBandWidth
    let compactWidth = candidateFrame.width <= max(88, parentFrame.width * 0.18)
    let compactHeight = candidateFrame.height <= max(44, parentFrame.height * 1.2)
    let isCompact = compactWidth && compactHeight

    if hasSideActionLabel && hasPrimaryAction && isCompact {
        return true
    }

    return isTrailing && isCompact && (hasPrimaryAction || hasSideActionLabel)
}

func shouldScanDescendantsOfHitRecord(originalFrame: CGRect?, hitFrame: CGRect?) -> Bool {
    guard let originalFrame, let hitFrame else {
        return true
    }

    let originalArea = max(originalFrame.width * originalFrame.height, 1)
    let hitArea = hitFrame.width * hitFrame.height
    if hitArea > max(originalArea * 12, 20_000) {
        return false
    }

    if hitFrame.height > max(originalFrame.height * 4, 96),
       hitFrame.width > max(originalFrame.width * 2, 240)
    {
        return false
    }

    return true
}

/// A descendant found by scanning below a click target may be pressed only where the click was aimed:
/// for a coordinate click its frame must contain the click point, for an element click it must overlap
/// the element's click frame. Without this, a coordinate click on a blank spot, whose best record is
/// the window, pressed the window's smallest button wherever it was, such as its close button.
func isDescendantClickCandidateAtTarget(candidateFrame: CGRect?, clickPoint: CGPoint?, targetFrame: CGRect?) -> Bool {
    guard let candidateFrame, !candidateFrame.isEmpty, !candidateFrame.isInfinite,
          candidateFrame.minX.isFinite, candidateFrame.minY.isFinite,
          candidateFrame.width.isFinite, candidateFrame.height.isFinite else {
        return false
    }

    if let clickPoint {
        return candidateFrame.contains(clickPoint)
    }

    return targetFrame.map(candidateFrame.intersects) ?? false
}

func isLikelyContainingRowActionFrame(
    targetFrame: CGRect,
    candidateFrame: CGRect?,
    hasPrimaryAction: Bool
) -> Bool {
    let targetCenter = CGPoint(x: targetFrame.midX, y: targetFrame.midY)
    guard
        hasPrimaryAction,
        let candidateFrame,
        candidateFrame.insetBy(dx: -2, dy: -2).contains(targetCenter),
        candidateFrame.width >= targetFrame.width,
        candidateFrame.height >= targetFrame.height,
        candidateFrame.height <= max(targetFrame.height + 32, targetFrame.height * 2)
    else {
        return false
    }

    return true
}

/// Whether a click-chain AX action ran: true when it did, false when the answer proves the app ran nothing, so the
/// chain may try its next way. Any other answer can come after the app acted: an app busy past the AX timeout answers
/// cannotComplete while the action runs, and AppKit answers AXConfirm on a table cell with attributeUnsupported after
/// it started editing. Those throw, so one click never lands a second time through another way.
func clickActionRan(_ result: AXError, action: String) throws -> Bool {
    switch result {
    case .success:
        return true
    case .attributeUnsupported where action.caseInsensitiveCompare("AXOpen") == .orderedSame:
        return true
    case .actionUnsupported, .illegalArgument, .notImplemented, .invalidUIElement:
        return false
    case .failure, .cannotComplete, .attributeUnsupported, .noValue:
        throw ComputerUseError.message(clickMayHaveActedMessage(what: action, result: result))
    default:
        throw ComputerUseError.message("AXUIElementPerformAction(\(action)) failed with \(result.rawValue)")
    }
}

/// The same for an attribute the click chain writes: a write the attribute refused never applied.
func clickAttributeWasSet(_ result: AXError, attribute: String) throws -> Bool {
    switch result {
    case .success:
        return true
    case _ where accessibilityWriteProvesNothingApplied(result):
        return false
    case .failure, .cannotComplete:
        throw ComputerUseError.message(clickMayHaveActedMessage(what: "setting \(attribute)", result: result))
    default:
        throw ComputerUseError.message("AXUIElementSetAttributeValue(\(attribute)) failed with \(result.rawValue)")
    }
}

func clickMayHaveActedMessage(what: String, result: AXError) -> String {
    let answer = result == .cannotComplete ? "the app did not answer in time" : "the app answered AXError \(result.rawValue)"
    return "click: \(what) went out and \(answer); it may have acted, so no other click method was tried. Read the app state before retrying; a repeat could act twice."
}

// Shared by production dispatch and sequence tests: a partially delivered multi-click
// must never return "unhandled" and restart through another delivery method.
func performClickActionSequence(action: String, repeatCount: Int,
                                send: () throws -> AXError,
                                pause: () -> Void = { Thread.sleep(forTimeInterval: 0.05) }) throws -> Bool {
    let attempts = max(repeatCount, 1)
    for index in 0..<attempts {
        let result = try send()
        guard try clickActionRan(result, action: action) else {
            guard index == 0 else {
                throw ComputerUseError.message("click: \(action) \(index + 1) of \(attempts) was refused after \(index) went out; no other click method was tried. Read the app state before retrying.")
            }
            return false
        }
        // AXOpen answered attributeUnsupported and opened: never open it again.
        if result != .success { return true }
        if index < attempts - 1 {
            pause()
        }
    }

    return true
}

/// The refusal for an element-index press on a control that says it is disabled, or nil to go ahead. AppKit answers
/// AXPress on a disabled NSButton with success and runs nothing, so without this the click reads as delivered. A
/// menu item is let through: a closed menu reports its items as they were when it last opened, and the app decides.
func disabledControlRefusal(enabled: Bool?, role: String?, elementIndex: String) -> String? {
    guard enabled == false, role != kAXMenuItemRole as String, role != kAXMenuBarItemRole as String else {
        return nil
    }
    return "element \(elementIndex) is disabled, so nothing was sent. Wait for it to be enabled, or act on another element."
}

func canUseActivationOnlyClickFallback(role: String?) -> Bool {
    guard let role else {
        return false
    }

    return isSnapshotRootRole(role)
}

func canUseKeyboardTextFallback(role: String?, roleDescription: String?, isValueSettable: Bool) -> Bool {
    if isValueSettable {
        return true
    }

    guard let role else {
        return false
    }

    if role == kAXTextFieldRole as String || role == "AXTextArea" || role == "AXTextView" {
        return true
    }

    guard let roleDescription = roleDescription?.lowercased() else {
        return false
    }

    return roleDescription.contains("text field")
        || roleDescription.contains("text area")
        || roleDescription.contains("text entry")
}

func isElectronScopedWebRowClickOptimizationTarget(appName: String, bundleIdentifier: String?) -> Bool {
    let normalizedBundleIdentifier = bundleIdentifier?
        .trimmingCharacters(in: .whitespacesAndNewlines)
        .lowercased()
    let normalizedName = appName
        .trimmingCharacters(in: .whitespacesAndNewlines)
        .lowercased()

    if let normalizedBundleIdentifier,
       normalizedBundleIdentifier.hasPrefix("com.electron.")
            || normalizedBundleIdentifier.contains(".electron.")
            || normalizedBundleIdentifier.contains("lark")
            || normalizedBundleIdentifier.contains("feishu")
    {
        return true
    }

    return normalizedName == "lark" || normalizedName == "feishu" || normalizedName == "飞书"
}

func shouldPreferContainingWebRowAXClickCandidate(
    role: String?,
    isSyntheticText: Bool,
    hasWebAreaAncestor: Bool,
    appName: String,
    bundleIdentifier: String?
) -> Bool {
    guard hasWebAreaAncestor,
          isElectronScopedWebRowClickOptimizationTarget(
            appName: appName,
            bundleIdentifier: bundleIdentifier
          )
    else {
        return false
    }

    guard let role else {
        return isSyntheticText
    }

    return role == kAXStaticTextRole as String || role == kAXGroupRole as String || isSyntheticText
}

public final class ComputerUseService {
    private var snapshotsByApp: [String: AppSnapshot] = [:]
    /// 本次 click 里有写入已发出但没核实到效果时的说明；click 返回前取走附到结果上。
    private var pendingClickDeliveryNote: String?
    private var invalidatedSnapshotAliases: Set<String> = []
    // Read per call: the app agent applies the caller's OPEN_COMPUTER_USE_* variables
    // for the duration of each request.
    private var actionReadBack: Bool { actionReadBackEnabled(environment: ProcessInfo.processInfo.environment) }

    // Targeted-lookup registry. `query` stores each match here keyed by a high,
    // monotonic element index; the existing element actions resolve that index to
    // the queried control and act without any snapshot. Indexes sit above the
    // snapshot tree range and are never reissued, so a later snapshot cannot
    // reassign one to a different control.
    private struct TargetedElement {
        let record: ElementRecord
        let context: TargetedAX.WindowContext
        let criteria: TargetedAX.Criteria
    }
    private let targetedElements = TargetedElementRegistry<TargetedElement>()

    public func clearQueryIndexes() { targetedElements.clear() }

    public init() {}

    /// An action's result reads the window back, so the app gets a beat to redraw
    /// first. Without read-back nothing is read, so there is no wait.
    private func pauseBeforeReadBack(_ interval: TimeInterval) {
        guard actionReadBack else {
            return
        }

        Thread.sleep(forTimeInterval: interval)
    }

    /// The result an action returns: the after-action snapshot, or a short status
    /// when read-back is off.
    private func actionResult(for query: String, recoveryPolicy: SnapshotRecoveryPolicy = .allowActivation) throws -> ToolCallResult {
        guard actionReadBack else {
            return .text("ok")
        }

        return snapshotResult(for: try refreshBoundSnapshot(for: query, recoveryPolicy: recoveryPolicy), style: .actionResult)
    }

    public func listApps() -> ToolCallResult {
        ToolCallResult.text(
            AppDiscovery.listCatalog()
                .map(\.renderedLine)
                .joined(separator: "\n")
        )
    }

    /// The windows of an already-running app, without launching, activating or raising it.
    public func listWindows(app query: String) throws -> [[String: Any]] {
        try requireUsableComputerUseSession()
        return try SnapshotBuilder.listWindows(for: AppDiscovery.resolveRunning(query))
    }

    public func getAppState(
        app query: String,
        textLimit: SnapshotTextLimit = .defaults,
        treeLimits: AccessibilityTreeLimits = .defaults,
        windowPlacement: WindowPlacement = .keep,
        observation: SnapshotObservationOptions = .defaults,
        windowID: CGWindowID? = nil
    ) throws -> ToolCallResult {
        if windowPlacement == .agentDisplay { try VirtualDisplayConfig.current.requireEnabled() }
        try observation.validate()
        guard windowPlacement != .keep else {
            return snapshotResult(for: try refreshSnapshot(for: query, textLimit: textLimit, treeLimits: treeLimits, observation: observation, windowID: windowID), style: .fullState)
        }

        // Explicit placements never activate or raise; they only move the frame.
        let snapshot = try refreshSnapshot(for: query, textLimit: textLimit, treeLimits: treeLimits, recoveryPolicy: .readOnly, observation: observation, windowID: windowID)
        guard snapshot.mode != .fixture else {
            throw ComputerUseError.message("window_placement '\(windowPlacement.rawValue)' is not supported for fixture apps")
        }
        switch windowPlacement {
        case .agentDisplay:
            guard var windowID = snapshot.targetWindowID, var windowElement = snapshot.windowElement else {
                throw ComputerUseError.stateUnavailable("window_placement 'agent_display' requires a current target window. Run get_app_state again.")
            }
            // A sheet cannot move on its own; park its window and the sheet goes along.
            if stringValue(of: windowElement, attribute: kAXRoleAttribute) == kAXSheetRole as String {
                guard let parent = copyParent(of: windowElement),
                      stringValue(of: parent, attribute: kAXRoleAttribute) == kAXWindowRole as String,
                      let parentID = SkyLightSPI.shared.windowID(for: parent), parentID != windowID
                else {
                    throw ComputerUseError.stateUnavailable("window_placement 'agent_display' requires the sheet's parent window. Run get_app_state again.")
                }
                windowElement = parent
                windowID = parentID
            }
            try AgentDisplay.shared.park(windowID: windowID, pid: snapshot.app.pid, window: windowElement)
        case .restore:
            try AgentDisplay.shared.restoreAll(pid: snapshot.app.pid)
        case .keep:
            break
        }

        return snapshotResult(for: try refreshSnapshot(for: query, textLimit: textLimit, treeLimits: treeLimits, recoveryPolicy: .readOnly, observation: observation, windowID: windowID), style: .fullState)
    }

    public func click(
        app query: String,
        elementIndex: String?,
        x: Double?,
        y: Double?,
        clickCount: Int,
        mouseButton: String,
        clickMethod: ClickMethod = .auto,
        confirmedLabel: String? = nil
    ) throws -> ToolCallResult {
        try validateClickMethod(
            clickMethod,
            hasElementIndex: elementIndex != nil,
            environment: ProcessInfo.processInfo.environment
        )
        try validateSkyClickArguments(
            method: clickMethod,
            mouseButton: mouseButton,
            clickCount: clickCount
        )

        let snapshot = try snapshotForAction(app: query, elementIndex: elementIndex)
        let button = MouseButtonKind(rawValue: mouseButton.lowercased()) ?? .left
        // 上一次 click 若在附说明前抛错，说明不能带到这一次。
        pendingClickDeliveryNote = nil
        if elementIndex == nil, !snapshot.observation.includeScreenshot {
            throw ComputerUseError.stateUnavailable(SnapshotObservationOptions.screenshotOmittedNote + "; request a screenshot before screenshot-coordinate actions")
        }
        if snapshot.mode == .fixture {
            guard clickMethod == .auto else {
                throw ComputerUseError.message(
                    "click_method '\(clickMethod.rawValue)' is not supported for fixture apps"
                )
            }

            let cursorTarget: VisualCursorTarget?
            if let elementIndex {
                let record = try lookupElement(snapshot: snapshot, index: elementIndex)
                guard let identifier = record.identifier else {
                    throw ComputerUseError.invalidArguments("fixture click requires an identifier-backed element")
                }
                cursorTarget = visualCursorTarget(for: record, snapshot: snapshot)
                moveVisualCursor(to: cursorTarget)
                try FixtureBridge.post(FixtureCommand(kind: "click", identifier: identifier))
            } else if let x, let y {
                let identifier = try fixtureIdentifier(at: CGPoint(x: x, y: y), snapshot: snapshot)
                cursorTarget = fixtureVisualCursorTarget(identifier: identifier, snapshot: snapshot)
                moveVisualCursor(to: cursorTarget)
                try FixtureBridge.post(FixtureCommand(kind: "click", identifier: identifier, x: x, y: y))
            } else {
                throw ComputerUseError.invalidArguments("click requires either element_index or x/y")
            }

            Thread.sleep(forTimeInterval: 0.15)
            pulseVisualCursor(at: cursorTarget, clickCount: clickCount, mouseButton: button)
            return try actionResult(for: query)
        }

        if let elementIndex {
            let record = try lookupElement(snapshot: snapshot, index: elementIndex)
            let safetyPoint = record.localFrame.map { CGPoint(x: $0.midX, y: $0.midY) }
            if case .block(let reason, _) = ActionSafetyGuard.evaluateClick(
                targetLabel: ActionSafetyGuard.label(of: record),
                targetIndex: record.index,
                localPoint: safetyPoint,
                candidates: ActionSafetyGuard.candidates(from: snapshot),
                confirmedLabel: confirmedLabel
            ) {
                throw ComputerUseError.message(reason)
            }
            try refuseDisabledControl(record, elementIndex: elementIndex)
            guard let windowPoint = clickPoint(for: record, snapshot: snapshot) else {
                throw ComputerUseError.stateUnavailable("element \(elementIndex) has no clickable frame")
            }
            let targetPoint = try windowPointToGlobalPoint(snapshot: snapshot, point: windowPoint)
            let cursorTarget = makeVisualCursorTarget(
                at: targetPoint,
                targetWindowID: snapshot.targetWindowID,
                targetWindowLayer: snapshot.targetWindowLayer,
                anchor: makeCursorWindowAnchor(snapshot: snapshot, windowLocalPoint: windowPoint)
            )

            moveVisualCursor(to: cursorTarget)

            do {
                switch clickMethod {
                case .auto:
                    if !(try performAXClickSequence(
                        on: record,
                        snapshot: snapshot,
                        button: button,
                        clickCount: clickCount,
                        includeNearbyHitTesting: true,
                        allowActivationFallback: !snapshot.windowBound
                    )) {
                        try performNonAXClickFallback(
                            at: targetPoint,
                            button: button,
                            clickCount: clickCount,
                            targetDescription: "element_index=\(elementIndex)",
                            snapshot: snapshot
                        )
                    }
                case .accessibility:
                    guard try performAXClickSequence(
                        on: record,
                        snapshot: snapshot,
                        button: button,
                        clickCount: clickCount,
                        includeNearbyHitTesting: true,
                        allowActivationFallback: !snapshot.windowBound
                    ) else {
                        throw ComputerUseError.message(
                            "click_method 'accessibility' could not click element_index=\(elementIndex)"
                        )
                    }
                case .appPost, .skyClick, .global:
                    try performExplicitMouseClick(
                        method: clickMethod,
                        at: targetPoint,
                        windowPoint: windowPoint,
                        button: button,
                        clickCount: clickCount,
                        targetDescription: "element_index=\(elementIndex)",
                        snapshot: snapshot
                    )
                }
            } catch {
                settleVisualCursor(at: cursorTarget)
                throw error
            }

            pulseVisualCursor(at: cursorTarget, clickCount: clickCount, mouseButton: button)
        } else if let x, let y {
            let screenshotPoint = CGPoint(x: x, y: y)
            let point = try screenshotPixelToWindowPointInSnapshot(snapshot: snapshot, point: screenshotPoint)
            if case .block(let reason, _) = ActionSafetyGuard.evaluateClick(
                targetLabel: nil,
                targetIndex: nil,
                localPoint: point,
                candidates: ActionSafetyGuard.candidates(from: snapshot),
                confirmedLabel: confirmedLabel
            ) {
                throw ComputerUseError.message(reason)
            }
            let targetPoint = try windowPointToGlobalPoint(snapshot: snapshot, point: point)
            let cursorTarget = makeVisualCursorTarget(
                at: targetPoint,
                targetWindowID: snapshot.targetWindowID,
                targetWindowLayer: snapshot.targetWindowLayer,
                anchor: makeCursorWindowAnchor(snapshot: snapshot, windowLocalPoint: point)
            )

            moveVisualCursor(to: cursorTarget)

            do {
                switch clickMethod {
                case .auto:
                    let candidates = try clickCandidates(at: point, in: snapshot)
                    var handled = false
                    for record in candidates {
                        if try performAXClickSequence(
                            on: record,
                            snapshot: snapshot,
                            button: button,
                            clickCount: clickCount,
                            includeNearbyHitTesting: false,
                            allowActivationFallback: false,
                            clickPoint: point
                        ) {
                            handled = true
                            break
                        }
                    }

                    if !handled {
                        try performNonAXClickFallback(
                            at: targetPoint,
                            button: button,
                            clickCount: clickCount,
                            targetDescription: "x=\(Int(screenshotPoint.x)) y=\(Int(screenshotPoint.y))",
                            snapshot: snapshot
                        )
                    }
                case .accessibility:
                    throw ComputerUseError.message("click_method 'accessibility' requires element_index")
                case .appPost, .skyClick, .global:
                    try performExplicitMouseClick(
                        method: clickMethod,
                        at: targetPoint,
                        windowPoint: point,
                        button: button,
                        clickCount: clickCount,
                        targetDescription: "x=\(Int(screenshotPoint.x)) y=\(Int(screenshotPoint.y))",
                        snapshot: snapshot
                    )
                }
            } catch {
                settleVisualCursor(at: cursorTarget)
                throw error
            }

            pulseVisualCursor(at: cursorTarget, clickCount: clickCount, mouseButton: button)
        } else {
            throw ComputerUseError.invalidArguments("click requires either element_index or x/y")
        }

        let result = try actionResult(for: query, recoveryPolicy: clickActionSnapshotRecoveryPolicy(for: clickMethod))
        guard let note = pendingClickDeliveryNote else { return result }
        pendingClickDeliveryNote = nil
        return appendingResultNote(note, to: result)
    }

    public func performSecondaryAction(app query: String, elementIndex: String, action: String) throws -> ToolCallResult {
        let snapshot = try snapshotForAction(app: query, elementIndex: elementIndex)
        let record = try lookupElement(snapshot: snapshot, index: elementIndex)

        if snapshot.mode == .fixture {
            guard action.caseInsensitiveCompare("Raise") == .orderedSame else {
                throw ComputerUseError.message(invalidSecondaryActionMessage(action: action, record: record))
            }

            return try actionResult(for: query)
        }

        guard let rawAction = matchingAction(requested: action, record: record) else {
            throw ComputerUseError.message(invalidSecondaryActionMessage(action: action, record: record))
        }

        guard let element = record.element else {
            throw ComputerUseError.stateUnavailable("element \(elementIndex) has no backing accessibility object")
        }
        try refuseDisabledControl(record, elementIndex: elementIndex)

        try requireUsableComputerUseSession()
        let result = AXUIElementPerformAction(element, rawAction as CFString)
        guard result == .success else {
            throw ComputerUseError.message("AXUIElementPerformAction failed with \(result.rawValue)")
        }

        pauseBeforeReadBack(0.15)
        return try actionResult(for: query)
    }

    public func scroll(
        app query: String,
        direction: String,
        elementIndex: String? = nil,
        x: Double? = nil,
        y: Double? = nil,
        pages: Double = 1,
        scrollMode: ScrollMode = .line
    ) throws -> ToolCallResult {
        let normalized = direction.lowercased()
        guard ["up", "down", "left", "right"].contains(normalized) else {
            throw ComputerUseError.message("Invalid scroll direction: \(direction)")
        }
        guard pages.isFinite, pages > 0 else {
            throw ComputerUseError.message("pages must be > 0")
        }
        if (x == nil) != (y == nil) {
            throw ComputerUseError.invalidArguments("scroll requires both x and y when scrolling by coordinates")
        }
        if elementIndex != nil && (x != nil || y != nil) {
            throw ComputerUseError.invalidArguments("scroll accepts either element_index or x/y coordinates, not both")
        }

        let isHorizontal = normalized == "left" || normalized == "right"

        if let elementIndex {
            let snapshot = try snapshotForAction(app: query, elementIndex: elementIndex)
            let record = try lookupElement(snapshot: snapshot, index: elementIndex)

            if snapshot.mode == .fixture {
                guard let identifier = record.identifier else {
                    throw ComputerUseError.invalidArguments("fixture scroll requires an identifier-backed element")
                }
                try FixtureBridge.post(FixtureCommand(kind: "scroll", identifier: identifier, direction: normalized, pages: pages))
                Thread.sleep(forTimeInterval: 0.15)
                return try actionResult(for: query)
            }

            let targetFrame = record.localFrame ?? snapshot.windowBounds
            let viewportExtent = targetFrame.map { isHorizontal ? $0.width : $0.height }

            if scrollMode == .line,
               let repeatCount = integralScrollPageCount(pages),
               let rawAction = record.rawActions.first(where: { $0.caseInsensitiveCompare("AXScroll\(normalized.capitalized)ByPage") == .orderedSame }),
               let element = record.element {
                for _ in 0..<repeatCount {
                    try requireUsableComputerUseSession()
                    _ = AXUIElementPerformAction(element, rawAction as CFString)
                    Thread.sleep(forTimeInterval: 0.05)
                }
            } else if let point = try globalPoint(for: record, snapshot: snapshot) {
                try performScrollEvent(
                    at: point,
                    direction: normalized,
                    pages: pages,
                    scrollMode: scrollMode,
                    viewportExtent: viewportExtent,
                    targetDescription: "element_index=\(elementIndex)",
                    snapshot: snapshot
                )
            } else {
                throw ComputerUseError.stateUnavailable("element \(elementIndex) has no scrollable frame")
            }

            return try actionResult(for: query)
        }

        let snapshot = try currentSnapshot(for: query)
        let windowExtent = snapshot.windowBounds.map { isHorizontal ? $0.width : $0.height }
        if let x, let y {
            guard snapshot.observation.includeScreenshot else {
                throw ComputerUseError.stateUnavailable(SnapshotObservationOptions.screenshotOmittedNote + "; request a screenshot before screenshot-coordinate actions")
            }
            if snapshot.mode == .fixture {
                try FixtureBridge.post(FixtureCommand(kind: "scroll", identifier: "fixture-scroll-view", x: x, y: y, direction: normalized, pages: pages))
                Thread.sleep(forTimeInterval: 0.15)
                return try actionResult(for: query)
            }
            let point = try screenshotToGlobalPoint(snapshot: snapshot, x: x, y: y)
            try performScrollEvent(
                at: point,
                direction: normalized,
                pages: pages,
                scrollMode: scrollMode,
                viewportExtent: windowExtent,
                targetDescription: "coords=(\(Int(x)), \(Int(y)))",
                snapshot: snapshot
            )
            return try actionResult(for: query)
        }

        if snapshot.mode == .fixture {
            try FixtureBridge.post(FixtureCommand(kind: "scroll", identifier: "fixture-scroll-view", direction: normalized, pages: pages))
            Thread.sleep(forTimeInterval: 0.15)
            return try actionResult(for: query)
        }
        guard let windowBounds = snapshot.windowBounds, windowBounds.width > 0, windowBounds.height > 0 else {
            throw ComputerUseError.stateUnavailable("No window bounds available for window-center scroll; specify element_index or x/y coordinates")
        }
        let center = CGPoint(x: windowBounds.midX, y: windowBounds.midY)
        try performScrollEvent(
            at: center,
            direction: normalized,
            pages: pages,
            scrollMode: scrollMode,
            viewportExtent: windowExtent,
            targetDescription: "window_center",
            snapshot: snapshot
        )
        return try actionResult(for: query)
    }

    public func drag(app query: String, fromX: Double, fromY: Double, toX: Double, toY: Double) throws -> ToolCallResult {
        let snapshot = try currentSnapshot(for: query)
        guard snapshot.observation.includeScreenshot else {
            throw ComputerUseError.stateUnavailable(SnapshotObservationOptions.screenshotOmittedNote + "; request a screenshot before screenshot-coordinate actions")
        }
        if snapshot.mode == .fixture {
            try FixtureBridge.post(FixtureCommand(kind: "drag", identifier: "fixture-drag-pad", x: fromX, y: fromY, toX: toX, toY: toY))
            Thread.sleep(forTimeInterval: 0.15)
            return try actionResult(for: query)
        }

        let start = try screenshotToGlobalPoint(snapshot: snapshot, x: fromX, y: fromY)
        let end = try screenshotToGlobalPoint(snapshot: snapshot, x: toX, y: toY)
        let path = try performDragEvent(
            from: start,
            to: end,
            targetDescription: "from=(\(Int(fromX)), \(Int(fromY))) to=(\(Int(toX)), \(Int(toY)))",
            snapshot: snapshot
        )
        return appendingDragDeliveryNote(
            to: try actionResult(for: query),
            path: path
        )
    }

    public func typeText(app query: String, text: String, keyMethod: KeyMethod = .auto) throws -> ToolCallResult {
        let snapshot = try currentSnapshot(for: query)
        if snapshot.mode == .fixture {
            try requireAutoKeyMethodForFixture(keyMethod)
            try FixtureBridge.post(FixtureCommand(kind: "type_text", identifier: "fixture-input", value: text))
            Thread.sleep(forTimeInterval: 0.15)
            return try actionResult(for: query)
        }

        if text.isEmpty { return try actionResult(for: query) }

        if ActionSafetyGuard.isEnabled(),
           let focused = Self.focusedElement(pid: snapshot.app.pid),
           case .block(let reason, _) = ActionSafetyGuard.evaluateTextWrite(subrole: ActionSafetyGuard.subrole(of: focused)) {
            throw ComputerUseError.message(reason)
        }

        if keyMethod == .skyKey {
            let target = try skyKeyTarget(for: snapshot)
            try InputSimulation.typeTextWithSkyLight(text, windowID: target.windowID, pid: target.pid)
            return snapshotResult(
                for: try refreshBoundSnapshot(for: query, recoveryPolicy: keyActionSnapshotRecoveryPolicy(for: keyMethod)),
                style: .actionResult
            )
        }

        // The focus now, not at the snapshot's read: a key since then (⌘S opening a save sheet,
        // ⌘L) moves it, and text meant for the sheet went into the document under it.
        guard let focused = Self.focusedElement(pid: snapshot.app.pid) else {
            throw ComputerUseError.stateUnavailable("type_text could not read the app's current focused element. Focus a text entry area and try again.")
        }
        try requireBoundKeyboardFocus(snapshot)
        if snapshot.windowBound {
            guard let window = snapshot.windowElement, SnapshotBuilder.belongsToWindow(focused, window: window) else {
                throw ComputerUseError.stateUnavailable("The focused element belongs to another window. Focus the observed window or use key_method 'sky_key'.")
            }
        }
        if try typeTextUsingAccessibility(text, on: focused, pid: snapshot.app.pid) {
            pauseBeforeReadBack(0.1)
            return try actionResult(for: query)
        }

        guard canTypeTextUsingKeyboardFallback(on: focused) else {
            throw ComputerUseError.stateUnavailable("type_text requires a focused editable text element. Click a text entry area first, or use set_value on a settable text element.")
        }

        try requireCurrentTextFocus(focused, pid: snapshot.app.pid)
        try InputSimulation.typeText(text, pid: snapshot.app.pid)
        return try actionResult(for: query)
    }

    private static func focusedElement(pid: pid_t) -> AXUIElement? {
        var focused: CFTypeRef?
        let appElement = AXUIElementCreateApplication(pid)
        AXUIElementSetMessagingTimeout(appElement, 0.2)
        guard AXUIElementCopyAttributeValue(appElement, kAXFocusedUIElementAttribute as CFString, &focused) == .success,
              let focused, CFGetTypeID(focused) == AXUIElementGetTypeID() else { return nil }
        return (focused as! AXUIElement)
    }

    public func pressKey(app query: String, key: String, keyMethod: KeyMethod = .auto) throws -> ToolCallResult {
        let snapshot = try currentSnapshot(for: query)
        if snapshot.mode == .fixture {
            try requireAutoKeyMethodForFixture(keyMethod)
            try FixtureBridge.post(FixtureCommand(kind: "press_key", identifier: "fixture-key-capture", value: key))
            Thread.sleep(forTimeInterval: 0.15)
            return try actionResult(for: query)
        }

        if ActionSafetyGuard.isEnabled(),
           let focused = Self.focusedElement(pid: snapshot.app.pid),
           case .block(let reason, _) = ActionSafetyGuard.evaluateTextWrite(subrole: ActionSafetyGuard.subrole(of: focused)) {
            throw ComputerUseError.message(reason)
        }

        if keyMethod == .skyKey {
            let target = try skyKeyTarget(for: snapshot)
            try InputSimulation.pressKeyWithSkyLight(key, windowID: target.windowID, pid: target.pid)
            return snapshotResult(
                for: try refreshBoundSnapshot(for: query, recoveryPolicy: keyActionSnapshotRecoveryPolicy(for: keyMethod)),
                style: .actionResult
            )
        }

        try requireBoundKeyboardFocus(snapshot)
        try InputSimulation.pressKey(key, pid: snapshot.app.pid)
        return try actionResult(for: query)
    }

    private func requireBoundKeyboardFocus(_ snapshot: AppSnapshot) throws {
        guard snapshot.windowBound else { return }
        guard let target = snapshot.targetWindowID,
              SnapshotBuilder.focusedWindowID(pid: snapshot.app.pid) == target else {
            throw ComputerUseError.stateUnavailable("The observed window does not hold keyboard focus. Focus it or use key_method 'sky_key'.")
        }
    }

    private func requireAutoKeyMethodForFixture(_ keyMethod: KeyMethod) throws {
        guard keyMethod == .auto else {
            throw ComputerUseError.message(
                "key_method '\(keyMethod.rawValue)' is not supported for fixture apps"
            )
        }
    }

    private func skyKeyTarget(for snapshot: AppSnapshot) throws -> SkyKeyboardTarget {
        guard let windowID = snapshot.targetWindowID else {
            throw ComputerUseError.stateUnavailable(
                "key_method 'sky_key' requires a current on-screen target window. Run get_app_state again."
            )
        }

        return SkyKeyboardTarget(windowID: windowID, pid: snapshot.app.pid)
    }

    public func setValue(app query: String, elementIndex: String, value: String) throws -> ToolCallResult {
        let snapshot = try snapshotForAction(app: query, elementIndex: elementIndex)
        let record = try lookupElement(snapshot: snapshot, index: elementIndex)

        if snapshot.mode == .fixture {
            guard let identifier = record.identifier else {
                throw ComputerUseError.invalidArguments("fixture set_value requires a known element identifier")
            }

            let cursorTarget = visualCursorTarget(for: record, snapshot: snapshot)
            moveVisualCursor(to: cursorTarget)
            try FixtureBridge.post(FixtureCommand(kind: "set_value", identifier: identifier, value: value))
            Thread.sleep(forTimeInterval: 0.15)
            settleVisualCursor(at: cursorTarget)
            return try actionResult(for: query)
        }

        guard let element = record.element else {
            throw ComputerUseError.stateUnavailable("element \(elementIndex) has no backing accessibility object")
        }

        guard try isSettableForSetValue(element: element, attribute: kAXValueAttribute) else {
            throw ComputerUseError.message(nonSettableSetValueErrorMessage)
        }

        if ActionSafetyGuard.isEnabled() {
            var subroleRef: CFTypeRef?
            _ = AXUIElementCopyAttributeValue(element, kAXSubroleAttribute as CFString, &subroleRef)
            if case .block(let reason, _) = ActionSafetyGuard.evaluateTextWrite(subrole: subroleRef as? String) {
                throw ComputerUseError.message(reason)
            }
        }

        let cursorTarget = visualCursorTarget(for: record, snapshot: snapshot)
        moveVisualCursor(to: cursorTarget)

        do {
            try requireUsableComputerUseSession()
            let result = AXUIElementSetAttributeValue(element, kAXValueAttribute as CFString, value as CFString)
            guard result == .success else {
                throw ComputerUseError.message("AXUIElementSetAttributeValue failed with \(result.rawValue)")
            }

            try requireUsableComputerUseSession()
            // A password field's value is never read back: AppKit answers "" whatever it holds, so the check failed a
            // write that had worked and invited sending it again.
            if !isSecureTextField(subrole: stringValue(of: element, attribute: kAXSubroleAttribute)) {
                try verifySetValueReadBack(requested: value, elementIndex: elementIndex, read: {
                    // Direct AX reads: never verify against a cached snapshot value.
                    var actual: CFTypeRef?
                    return AXUIElementCopyAttributeValue(element, kAXValueAttribute as CFString, &actual) == .success ? actual : nil
                }, validate: { try requireUsableComputerUseSession() })
            }
        } catch {
            settleVisualCursor(at: cursorTarget)
            throw error
        }

        settleVisualCursor(at: cursorTarget)
        return try actionResult(for: query)
    }

    public func selectText(
        app query: String,
        elementIndex: String,
        text: String,
        prefix: String?,
        suffix: String?,
        selection: TextSelectionMode
    ) throws -> ToolCallResult {
        let snapshot = try snapshotForAction(app: query, elementIndex: elementIndex)
        let record = try lookupElement(snapshot: snapshot, index: elementIndex)

        if snapshot.mode == .fixture {
            guard let identifier = record.identifier, identifier == "fixture-input",
                  let state = try FixtureBridge.readState(),
                  let value = state.elements.first(where: { $0.identifier == identifier })?.value else {
                throw ComputerUseError.invalidArguments("fixture select_text requires a readable input element")
            }
            let target = try resolveTextSelection(value: value, text: text, prefix: prefix, suffix: suffix,
                                                 selection: selection, elementIndex: elementIndex)
            let cursorTarget = visualCursorTarget(for: record, snapshot: snapshot)
            moveVisualCursor(to: cursorTarget)
            defer { settleVisualCursor(at: cursorTarget) }
            try FixtureBridge.post(FixtureCommand(kind: "select_text", identifier: identifier, value: text,
                                                 selection: selection.rawValue, prefix: prefix, suffix: suffix))
            let deadline = Date().addingTimeInterval(1)
            while Date().isBefore(deadline) {
                if let applied = try FixtureBridge.readState(), applied.focusedIdentifier == identifier,
                   applied.selectedRangeLocation == target.location, applied.selectedRangeLength == target.length,
                   let current = applied.elements.first(where: { $0.identifier == identifier })?.value,
                   current.utf16.elementsEqual(value.utf16) {
                    return try actionResult(for: query, recoveryPolicy: .readOnly)
                }
                Thread.sleep(forTimeInterval: 0.01)
            }
            throw ComputerUseError.message("select_text could not verify fixture selection")
        }

        try requireUsableComputerUseSession()
        guard let element = record.element else {
            throw ComputerUseError.stateUnavailable("element \(elementIndex) has no backing accessibility object")
        }
        guard let value = stringValue(of: element, attribute: kAXValueAttribute) else {
            throw ComputerUseError.message(selectTextUnreadableValueErrorMessage(elementIndex: elementIndex))
        }
        let target = try resolveTextSelection(value: value, text: text, prefix: prefix, suffix: suffix,
                                             selection: selection, elementIndex: elementIndex)
        var settable = DarwinBoolean(false)
        guard AXUIElementIsAttributeSettable(element, kAXSelectedTextRangeAttribute as CFString, &settable) == .success,
              settable.boolValue else {
            throw ComputerUseError.message("element \(elementIndex) does not support setting an accessibility text range")
        }
        let cursorTarget = visualCursorTarget(for: record, snapshot: snapshot)
        moveVisualCursor(to: cursorTarget)
        defer { settleVisualCursor(at: cursorTarget) }
        try applyVerifiedTextSelection(
            target: target, originalValue: value,
            validate: { try requireUsableComputerUseSession() },
            readValue: { stringValue(of: element, attribute: kAXValueAttribute) },
            writeRange: { try AccessibilityTextSelection.writeRange($0, to: element) },
            readRange: { AccessibilityTextSelection.readRange(of: element) }
        )
        return try actionResult(for: query, recoveryPolicy: .readOnly)
    }

    private func resolveTextSelection(value: String, text: String, prefix: String?, suffix: String?,
                                      selection: TextSelectionMode, elementIndex: String) throws -> TextSelectionTarget {
        do {
            return try TextSelectionResolver.resolve(value: value, text: text, prefix: prefix, suffix: suffix, selection: selection)
        } catch let error as TextSelectionResolverError {
            throw ComputerUseError.message(selectTextErrorMessage(error, elementIndex: elementIndex))
        }
    }

    /// Find controls in the app's current window by text and/or role, using the
    /// app's own accessibility search where it offers one. No tree render, no
    /// screenshot. Each result carries an `index` the existing element actions
    /// (click, set_value, select_text, scroll, perform_secondary_action) accept.
    public func query(
        app query: String,
        text: String? = nil,
        role: String? = nil,
        exact: Bool = false,
        limit: Int = 20,
        maxNodes: Int = 500,
        windowID: CGWindowID? = nil
    ) throws -> [String: Any] {
        guard (text.map { !$0.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty } ?? false) || (role.map { !$0.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty } ?? false) else {
            throw ComputerUseError.invalidArguments("query requires at least one of text or role")
        }

        guard text.map({ $0.utf16.count <= 1000 }) ?? true, role.map({ $0.utf16.count <= 1000 }) ?? true else {
            throw ComputerUseError.invalidArguments("query text and role must be at most 1000 UTF-16 code units")
        }
        try requireUsableComputerUseSession()
        let app = try AppDiscovery.resolveRunning(query)
        let context = try SnapshotBuilder.resolveTargetWindow(for: app, windowID: windowID)
        let criteria = TargetedAX.Criteria(text: text, exact: exact, role: role,
                                          limit: min(100, max(1, limit)), maxNodes: min(5000, max(1, maxNodes)))
        let result = try SnapshotBuilder.targetedSearch(criteria, in: context)
        try requireUsableComputerUseSession()
        let matches = result.records.map { registerTargetedElement(record: $0, context: context, criteria: criteria) }
        return ["matches": matches, "truncated": result.truncated,
                "stop_reason": result.stopReason ?? "complete", "visited_nodes": result.visitedNodes,
                "window_id": context.windowID.map { Int($0) } ?? 0,
                "max_nodes": criteria.maxNodes, "limit": criteria.limit]
    }

    /// A snapshot carrying real window context but no rendered tree or screenshot,
    /// so the existing action internals run unchanged against a queried element.
    private func liteSnapshot(context: TargetedAX.WindowContext, elements: [Int: ElementRecord]) -> AppSnapshot {
        AppSnapshot(
            app: context.app,
            windowTitle: nil,
            windowBounds: context.windowBounds,
            targetWindowID: context.windowID,
            targetWindowLayer: context.windowLayer,
            screenshotData: nil,
            mode: .accessibility,
            treeLines: [],
            focusedSummary: nil,
            focusedElement: context.focusedElement,
            selectedText: nil,
            windowElement: context.windowElement,
            elements: elements
        )
    }

    /// The snapshot an element action runs against. A queried index resolves to
    /// that control's own window context with no snapshot; any other index uses
    /// the normal current snapshot.
    private func snapshotForAction(app query: String, elementIndex: String?) throws -> AppSnapshot {
        if let elementIndex, let index = Int(elementIndex), index > TargetedElementRegistry<TargetedElement>.indexBase {
            try requireUsableComputerUseSession()
            let app = try AppDiscovery.resolveRunning(query)
            let target = try targetedElements.resolve(index, app: TargetedAppIdentity(app: app))
            do {
                let (context, record) = try SnapshotBuilder.currentGeometry(of: target.record, in: target.context, criteria: target.criteria)
                return liteSnapshot(context: context, elements: [index: record])
            } catch {
                targetedElements.remove(index)
                throw error
            }
        }
        return try currentSnapshot(for: query)
    }

    private func registerTargetedElement(record source: ElementRecord, context: TargetedAX.WindowContext,
                                         criteria: TargetedAX.Criteria) -> [String: Any] {
        var record: ElementRecord!
        _ = targetedElements.insert(app: TargetedAppIdentity(app: context.app)) { index in
            record = ElementRecord(index: index, identifier: source.identifier, element: source.element,
                                   localFrame: source.localFrame, role: source.role, title: source.title, value: source.value,
                                   rawActions: source.rawActions, prettyActions: source.prettyActions, isSyntheticText: source.isSyntheticText)
            return TargetedElement(record: record, context: context, criteria: criteria)
        }
        return compactRecordDictionary(record)
    }

    private func compactRecordDictionary(_ record: ElementRecord) -> [String: Any] {
        var dict: [String: Any] = ["index": record.index]
        if let role = record.role, !role.isEmpty { dict["role"] = role }
        if let title = record.title, !title.isEmpty { dict["title"] = title }
        if let value = record.value, !value.isEmpty { dict["value"] = value }
        if let identifier = record.identifier, !identifier.isEmpty { dict["identifier"] = identifier }
        if let frame = record.localFrame {
            dict["bounds"] = ["x": frame.origin.x, "y": frame.origin.y, "w": frame.size.width, "h": frame.size.height]
        }
        if !record.prettyActions.isEmpty { dict["actions"] = record.prettyActions }
        return dict
    }

    func currentSnapshot(for query: String) throws -> AppSnapshot {
        if let snapshot = snapshotsByApp[query.lowercased()] {
            if snapshot.mode != .fixture {
                do {
                    try requireUsableComputerUseSession()
                } catch {
                    snapshotsByApp.removeAll()
                    throw error
                }
            }
            let latest = snapshotsByApp[String(snapshot.app.pid)]
            if snapshot.windowBound || latest?.windowBound == true {
                guard let id = snapshot.targetWindowID, latest?.targetWindowID == id,
                      latest?.windowBound == snapshot.windowBound,
                      !snapshot.app.runningApplication.isTerminated,
                      let window = snapshot.windowElement,
                      SnapshotBuilder.isCurrentWindow(id, expected: window, app: snapshot.app) else {
                    throw ComputerUseError.stateUnavailable("The observed window changed or closed. Run get_app_state again.")
                }
            }
            return snapshot
        }

        if invalidatedSnapshotAliases.contains(query.lowercased()) {
            throw ComputerUseError.stateUnavailable(SnapshotObservationOptions.accessibilityOmittedNote)
        }
        return try refreshSnapshot(for: query)
    }

    @discardableResult
    private func refreshSnapshot(
        for query: String,
        textLimit: SnapshotTextLimit = .defaults,
        treeLimits: AccessibilityTreeLimits = .defaults,
        recoveryPolicy: SnapshotRecoveryPolicy = .allowActivation,
        observation: SnapshotObservationOptions = .defaults,
        windowID: CGWindowID? = nil
    ) throws -> AppSnapshot {
        let app = try windowID == nil ? AppDiscovery.resolve(query) : AppDiscovery.resolveRunning(query)
        let snapshot = try SnapshotBuilder.build(
            for: app,
            textLimit: textLimit,
            treeLimits: treeLimits,
            recoveryPolicy: recoveryPolicy,
            observation: observation,
            windowID: windowID
        )

        rememberSnapshot(snapshot, for: query)
        return snapshot
    }

    /// A follow-up read: the window get_app_state bound with window_id, or the app's key window
    /// when none is bound or the bound one has closed (an action can close it). A bound window that
    /// is still there but cannot be read is an error, not the key window's state in its place.
    private func refreshBoundSnapshot(for query: String, recoveryPolicy: SnapshotRecoveryPolicy) throws -> AppSnapshot {
        if let snapshot = snapshotsByApp[query.lowercased()],
           snapshot.windowBound, let windowID = snapshot.targetWindowID {
            do {
                return try refreshSnapshot(for: query, recoveryPolicy: recoveryPolicy, windowID: windowID)
            } catch where SnapshotBuilder.windowInfo(windowID) == nil {
                // The bound window closed; read the key window below.
            }
        }
        return try refreshSnapshot(for: query, recoveryPolicy: recoveryPolicy)
    }

    func rememberSnapshot(_ snapshot: AppSnapshot, for query: String) {
        let app = snapshot.app
        if !snapshot.observation.includeAX {
            var pids: Set<Int32> = [app.pid]
            if let previous = snapshotsByApp[query.lowercased()] { pids.insert(previous.app.pid) }
            let aliases = snapshotsByApp.compactMap { pids.contains($0.value.app.pid) ? $0.key : nil }
            for alias in aliases {
                snapshotsByApp.removeValue(forKey: alias)
                invalidatedSnapshotAliases.insert(alias)
            }
            targetedElements.removeAll(forPIDs: pids)
        }

        let keys = Set([
            query.lowercased(),
            String(app.pid),
            app.name.lowercased(),
            (app.bundleIdentifier ?? "").lowercased(),
        ].filter { !$0.isEmpty })

        for key in keys {
            snapshotsByApp[key] = snapshot
            invalidatedSnapshotAliases.remove(key)
        }

    }

    private func lookupElement(snapshot: AppSnapshot, index: String) throws -> ElementRecord {
        guard let parsedIndex = Int(index), let record = snapshot.elements[parsedIndex] else {
            throw ComputerUseError.invalidArguments("unknown element_index '\(index)'")
        }

        return try keptRecord(record, index: index, snapshot: snapshot)
    }

    private func keptRecord(_ record: ElementRecord, index: String, snapshot: AppSnapshot) throws -> ElementRecord {
        guard let recorded = record.identity, let element = record.element else { return record }
        let now = try ElementIdentity.read(element)
        try ElementIdentity.validate(index: index, recorded: recorded, now: now)
        return record
    }

    /// Reads AXEnabled now, not from the snapshot: the control may have changed since the read.
    private func refuseDisabledControl(_ record: ElementRecord, elementIndex: String) throws {
        guard let element = record.element else { return }
        var enabled: CFTypeRef?
        _ = AXUIElementCopyAttributeValue(element, kAXEnabledAttribute as CFString, &enabled)
        if let refusal = disabledControlRefusal(enabled: enabled as? Bool, role: record.role, elementIndex: elementIndex) {
            throw ComputerUseError.message(refusal)
        }
    }

    func matchingAction(requested: String, record: ElementRecord) -> String? {
        if let exact = record.rawActions.first(where: { $0.caseInsensitiveCompare(requested) == .orderedSame }) {
            return exact
        }
        let visibleActions = record.role.map { meaningfulRawActions(record.rawActions, role: $0) } ?? record.rawActions
        let matches = visibleActions.filter { rawAction in
            secondaryActionNamesEquivalent(requested, secondaryActionDisplayName(rawAction))
        }
        return matches.count == 1 ? matches[0] : nil
    }

    private func invalidSecondaryActionMessage(action: String, record: ElementRecord) -> String {
        invalidSecondaryActionErrorMessage(action: action, elementIndex: record.index)
    }

    private func performPreferredClick(on record: ElementRecord, button: MouseButtonKind, clickCount: Int) throws -> Bool {
        guard let element = record.element else {
            return false
        }

        switch button {
        case .left:
            if clickCount <= 1,
               !hasAncestorRole("AXWebArea", of: element),
               try selectContainingListItem(for: element)
            {
                return true
            }

            if clickCount <= 1, Self.isTextEntryRole(record.role) {
                switch try focusTextEntry(element) {
                case .verified:
                    return true
                case .delivered:
                    // 写入已经发出去（AppKit 对已执行的写入也会回 -25205），再按 AXConfirm 会把搜索提交掉；
                    // 停在这里，把"已投递未核实"告诉调用方。
                    pendingClickDeliveryNote = clickFocusDeliveredUnverifiedNote
                    return true
                case .notApplied:
                    break
                }
            }

            let rowTarget = clickShouldSelectContainingRow(role: record.role, actions: record.rawActions)
            if clickCount <= 1, rowTarget, !hasAncestorRole("AXWebArea", of: element) {
                switch try selectContainingRow(for: element) {
                case .verified:
                    return true
                case .delivered:
                    pendingClickDeliveryNote = clickRowSelectionDeliveredUnverifiedNote
                    return true
                case .notApplied:
                    break
                }
            }

            if AXLabelAndStaleGuard.staleLabelGuardEnabled(),
               let expected = AXLabelAndStaleGuard.recordedLabel(of: record),
               let mismatch = AXLabelAndStaleGuard.staleLabelMismatch(
                   expectedLabel: expected,
                   liveLabels: AXLabelAndStaleGuard.readLiveLabels(of: element)
               ) {
                throw ComputerUseError.stateUnavailable(mismatch)
            }

            if try performAction(named: kAXPressAction as String, on: element, availableActions: record.rawActions, repeatCount: clickCount) {
                return true
            }

            if try performAction(named: kAXConfirmAction as String, on: element, availableActions: record.rawActions, repeatCount: clickCount) {
                return true
            }

            if try performAction(named: "AXOpen", on: element, availableActions: record.rawActions, repeatCount: clickCount) {
                return true
            }
        case .right:
            if try performAction(named: kAXShowMenuAction as String, on: element, availableActions: record.rawActions, repeatCount: clickCount) {
                return true
            }
        case .middle:
            break
        }

        return false
    }

    private func clickCandidates(at point: CGPoint, in snapshot: AppSnapshot) throws -> [ElementRecord] {
        var candidates: [ElementRecord] = []

        if let bestRecord = bestElement(containing: point, in: snapshot) {
            candidates.append(bestRecord)
        }

        if let hitRecord = try hitTestElement(at: point, in: snapshot) {
            candidates.append(hitRecord)
        }

        return candidates.reduce(into: []) { uniqueCandidates, candidate in
            if !uniqueCandidates.contains(where: { sameElement($0.element, candidate.element) }) {
                uniqueCandidates.append(candidate)
            }
        }
    }

    private func sameElement(_ lhs: AXUIElement?, _ rhs: AXUIElement?) -> Bool {
        guard let lhs, let rhs else {
            return false
        }

        return CFEqual(lhs, rhs)
    }

    private func selectContainingListItem(for element: AXUIElement) throws -> Bool {
        guard let target = selectableListItem(containing: element) else {
            return false
        }

        try requireUsableComputerUseSession()
        let result = AXUIElementSetAttributeValue(
            target.list,
            kAXSelectedChildrenAttribute as CFString,
            [target.item] as CFArray
        )

        guard try clickAttributeWasSet(result, attribute: kAXSelectedChildrenAttribute) else {
            return false
        }
        pauseBeforeReadBack(0.15)
        return true
    }

    /// outline / table 的行（Contacts 侧栏实测）没有 AXPress，父级也不是 AXList；点击一行的语义就是选中它。
    /// 先对最近的 AXRow 设 AXSelected=true；行本身不可设时，把 `[row]` 写进 outline / table 的
    /// AXSelectedRows 或 AXSelectedChildren（哪个可设用哪个）。两条路都读回核实，读回是轮询到变化为止。
    /// 写入发出后不再交给后面的动作链：落进去的 AXPress / AXConfirm 会进到单元格的文本框开始编辑。
    private func selectContainingRow(for element: AXUIElement) throws -> AccessibilityWriteOutcome {
        var current = element
        for _ in 0..<8 {
            if stringValue(of: current, attribute: kAXRoleAttribute) == kAXRowRole as String {
                return try selectRow(current)
            }
            guard let parent = copyParent(of: current) else { return .notApplied }
            current = parent
        }
        return .notApplied
    }

    private func selectRow(_ row: AXUIElement) throws -> AccessibilityWriteOutcome {
        if isSettable(element: row, attribute: kAXSelectedAttribute) {
            let delivery = try writeAttribute(named: kAXSelectedAttribute, value: kCFBooleanTrue, on: row)
            guard delivery == .delivered else { return .notApplied }
            let verified = pollUntil(timeout: 0.4) {
                var value: CFTypeRef?
                return AXUIElementCopyAttributeValue(row, kAXSelectedAttribute as CFString, &value) == .success
                    && (value as? Bool) == true
            }
            return verified ? .verified : .delivered
        }

        guard let container = rowSelectionContainer(of: row) else { return .notApplied }
        let settableAttributes = [kAXSelectedRowsAttribute, kAXSelectedChildrenAttribute]
            .filter { isSettable(element: container, attribute: $0) }
        for attribute in settableAttributes {
            let delivery = try writeAttribute(named: attribute, value: [row] as CFArray, on: container)
            guard delivery == .delivered else { continue }
            let verified = pollUntil(timeout: 0.4) {
                var value: CFTypeRef?
                guard AXUIElementCopyAttributeValue(container, attribute as CFString, &value) == .success,
                      let members = value as? [AXUIElement] else { return false }
                return members.contains { CFEqual($0, row) }
            }
            return verified ? .verified : .delivered
        }
        return .notApplied
    }

    /// 行所属的 outline / table：AXRow 可能隔着 AXGroup 之类的中间层。
    private func rowSelectionContainer(of row: AXUIElement) -> AXUIElement? {
        var current = row
        for _ in 0..<4 {
            guard let parent = copyParent(of: current) else { return nil }
            let role = stringValue(of: parent, attribute: kAXRoleAttribute)
            if role == kAXOutlineRole as String || role == kAXTableRole as String {
                return parent
            }
            current = parent
        }
        return nil
    }

    /// 写属性并只回答"写入有没有发出去"：只有 attributeUnsupported 这类错误能证明没生效，
    /// `.failure` / `.cannotComplete` 可能是应用已经执行却答错了码，按已投递处理，由调用方读回核实。
    private func writeAttribute(
        named attribute: String, value: CFTypeRef, on element: AXUIElement
    ) throws -> AccessibilityWriteDelivery {
        try requireUsableComputerUseSession()
        let result = AXUIElementSetAttributeValue(element, attribute as CFString, value)
        return accessibilityWriteProvesNothingApplied(result) ? .notApplied : .delivered
    }

    /// 每 5 ms 检查一次，直到条件成立或超时。不受 OPEN_COMPUTER_USE_ACTION_READ_BACK 影响：
    /// 读回是动作本身的核实，不是给模型看的快照。
    private func pollUntil(timeout: TimeInterval, _ condition: () -> Bool) -> Bool {
        let deadline = ProcessInfo.processInfo.systemUptime + timeout
        while true {
            if condition() { return true }
            guard ProcessInfo.processInfo.systemUptime < deadline else { return false }
            Thread.sleep(forTimeInterval: 0.005)
        }
    }

    private func selectableListItem(containing element: AXUIElement) -> (list: AXUIElement, item: AXUIElement)? {
        var current = element
        var directChild = element

        for _ in 0..<8 {
            guard let parent = copyParent(of: current) else {
                return nil
            }

            if stringValue(of: parent, attribute: kAXRoleAttribute) == kAXListRole as String,
               isSettable(element: parent, attribute: kAXSelectedChildrenAttribute)
            {
                return (parent, directChild)
            }

            directChild = parent
            current = parent
        }

        return nil
    }

    private func performAXClickSequence(
        on record: ElementRecord,
        snapshot: AppSnapshot,
        button: MouseButtonKind,
        clickCount: Int,
        includeNearbyHitTesting: Bool,
        allowActivationFallback: Bool,
        clickPoint: CGPoint? = nil
    ) throws -> Bool {
        let targetFrame = clickFrame(for: record, snapshot: snapshot)
        let isAtTarget = { (candidate: ElementRecord) in
            isDescendantClickCandidateAtTarget(candidateFrame: candidate.localFrame, clickPoint: clickPoint, targetFrame: targetFrame)
        }
        let preferContainingWebRowAXClick = shouldPreferContainingWebRowAXClick(record, in: snapshot)
        debugClickDecision("record=\(clickDebugDescription(record)) preferContainingWebRowAXClick=\(preferContainingWebRowAXClick)")

        if preferContainingWebRowAXClick,
           try performContainingWebRowClick(for: record, snapshot: snapshot, button: button, clickCount: clickCount)
        {
            pauseBeforeReadBack(0.15)
            return true
        }

        // Selecting a window or sheet index means the root itself, not a button inside it.
        // Skip both descendant and nearby-point searches and use the existing raise path.
        let windowIndexClick = clickPoint == nil && record.element.map {
            canUseActivationOnlyClickFallback(role: stringValue(of: $0, attribute: kAXRoleAttribute))
        } == true
        if !preferContainingWebRowAXClick && !windowIndexClick {
            if try performPreferredClick(on: record, button: button, clickCount: clickCount) {
                debugClickDecision("handled by preferred target \(clickDebugDescription(record))")
                pauseBeforeReadBack(0.15)
                return true
            }

            for candidate in descendantClickCandidates(for: record, snapshot: snapshot) where isAtTarget(candidate) {
                if try performPreferredClick(on: candidate, button: button, clickCount: clickCount) {
                    debugClickDecision("handled by descendant \(clickDebugDescription(candidate))")
                    pauseBeforeReadBack(0.15)
                    return true
                }
            }

            if includeNearbyHitTesting {
                for localPoint in clickActionPoints(for: record, snapshot: snapshot) {
                    guard let hitRecord = try hitTestElement(at: localPoint, in: snapshot) ?? bestElement(containing: localPoint, in: snapshot) else {
                        continue
                    }

                    if !isLikelySyntheticSideAction(hitRecord, in: record),
                       try performPreferredClick(on: hitRecord, button: button, clickCount: clickCount)
                    {
                        debugClickDecision("handled by hit record \(clickDebugDescription(hitRecord))")
                        pauseBeforeReadBack(0.15)
                        return true
                    }

                    if shouldScanDescendantsOfHitRecord(
                        originalFrame: targetFrame,
                        hitFrame: hitRecord.localFrame
                    ) {
                        for candidate in descendantClickCandidates(
                            for: hitRecord,
                            snapshot: snapshot,
                            sideActionScope: record
                        ) where isAtTarget(candidate) {
                            if try performPreferredClick(on: candidate, button: button, clickCount: clickCount) {
                                debugClickDecision("handled by hit descendant \(clickDebugDescription(candidate))")
                                pauseBeforeReadBack(0.15)
                                return true
                            }
                        }
                    }
                }
            }
        }

        guard
            allowActivationFallback,
            !record.isSyntheticText,
            button == .left,
            let element = record.element,
            canUseActivationOnlyClickFallback(role: stringValue(of: element, attribute: kAXRoleAttribute))
        else {
            return false
        }

        if try activateClickTarget(element: element, availableActions: record.rawActions) {
            debugClickDecision("handled by activation fallback \(clickDebugDescription(record))")
            pauseBeforeReadBack(0.15)
            return true
        }

        return false
    }

    private func performAction(named action: String, on element: AXUIElement, availableActions: [String], repeatCount: Int = 1) throws -> Bool {
        guard availableActions.contains(where: { $0.caseInsensitiveCompare(action) == .orderedSame }) else {
            return false
        }

        return try performClickActionSequence(action: action, repeatCount: repeatCount, send: {
            try requireUsableComputerUseSession()
            return AXUIElementPerformAction(element, action as CFString)
        })
    }

    /// 点击文本输入框的语义是把键盘焦点放进去。SwiftUI 的搜索框（Contacts 实测）没有 AXPress，
    /// 只有 AXConfirm / AXShowMenu：按 AXConfirm 等于提交搜索，焦点仍留在列表上，随后 type_text 必然失败。
    /// 所以先设 AXFocused，并核实应用的焦点元素确实换成了它；失败再走原来的动作链。
    private func focusTextEntry(_ element: AXUIElement) throws -> AccessibilityWriteOutcome {
        guard isSettable(element: element, attribute: kAXFocusedAttribute) else { return .notApplied }
        var pid: pid_t = 0
        guard AXUIElementGetPid(element, &pid) == .success else { return .notApplied }
        guard try writeAttribute(named: kAXFocusedAttribute, value: kCFBooleanTrue, on: element) == .delivered else {
            return .notApplied
        }
        // 焦点可能落在字段自己的编辑器上（Preview 的 PDF 表单字段聚焦的是里面的文本区），往上数几层也算。
        let verified = pollUntil(timeout: 0.3) {
            guard let focused = Self.focusedElement(pid: pid) else { return false }
            return self.isElement(element, ancestorOrSelfOf: focused, maximumDepth: 4)
        }
        return verified ? .verified : .delivered
    }

    private func isElement(_ element: AXUIElement, ancestorOrSelfOf candidate: AXUIElement, maximumDepth: Int) -> Bool {
        var current = candidate
        for _ in 0...maximumDepth {
            if CFEqual(current, element) { return true }
            guard let parent = copyParent(of: current) else { return false }
            current = parent
        }
        return false
    }

    static func isTextEntryRole(_ role: String?) -> Bool {
        guard let role else { return false }
        return role == kAXTextFieldRole as String || role == kAXTextAreaRole as String
    }

    private func activateClickTarget(element: AXUIElement, availableActions: [String]) throws -> Bool {
        var activated = false

        if try performAction(named: kAXRaiseAction as String, on: element, availableActions: availableActions) {
            activated = true
        }

        if try setBoolAttribute(named: kAXMainAttribute, on: element) {
            activated = true
        }

        if try setBoolAttribute(named: kAXFocusedAttribute, on: element) {
            activated = true
        }

        return activated
    }

    private func setBoolAttribute(named attribute: String, on element: AXUIElement) throws -> Bool {
        try requireUsableComputerUseSession()
        return try clickAttributeWasSet(AXUIElementSetAttributeValue(element, attribute as CFString, kCFBooleanTrue), attribute: attribute)
    }

    private func isSettable(element: AXUIElement, attribute: String) -> Bool {
        var settable: DarwinBoolean = false
        let result = AXUIElementIsAttributeSettable(element, attribute as CFString, &settable)
        return result == .success && settable.boolValue
    }

    private func isSettableForSetValue(element: AXUIElement, attribute: String) throws -> Bool {
        var settable = DarwinBoolean(false)
        let result = AXUIElementIsAttributeSettable(element, attribute as CFString, &settable)
        return try setValueAttributeIsSettable(
            result: result,
            settable: settable.boolValue,
            attribute: attribute
        )
    }

    private func bestElement(containing point: CGPoint, in snapshot: AppSnapshot) -> ElementRecord? {
        snapshot.elements.values
            .filter { $0.localFrame?.contains(point) ?? false }
            .sorted { lhs, rhs in
                let lhsPriority = clickPriority(for: lhs)
                let rhsPriority = clickPriority(for: rhs)
                if lhsPriority != rhsPriority {
                    return lhsPriority < rhsPriority
                }

                return frameArea(of: lhs) < frameArea(of: rhs)
            }
            .first
    }

    /// `point` is a window point (the space of `ElementRecord.localFrame`), not a screenshot pixel.
    private func hitTestElement(at point: CGPoint, in snapshot: AppSnapshot) throws -> ElementRecord? {
        let appElement = AXUIElementCreateApplication(snapshot.app.pid)
        let globalPoint = try windowPointToGlobalPoint(snapshot: snapshot, point: point)
        var hitElement: AXUIElement?
        let result = AXUIElementCopyElementAtPosition(appElement, Float(globalPoint.x), Float(globalPoint.y), &hitElement)
        debugClickDecision("hit test window=\(point) screen=\(globalPoint) result=\(result.rawValue)")
        guard result == .success, let hitElement else {
            return nil
        }

        if snapshot.windowBound {
            guard let window = snapshot.windowElement, SnapshotBuilder.belongsToWindow(hitElement, window: window) else {
                return nil
            }
        }
        let rawActions = copyActions(for: hitElement) ?? []
        return ElementRecord(
            index: -1,
            identifier: nil,
            element: hitElement,
            localFrame: localFrame(of: hitElement, windowBounds: snapshot.windowBounds),
            rawActions: rawActions,
            prettyActions: rawActions
        )
    }

    private func clickPriority(for record: ElementRecord) -> Int {
        if record.rawActions.contains(where: {
            $0.caseInsensitiveCompare(kAXPressAction as String) == .orderedSame ||
            $0.caseInsensitiveCompare(kAXConfirmAction as String) == .orderedSame ||
            $0.caseInsensitiveCompare(kAXShowMenuAction as String) == .orderedSame ||
            $0.caseInsensitiveCompare(kAXRaiseAction as String) == .orderedSame
        }) {
            return 0
        }

        if let element = record.element,
           isSettable(element: element, attribute: kAXMainAttribute) ||
           isSettable(element: element, attribute: kAXFocusedAttribute) {
            return 1
        }

        return 2
    }

    private func frameArea(of record: ElementRecord) -> CGFloat {
        guard let frame = record.localFrame else {
            return .greatestFiniteMagnitude
        }

        return frame.width * frame.height
    }

    private func localCenter(for record: ElementRecord) -> CGPoint? {
        guard let frame = record.localFrame else {
            return nil
        }

        return CGPoint(x: frame.midX, y: frame.midY)
    }

    private func clickActionPoints(for record: ElementRecord, snapshot: AppSnapshot) -> [CGPoint] {
        guard let frame = clickFrame(for: record, snapshot: snapshot) else {
            return []
        }

        return localClickActionPoints(frame: frame, isSyntheticText: record.isSyntheticText)
    }

    private func descendantClickCandidates(
        for record: ElementRecord,
        snapshot: AppSnapshot,
        sideActionScope: ElementRecord? = nil
    ) -> [ElementRecord] {
        guard let element = record.element else {
            return []
        }

        let sideActionParent = sideActionScope ?? record
        return descendantClickCandidates(of: element, windowBounds: snapshot.windowBounds)
            .filter { candidate in
                !isLikelySyntheticSideAction(candidate, in: sideActionParent)
            }
            .sorted { lhs, rhs in
                let lhsPriority = clickPriority(for: lhs)
                let rhsPriority = clickPriority(for: rhs)
                if lhsPriority != rhsPriority {
                    return lhsPriority < rhsPriority
                }

                return frameArea(of: lhs) < frameArea(of: rhs)
            }
    }

    private func descendantClickCandidates(of element: AXUIElement, windowBounds: CGRect?, depth: Int = 0) -> [ElementRecord] {
        guard depth < 3 else {
            return []
        }

        var results: [ElementRecord] = []
        for child in copyChildren(of: element) {
            let rawActions = copyActions(for: child) ?? []
            results.append(
                ElementRecord(
                    index: -1,
                    identifier: nil,
                    element: child,
                    localFrame: localFrame(of: child, windowBounds: windowBounds),
                    rawActions: rawActions,
                    prettyActions: rawActions
                )
            )
            results.append(contentsOf: descendantClickCandidates(of: child, windowBounds: windowBounds, depth: depth + 1))
        }

        return results
    }

    private func isLikelySyntheticSideAction(_ candidate: ElementRecord, in parent: ElementRecord) -> Bool {
        isLikelySyntheticSideActionCandidate(
            parentFrame: parent.localFrame,
            candidateFrame: candidate.localFrame,
            hasPrimaryAction: hasPrimaryClickAction(candidate),
            labels: accessibilityLabels(for: candidate.element)
        )
    }

    private func hasPrimaryClickAction(_ record: ElementRecord) -> Bool {
        record.rawActions.contains { action in
            action.caseInsensitiveCompare(kAXPressAction as String) == .orderedSame ||
                action.caseInsensitiveCompare(kAXConfirmAction as String) == .orderedSame ||
                action.caseInsensitiveCompare("AXOpen") == .orderedSame ||
                action.caseInsensitiveCompare(kAXShowMenuAction as String) == .orderedSame
        }
    }

    private func shouldPreferContainingWebRowAXClick(_ record: ElementRecord, in snapshot: AppSnapshot) -> Bool {
        guard
            let element = record.element
        else {
            return false
        }

        return shouldPreferContainingWebRowAXClickCandidate(
            role: stringValue(of: element, attribute: kAXRoleAttribute),
            isSyntheticText: record.isSyntheticText,
            hasWebAreaAncestor: hasAncestorRole("AXWebArea", of: element),
            appName: snapshot.app.name,
            bundleIdentifier: snapshot.app.bundleIdentifier
        )
    }

    private func performContainingWebRowClick(
        for record: ElementRecord,
        snapshot: AppSnapshot,
        button: MouseButtonKind,
        clickCount: Int
    ) throws -> Bool {
        guard
            button == .left,
            clickCount <= 1,
            let element = record.element,
            let targetFrame = record.localFrame
        else {
            return false
        }

        var current = element

        for _ in 0..<6 {
            guard let parent = copyParent(of: current) else {
                return false
            }

            let rawActions = copyActions(for: parent) ?? []
            let candidate = ElementRecord(
                index: -1,
                identifier: nil,
                element: parent,
                localFrame: localFrame(of: parent, windowBounds: snapshot.windowBounds),
                rawActions: rawActions,
                prettyActions: rawActions
            )

            if isLikelyContainingWebRowAction(targetFrame: targetFrame, candidate: candidate),
               !isLikelySyntheticSideAction(candidate, in: record),
               try performAction(named: kAXPressAction as String, on: parent, availableActions: rawActions)
            {
                debugClickDecision("handled by containing web row \(clickDebugDescription(candidate))")
                return true
            }

            current = parent
        }

        return false
    }

    private func isLikelyContainingWebRowAction(
        targetFrame: CGRect,
        candidate: ElementRecord
    ) -> Bool {
        isLikelyContainingRowActionFrame(
            targetFrame: targetFrame,
            candidateFrame: candidate.localFrame,
            hasPrimaryAction: hasPrimaryClickAction(candidate)
        )
    }

    private func hasAncestorRole(_ role: String, of element: AXUIElement) -> Bool {
        var current = element

        for _ in 0..<12 {
            guard let parent = copyParent(of: current) else {
                return false
            }

            if stringValue(of: parent, attribute: kAXRoleAttribute) == role {
                return true
            }

            current = parent
        }

        return false
    }

    private func accessibilityLabels(for element: AXUIElement?) -> [String] {
        guard let element else {
            return []
        }

        return [
            kAXTitleAttribute as String,
            kAXDescriptionAttribute as String,
            kAXHelpAttribute as String,
            kAXValueAttribute as String,
            "AXIdentifier"
        ].compactMap { attribute in
            stringValue(of: element, attribute: attribute)
        }
    }

    private func requireCurrentTextFocus(_ element: AXUIElement, pid: pid_t) throws {
        try requireUsableComputerUseSession()
        guard let current = Self.focusedElement(pid: pid), CFEqual(element, current) else {
            throw ComputerUseError.stateUnavailable("type_text focus changed before input. Read the app state and try again.")
        }
    }

    private func selectedRange(of element: AXUIElement) -> CFRange? {
        var raw: CFTypeRef?
        var range = CFRange()
        guard AXUIElementCopyAttributeValue(element, kAXSelectedTextRangeAttribute as CFString, &raw) == .success,
              let raw, CFGetTypeID(raw) == AXValueGetTypeID(),
              AXValueGetType(raw as! AXValue) == .cfRange,
              AXValueGetValue(raw as! AXValue, .cfRange, &range) else { return nil }
        return range
    }

    private func typeTextUsingAccessibility(_ text: String, on element: AXUIElement, pid: pid_t) throws -> Bool {
        if isSecureTextField(subrole: stringValue(of: element, attribute: kAXSubroleAttribute)) { return false }
        let attribute: String
        let value: String
        var caret: Int?
        // SelectedText preserves the selection/caret and rich text. It can be
        // writable even when replacing the entire AXValue is not supported.
        if isSettable(element: element, attribute: kAXSelectedTextAttribute) {
            attribute = kAXSelectedTextAttribute
            value = text
        } else {
            let valueWritable = isSettable(element: element, attribute: kAXValueAttribute)
            let rangeWritable = isSettable(element: element, attribute: kAXSelectedTextRangeAttribute)
            let originalValue = stringValue(of: element, attribute: kAXValueAttribute)
            let currentSelection = selectedRange(of: element)
            if inputFallbackDebugEnabled(environment: ProcessInfo.processInfo.environment) {
                fputs("[open-computer-use] type_text value_writable=\(valueWritable) range_writable=\(rangeWritable) value_readable=\(originalValue != nil) selection_readable=\(currentSelection != nil)\n", stderr)
            }
            guard valueWritable, rangeWritable, let original = originalValue, let selection = currentSelection else { return false }
            // Retain placeholder handling, but never splice a range into a
            // synthesized descendant string that differs from the reported value.
            let editable = editableBaseValue(for: element)
            let base = editable.isEmpty && !normalizeEditablePlaceholderText(original).isEmpty ? editable : original
            guard let replacement = typedTextReplacement(value: base, selection: selection, text: text) else { return false }
            guard stringValue(of: element, attribute: kAXValueAttribute) == original,
                  let current = selectedRange(of: element), current.location == selection.location, current.length == selection.length
            else { throw ComputerUseError.stateUnavailable("type_text text or selection changed before input. Read the app state and try again.") }
            attribute = kAXValueAttribute
            value = replacement.value
            caret = replacement.caret
        }

        try requireCurrentTextFocus(element, pid: pid)
        let result = AXUIElementSetAttributeValue(element, attribute as CFString, value as CFString)
        guard result == .success else {
            // A failed/timed-out write may already have changed the control.
            // Never append or resend the same input through another path.
            throw ComputerUseError.message("type_text AXUIElementSetAttributeValue(\(attribute)) failed with \(result.rawValue). Read the current text before retrying.")
        }
        if let caret {
            try requireCurrentTextFocus(element, pid: pid)
            guard stringValue(of: element, attribute: kAXValueAttribute) == value else {
                throw ComputerUseError.stateUnavailable("type_text value changed after writing; caret was not moved. Read the current text before retrying.")
            }
            var range = CFRange(location: caret, length: 0)
            guard let axRange = AXValueCreate(.cfRange, &range),
                  AXUIElementSetAttributeValue(element, kAXSelectedTextRangeAttribute as CFString, axRange) == .success,
                  let applied = selectedRange(of: element), applied.location == caret, applied.length == 0
            else { throw ComputerUseError.stateUnavailable("type_text wrote the text but could not restore the caret. Read the current text before retrying.") }
        }
        return true
    }

    private func canTypeTextUsingKeyboardFallback(on element: AXUIElement) -> Bool {
        let role = stringValue(of: element, attribute: kAXRoleAttribute)
        let roleDescription = role.flatMap {
            stringValue(of: element, attribute: kAXRoleDescriptionAttribute) ?? humanizedRoleDescription(for: $0)
        }
        return canUseKeyboardTextFallback(
            role: role,
            roleDescription: roleDescription,
            isValueSettable: isSettable(element: element, attribute: kAXValueAttribute)
        )
    }

    private func humanizedRoleDescription(for role: String) -> String {
        if role == kAXTextFieldRole as String {
            return "text field"
        }

        switch role {
        case "AXTextArea", "AXTextView":
            return "text entry area"
        default:
            return ""
        }
    }

    private func editableBaseValue(for element: AXUIElement) -> String {
        let childTextValues = editableDescendantTextValues(in: element)
            .filter { !looksLikeEditablePlaceholder($0) }
        if !childTextValues.isEmpty {
            return childTextValues.joined()
        }

        guard let currentValue = stringValue(of: element, attribute: kAXValueAttribute) else {
            return ""
        }

        let normalizedValue = normalizeEditablePlaceholderText(currentValue)
        if normalizedValue.isEmpty || looksLikeEditablePlaceholder(normalizedValue) {
            return ""
        }

        for attribute in ["AXPlaceholderValue", "AXPlaceholder"] {
            guard let placeholder = stringValue(of: element, attribute: attribute) else {
                continue
            }

            if normalizedValue == normalizeEditablePlaceholderText(placeholder) {
                return ""
            }
        }

        return currentValue
    }

    private func editableDescendantTextValues(in element: AXUIElement, depth: Int = 0) -> [String] {
        guard depth < 4 else {
            return []
        }

        var values: [String] = []
        for child in copyChildren(of: element) {
            if stringValue(of: child, attribute: kAXRoleAttribute) == kAXStaticTextRole as String,
               let value = stringValue(of: child, attribute: kAXValueAttribute)
                    ?? stringValue(of: child, attribute: kAXTitleAttribute)
            {
                let normalized = normalizeEditablePlaceholderText(value)
                if !normalized.isEmpty {
                    values.append(normalized)
                }
            }

            values.append(contentsOf: editableDescendantTextValues(in: child, depth: depth + 1))
        }

        return values
    }

    private func looksLikeEditablePlaceholder(_ value: String) -> Bool {
        let normalized = normalizeEditablePlaceholderText(value)
        return normalized == "沟通时请保持“公开可接受”"
    }

    private func normalizeEditablePlaceholderText(_ value: String) -> String {
        value
            .replacingOccurrences(of: "\u{200B}", with: "")
            .trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private func clickFrame(for record: ElementRecord, snapshot: AppSnapshot) -> CGRect? {
        guard let frame = record.localFrame else {
            return nil
        }

        guard
            !record.isSyntheticText,
            let element = record.element,
            stringValue(of: element, attribute: kAXRoleAttribute) == kAXStaticTextRole as String,
            let rowFrame = containingRowFrame(for: element, textFrame: frame, windowBounds: snapshot.windowBounds)
        else {
            return frame
        }

        return rowFrame
    }

    private func containingRowFrame(for element: AXUIElement, textFrame: CGRect, windowBounds: CGRect?) -> CGRect? {
        let textCenter = CGPoint(x: textFrame.midX, y: textFrame.midY)
        var current = element

        for _ in 0..<4 {
            guard let parent = copyParent(of: current) else {
                return nil
            }

            if let frame = localFrame(of: parent, windowBounds: windowBounds),
               frame.insetBy(dx: -2, dy: -2).contains(textCenter),
               frame.width >= textFrame.width + 40,
               frame.height >= textFrame.height,
               frame.height <= max(textFrame.height * 4, 96)
            {
                return frame
            }

            current = parent
        }

        return nil
    }

    private func copyActions(for element: AXUIElement) -> [String]? {
        var actions: CFArray?
        let result = AXUIElementCopyActionNames(element, &actions)
        guard result == .success else {
            return nil
        }

        return actions as? [String]
    }

    private func copyChildren(of element: AXUIElement) -> [AXUIElement] {
        var value: CFTypeRef?
        let result = AXUIElementCopyAttributeValue(element, kAXChildrenAttribute as CFString, &value)
        guard result == .success, let value else {
            return []
        }

        return value as? [AXUIElement] ?? []
    }

    private func copyParent(of element: AXUIElement) -> AXUIElement? {
        var value: CFTypeRef?
        let result = AXUIElementCopyAttributeValue(element, kAXParentAttribute as CFString, &value)
        guard result == .success, let value else {
            return nil
        }

        return (value as! AXUIElement)
    }

    private func stringValue(of element: AXUIElement, attribute: String) -> String? {
        if (attribute == kAXValueAttribute as String || attribute == kAXSelectedTextAttribute as String),
           isSecureTextField(subrole: stringValue(of: element, attribute: kAXSubroleAttribute)) {
            return nil
        }
        var value: CFTypeRef?
        let result = AXUIElementCopyAttributeValue(element, attribute as CFString, &value)
        guard result == .success, let value else {
            return nil
        }

        return value as? String
    }

    private func localFrame(of element: AXUIElement, windowBounds: CGRect?) -> CGRect? {
        var positionValue: CFTypeRef?
        var sizeValue: CFTypeRef?
        let positionResult = AXUIElementCopyAttributeValue(element, kAXPositionAttribute as CFString, &positionValue)
        let sizeResult = AXUIElementCopyAttributeValue(element, kAXSizeAttribute as CFString, &sizeValue)

        guard
            positionResult == .success,
            sizeResult == .success,
            let positionValue,
            let sizeValue,
            CFGetTypeID(positionValue) == AXValueGetTypeID(),
            CFGetTypeID(sizeValue) == AXValueGetTypeID()
        else {
            return nil
        }

        let positionAXValue = positionValue as! AXValue
        let sizeAXValue = sizeValue as! AXValue
        var position = CGPoint.zero
        var size = CGSize.zero
        guard AXValueGetValue(positionAXValue, .cgPoint, &position), AXValueGetValue(sizeAXValue, .cgSize, &size) else {
            return nil
        }

        return validatedAXFrame(position: position, size: size, windowBounds: windowBounds)
    }

    private func globalPoint(for record: ElementRecord, snapshot: AppSnapshot) throws -> CGPoint? {
        guard let frame = record.localFrame else {
            return nil
        }

        return try windowPointToGlobalPoint(
            snapshot: snapshot,
            point: CGPoint(x: frame.midX, y: frame.midY)
        )
    }

    private func clickPoint(for record: ElementRecord, snapshot: AppSnapshot) -> CGPoint? {
        clickActionPoints(for: record, snapshot: snapshot).first ?? localCenter(for: record)
    }

    private func screenshotToGlobalPoint(snapshot: AppSnapshot, x: Double, y: Double) throws -> CGPoint {
        try windowPointToGlobalPoint(
            snapshot: snapshot,
            point: try screenshotPixelToWindowPointInSnapshot(
                snapshot: snapshot,
                point: CGPoint(x: x, y: y)
            )
        )
    }

    private func screenshotPixelToWindowPointInSnapshot(snapshot: AppSnapshot, point: CGPoint) throws -> CGPoint {
        if snapshot.screenshotData == nil, let note = snapshot.screenshotNote {
            throw ComputerUseError.stateUnavailable(note + "; coordinate input requires a delivered screenshot")
        }
        return screenshotPixelToWindowPoint(
            point,
            screenshotPixelSize: screenshotPixelSize(snapshot: snapshot),
            windowBounds: snapshot.windowBounds
        )
    }

    private func screenshotPixelSize(snapshot: AppSnapshot) -> CGSize? {
        guard
            let screenshotData = snapshot.screenshotData,
            let imageSource = CGImageSourceCreateWithData(screenshotData as CFData, nil),
            let properties = CGImageSourceCopyPropertiesAtIndex(imageSource, 0, nil) as? [CFString: Any],
            let pixelWidth = properties[kCGImagePropertyPixelWidth] as? CGFloat,
            let pixelHeight = properties[kCGImagePropertyPixelHeight] as? CGFloat,
            pixelWidth > 0,
            pixelHeight > 0
        else {
            return nil
        }

        return CGSize(width: pixelWidth, height: pixelHeight)
    }

    private func windowPointToGlobalPoint(snapshot: AppSnapshot, point: CGPoint) throws -> CGPoint {
        guard let windowBounds = snapshot.windowBounds else {
            let appReference = snapshot.app.bundleIdentifier ?? snapshot.app.name
            throw ComputerUseError.stateUnavailable("No window bounds are available for \(appReference). Run get_app_state after bringing the app on screen.")
        }

        return CGPoint(x: windowBounds.minX + point.x, y: windowBounds.minY + point.y)
    }

    private func fixtureIdentifier(at point: CGPoint, snapshot: AppSnapshot) throws -> String {
        let candidates = snapshot.elements.values
            .filter { $0.identifier != nil && ($0.localFrame?.contains(point) ?? false) }
            .sorted { lhs, rhs in
                let lhsArea = (lhs.localFrame?.width ?? 0) * (lhs.localFrame?.height ?? 0)
                let rhsArea = (rhs.localFrame?.width ?? 0) * (rhs.localFrame?.height ?? 0)
                return lhsArea < rhsArea
            }

        guard let identifier = candidates.first?.identifier else {
            throw ComputerUseError.invalidArguments("No fixture element contains coordinate (\(Int(point.x)), \(Int(point.y)))")
        }

        return identifier
    }

    private func visualCursorTarget(for record: ElementRecord, snapshot: AppSnapshot) -> VisualCursorTarget? {
        // The accessibility element is the overlay's only immediate source of
        // truth for the window frame: the window list can keep reporting the
        // pre-move origin for about a second. Queued like the cursor actions, see
        // `makeCursorWindowAnchor`.
        let windowID = snapshot.targetWindowID
        nonisolated(unsafe) let element = snapshot.windowElement
        VisualCursorSupport.performOnMain {
            CursorWindowFrameTracker.register(windowID: windowID, element: element)
        }

        return makeVisualCursorTarget(
            localFrame: record.localFrame,
            windowBounds: snapshot.windowBounds,
            targetWindowID: snapshot.targetWindowID,
            targetWindowLayer: snapshot.targetWindowLayer
        )
    }

    private func fixtureVisualCursorTarget(identifier: String, snapshot: AppSnapshot) -> VisualCursorTarget? {
        let record = snapshot.elements.values.first { $0.identifier == identifier }
        return record.flatMap { visualCursorTarget(for: $0, snapshot: snapshot) }
    }

    private func moveVisualCursor(to target: VisualCursorTarget?) {
        guard let target else {
            return
        }

        VisualCursorSupport.performOnMain {
            SoftwareCursorOverlay.moveCursor(to: target.point, in: target.window, anchor: target.anchor)
        }
    }

    private func settleVisualCursor(at target: VisualCursorTarget?) {
        guard let target else {
            return
        }

        VisualCursorSupport.performOnMain {
            SoftwareCursorOverlay.settle(at: target.point, in: target.window, anchor: target.anchor)
        }
    }

    private func pulseVisualCursor(at target: VisualCursorTarget?, clickCount: Int, mouseButton: MouseButtonKind) {
        guard let target else {
            return
        }

        VisualCursorSupport.performOnMain {
            SoftwareCursorOverlay.pulseClick(
                at: target.point,
                clickCount: clickCount,
                mouseButton: mouseButton,
                in: target.window,
                anchor: target.anchor
            )
        }
    }

    private func debugInputFallback(tool: String, targetDescription: String, snapshot: AppSnapshot) {
        guard inputFallbackDebugEnabled(environment: ProcessInfo.processInfo.environment) else {
            return
        }

        let appReference = snapshot.app.bundleIdentifier ?? snapshot.app.name
        fputs(
            "[open-computer-use] global pointer fallback tool=\(tool) app=\(appReference) target=\(targetDescription)\n",
            stderr
        )
    }

    private func debugClickDecision(_ message: String) {
        guard inputFallbackDebugEnabled(environment: ProcessInfo.processInfo.environment) else {
            return
        }

        fputs("[open-computer-use] click decision \(message)\n", stderr)
    }

    private func clickDebugDescription(_ record: ElementRecord) -> String {
        let role = record.element.flatMap { stringValue(of: $0, attribute: kAXRoleAttribute) } ?? "nil"
        let actions = record.rawActions.joined(separator: ",")
        let frame = record.localFrame.map { "x=\(Int($0.minX)) y=\(Int($0.minY)) w=\(Int($0.width)) h=\(Int($0.height))" } ?? "nil"
        return "index=\(record.index) role=\(role) synthetic=\(record.isSyntheticText) actions=[\(actions)] frame=\(frame)"
    }

    private func integralScrollPageCount(_ pages: Double) -> Int? {
        let rounded = pages.rounded(.toNearestOrAwayFromZero)
        guard abs(pages - rounded) < 0.000001 else {
            return nil
        }
        return max(Int(rounded), 1)
    }

    private func performScrollEvent(
        at point: CGPoint,
        direction: String,
        pages: Double,
        scrollMode: ScrollMode = .line,
        viewportExtent: CGFloat? = nil,
        targetDescription: String,
        snapshot: AppSnapshot
    ) throws {
        guard !snapshot.windowBound else {
            throw ComputerUseError.stateUnavailable("Window-scoped scroll requires an accessibility scroll action on the observed window.")
        }
        let eventPoint = inputEventPoint(fromScreenStatePoint: point)

        if globalPointerFallbacksEnabled(environment: ProcessInfo.processInfo.environment) {
            debugInputFallback(
                tool: "scroll",
                targetDescription: targetDescription,
                snapshot: snapshot
            )
            InputSimulation.prepareAppForGlobalPointerInput(snapshot.app)
            try InputSimulation.scrollGlobally(at: eventPoint, direction: direction, pages: pages, mode: scrollMode, viewportExtent: viewportExtent)
            return
        }

        try InputSimulation.scrollTargeted(at: eventPoint, direction: direction, pages: pages, mode: scrollMode, viewportExtent: viewportExtent, pid: snapshot.app.pid)
    }

    private func performDragEvent(
        from start: CGPoint,
        to end: CGPoint,
        targetDescription: String,
        snapshot: AppSnapshot
    ) throws -> DragDeliveryPath {
        guard !snapshot.windowBound else {
            throw ComputerUseError.stateUnavailable("Drag cannot be addressed to a specific window. Refresh app state without window_id to use drag.")
        }
        let eventStart = inputEventPoint(fromScreenStatePoint: start)
        let eventEnd = inputEventPoint(fromScreenStatePoint: end)
        let path = dragDeliveryPath(environment: ProcessInfo.processInfo.environment)

        switch path {
        case .global:
            debugInputFallback(
                tool: "drag",
                targetDescription: targetDescription,
                snapshot: snapshot
            )
            InputSimulation.prepareAppForGlobalPointerInput(snapshot.app)
            try InputSimulation.dragGlobally(from: eventStart, to: eventEnd)
        case .appPost:
            try InputSimulation.dragTargeted(from: eventStart, to: eventEnd, pid: snapshot.app.pid)
        }

        return path
    }

    private func performNonAXClickFallback(
        at point: CGPoint,
        button: MouseButtonKind,
        clickCount: Int,
        targetDescription: String,
        snapshot: AppSnapshot
    ) throws {
        guard !snapshot.windowBound else {
            throw ComputerUseError.stateUnavailable("Accessibility could not click the observed window. Use click_method 'sky_click' for a window-scoped left click.")
        }
        let eventPoint = inputEventPoint(fromScreenStatePoint: point)

        if globalPointerFallbacksEnabled(environment: ProcessInfo.processInfo.environment) {
            debugInputFallback(
                tool: "click",
                targetDescription: targetDescription,
                snapshot: snapshot
            )
            InputSimulation.prepareAppForGlobalPointerInput(snapshot.app)
            try InputSimulation.clickGlobally(at: eventPoint, button: button, clickCount: clickCount)
            return
        }

        do {
            try InputSimulation.clickTargeted(
                at: eventPoint,
                button: button,
                clickCount: clickCount,
                pid: snapshot.app.pid
            )
            return
        } catch {
            guard globalPointerFallbacksEnabled(environment: ProcessInfo.processInfo.environment) else {
                throw ComputerUseError.message(
                    "click could not be handled through accessibility, and global pointer fallback is disabled. Set OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1 to allow physical-pointer fallback for this process."
                )
            }
        }
    }

    private func performExplicitMouseClick(
        method: ClickMethod,
        at point: CGPoint,
        windowPoint: CGPoint,
        button: MouseButtonKind,
        clickCount: Int,
        targetDescription: String,
        snapshot: AppSnapshot
    ) throws {
        if snapshot.windowBound, method != .skyClick {
            throw ComputerUseError.stateUnavailable("Use click_method 'sky_click' for a mouse event addressed to a specific window.")
        }
        let eventPoint = inputEventPoint(fromScreenStatePoint: point)

        switch method {
        case .appPost:
            debugClickDecision("requested=app_post executed=pid_post target=\(targetDescription)")
            try InputSimulation.clickTargeted(
                at: eventPoint,
                button: button,
                clickCount: clickCount,
                pid: snapshot.app.pid
            )
        case .skyClick:
            guard let windowBounds = snapshot.windowBounds, let windowID = snapshot.targetWindowID else {
                throw ComputerUseError.stateUnavailable(
                    "click_method 'sky_click' requires a current on-screen target window. Run get_app_state again."
                )
            }
            debugClickDecision("requested=sky_click executed=skylight_pid_post target=\(targetDescription)")
            try InputSimulation.clickWithSkyLight(
                at: eventPoint,
                windowPoint: windowPoint,
                windowBounds: windowBounds,
                windowID: windowID,
                clickCount: clickCount,
                pid: snapshot.app.pid
            )
        case .global:
            guard globalPointerFallbacksEnabled(environment: ProcessInfo.processInfo.environment) else {
                throw ComputerUseError.message(
                    "click_method 'global' requires OPEN_COMPUTER_USE_ALLOW_GLOBAL_POINTER_FALLBACKS=1 because it may move the system pointer and change foreground focus"
                )
            }
            debugClickDecision("requested=global executed=global_hid target=\(targetDescription)")
            InputSimulation.prepareAppForGlobalPointerInput(snapshot.app)
            try InputSimulation.clickGlobally(at: eventPoint, button: button, clickCount: clickCount)
        case .auto, .accessibility:
            throw ComputerUseError.message(
                "click_method '\(method.rawValue)' is not a direct mouse event method"
            )
        }
    }

    private func snapshotResult(for snapshot: AppSnapshot, style: SnapshotTextStyle) -> ToolCallResult {
        var content = [ToolResultContentItem.text(snapshot.renderedText(style: style))]
        if let note = snapshot.screenshotNote { content.append(.text(note)) }
        if let screenshotData = snapshot.screenshotData {
            content.append(.screenshotImage(screenshotData))
        }
        return ToolCallResult(content: content)
    }
}
