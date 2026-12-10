import AppKit
import ApplicationServices
import CoreGraphics
import Foundation

/// Metadata describing an on-screen window candidate returned by `CGWindowListCopyWindowInfo`.
public struct BrowserWindowCandidate: Equatable, Sendable {
    public let id: CGWindowID
    public let pid: pid_t
    public let layer: Int
    public let bounds: CGRect

    public init(id: CGWindowID, pid: pid_t, layer: Int, bounds: CGRect) {
        self.id = id
        self.pid = pid
        self.layer = layer
        self.bounds = bounds
    }
}

/// Safe browser window isolation and delayed resize handling for `agent_display`.
///
/// When a URL is opened in an already-running macOS browser via `NSWorkspace.open`,
/// the browser normally opens a new tab in the user's visible window—causing either
/// tab pollution on the user's screen or moving the user's window onto `agent_display`.
/// This helper:
/// 1. Generates an AppleScript command to open a dedicated window for 7 major macOS browsers.
/// 2. Filters post-open `CGWindowID`s strictly by `pid`, `layer == 0`, and minimum standard window size
///    so sheets, popovers, or helper windows are never selected.
/// 3. Retries AX positioning AND sizing (verifying both `kAXPositionAttribute` and `kAXSizeAttribute`)
///    when a newly placed window keeps the main monitor's dimensions on `agent_display`.
public enum AgentDisplayBrowserIsolation {
    /// Bundle identifiers for macOS browsers that support creating an isolated window via AppleScript.
    public static let scriptableBrowserBundleIDs: Set<String> = [
        "com.apple.Safari",
        "com.apple.SafariTechnologyPreview",
        "com.google.Chrome",
        "com.brave.Browser",
        "com.microsoft.edgemac",
        "com.vivaldi.Vivaldi",
        "company.thebrowser.Browser",
    ]

    public static func isScriptableBrowser(bundleID: String?) -> Bool {
        guard let bundleID else { return false }
        return scriptableBrowserBundleIDs.contains(bundleID)
    }

    public static func shouldFitParkedWindow(environment: [String: String] = ProcessInfo.processInfo.environment) -> Bool {
        guard let raw = environment["OPEN_COMPUTER_USE_AGENT_DISPLAY_FIT_WINDOW"]?
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased() else {
            return false
        }
        return ["1", "true", "yes", "on"].contains(raw)
    }

    /// Returns the first newly created top-level window matching `targetPID`, `layer == 0`,
    /// and standard minimum dimensions (`>= 60×60`), ignoring sheets, popovers, and other PIDs.
    public static func newlyCreatedWindowID(
        forPID targetPID: pid_t,
        before: Set<CGWindowID>,
        after: [BrowserWindowCandidate]
    ) -> CGWindowID? {
        after.first { candidate in
            candidate.pid == targetPID
                && candidate.layer == 0
                && candidate.bounds.width >= 60
                && candidate.bounds.height >= 60
                && !before.contains(candidate.id)
        }?.id
    }

    /// Determines whether a window frame on `displayBounds` needs a delayed AX resize retry
    /// (e.g. a window made on a 1512×949 laptop screen kept that size after moving to a 1920×1080 agent display).
    public static func needsResizeRetry(windowFrame: CGRect, displayBounds: CGRect, widthTolerance: CGFloat = 10, heightTolerance: CGFloat = 40) -> Bool {
        windowFrame.width < displayBounds.width - widthTolerance
            || windowFrame.height < displayBounds.height - heightTolerance
    }

    /// Escapes a URL string for safe embedding inside an AppleScript double-quoted literal.
    public static func escapeAppleScriptString(_ raw: String) -> String {
        raw.replacingOccurrences(of: "\\", with: "\\\\")
            .replacingOccurrences(of: "\"", with: "\\\"")
            .replacingOccurrences(of: "\n", with: "")
            .replacingOccurrences(of: "\r", with: "")
    }

    /// Builds an AppleScript snippet that opens `url` in a dedicated window positioned at `bounds`.
    /// For Safari, references the window owning the newly created document rather than blindly using `front window`.
    public static func newWindowAppleScript(bundleID: String, url: URL, bounds: CGRect) -> String? {
        guard isScriptableBrowser(bundleID: bundleID) else { return nil }
        let address = escapeAppleScriptString(url.absoluteString)
        let box = "{\(Int(bounds.minX)), \(Int(bounds.minY)), \(Int(bounds.maxX)), \(Int(bounds.maxY))}"
        switch bundleID {
        case "com.apple.Safari", "com.apple.SafariTechnologyPreview":
            let appName = bundleID == "com.apple.Safari" ? "Safari" : "Safari Technology Preview"
            return """
            tell application "\(appName)"
                set newDoc to make new document with properties {URL:"\(address)"}
                set targetWin to first window whose document is newDoc
                set bounds of targetWin to \(box)
            end tell
            """
        case "com.google.Chrome", "com.brave.Browser", "com.microsoft.edgemac", "com.vivaldi.Vivaldi":
            let appName: String
            switch bundleID {
            case "com.google.Chrome": appName = "Google Chrome"
            case "com.brave.Browser": appName = "Brave Browser"
            case "com.microsoft.edgemac": appName = "Microsoft Edge"
            default: appName = "Vivaldi"
            }
            return """
            tell application "\(appName)"
                set w to make new window
                set URL of active tab of w to "\(address)"
                set bounds of w to \(box)
            end tell
            """
        case "company.thebrowser.Browser":
            return """
            tell application "Arc"
                set w to make new window
                tell w to make new tab with properties {URL:"\(address)"}
                set bounds of w to \(box)
            end tell
            """
        default:
            return nil
        }
    }

    /// Retries positioning AND sizing a window onto `bounds`, verifying both origin and size
    /// before succeeding. Uses injectable closures for deterministic unit testing.
    @discardableResult
    public static func placeAndResizeWindow(
        in bounds: CGRect,
        maxAttempts: Int = 3,
        retryDelay: TimeInterval = 0.15,
        sleep: (TimeInterval) -> Void = { Thread.sleep(forTimeInterval: $0) },
        applyFrame: (CGPoint, CGSize) -> Void,
        readFrame: () -> CGRect?
    ) -> Bool {
        let desiredOrigin = CGPoint(x: bounds.minX, y: bounds.minY)
        let desiredSize = CGSize(width: bounds.width, height: bounds.height)
        for attempt in 0..<max(1, maxAttempts) {
            applyFrame(desiredOrigin, desiredSize)
            if let current = readFrame(),
               bounds.contains(CGPoint(x: current.minX + 1, y: current.minY + 1)),
               !needsResizeRetry(windowFrame: current, displayBounds: bounds) {
                return true
            }
            if attempt + 1 < maxAttempts {
                sleep(retryDelay)
            }
        }
        return false
    }

    /// Convenience AXUIElement overload for `placeAndResizeWindow`.
    @discardableResult
    public static func placeAndResizeWindow(
        _ window: AXUIElement,
        in bounds: CGRect,
        maxAttempts: Int = 3,
        retryDelay: TimeInterval = 0.15
    ) -> Bool {
        placeAndResizeWindow(
            in: bounds,
            maxAttempts: maxAttempts,
            retryDelay: retryDelay,
            applyFrame: { origin, size in
                var mutableOrigin = origin
                if let posVal = AXValueCreate(.cgPoint, &mutableOrigin) {
                    _ = AXUIElementSetAttributeValue(window, kAXPositionAttribute as CFString, posVal)
                }
                var mutableSize = size
                if let sizeVal = AXValueCreate(.cgSize, &mutableSize) {
                    _ = AXUIElementSetAttributeValue(window, kAXSizeAttribute as CFString, sizeVal)
                }
            },
            readFrame: {
                var posRef: CFTypeRef?
                var sizeRef: CFTypeRef?
                guard AXUIElementCopyAttributeValue(window, kAXPositionAttribute as CFString, &posRef) == .success,
                      AXUIElementCopyAttributeValue(window, kAXSizeAttribute as CFString, &sizeRef) == .success,
                      let posRef, let sizeRef,
                      CFGetTypeID(posRef) == AXValueGetTypeID(),
                      CFGetTypeID(sizeRef) == AXValueGetTypeID() else {
                    return nil
                }
                var origin = CGPoint.zero
                var size = CGSize.zero
                guard AXValueGetValue(posRef as! AXValue, .cgPoint, &origin),
                      AXValueGetValue(sizeRef as! AXValue, .cgSize, &size) else {
                    return nil
                }
                return CGRect(origin: origin, size: size)
            }
        )
    }
}
