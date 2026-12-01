import AppKit
import ApplicationServices
import CoreGraphics
import Foundation

/// Safe browser window isolation and delayed resize handling for `agent_display`.
///
/// When a URL is opened in an already-running macOS browser via `NSWorkspace.open`,
/// the browser normally opens a new tab in the user's visible window—causing either
/// tab pollution on the user's screen or moving the user's window onto `agent_display`.
/// This helper:
/// 1. Generates an AppleScript command to open a dedicated window for 7 major macOS browsers.
/// 2. Diffs pre-existing vs. post-open `CGWindowID`s so only the newly created window is moved.
/// 3. Retries AX sizing when a newly placed window keeps the main monitor's dimensions
///    (macOS can ignore initial resize requests on virtual displays for the first few seconds).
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

    /// Returns the first newly created window ID not present in `before`, or nil if no new window appeared.
    /// Ensures an existing user window is never mistaken for a freshly opened agent window.
    public static func newlyCreatedWindowID(before: Set<CGWindowID>, after: [CGWindowID]) -> CGWindowID? {
        after.first { !before.contains($0) }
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

    /// Builds an AppleScript snippet that opens `url` in a dedicated window positioned at `bounds`
    /// without stealing focus from the user's active browser window.
    public static func newWindowAppleScript(bundleID: String, url: URL, bounds: CGRect) -> String? {
        guard isScriptableBrowser(bundleID: bundleID) else { return nil }
        let address = escapeAppleScriptString(url.absoluteString)
        let box = "{\(Int(bounds.minX)), \(Int(bounds.minY)), \(Int(bounds.maxX)), \(Int(bounds.maxY))}"
        switch bundleID {
        case "com.apple.Safari", "com.apple.SafariTechnologyPreview":
            let appName = bundleID == "com.apple.Safari" ? "Safari" : "Safari Technology Preview"
            return """
            tell application "\(appName)"
                make new document with properties {URL:"\(address)"}
                set bounds of front window to \(box)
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

    /// Retries positioning and sizing an AX window onto `bounds` until it lands or `maxAttempts` is exhausted.
    @discardableResult
    public static func placeAndResizeWindow(
        _ window: AXUIElement,
        in bounds: CGRect,
        maxAttempts: Int = 3,
        retryDelay: TimeInterval = 0.15
    ) -> Bool {
        for _ in 0..<max(1, maxAttempts) {
            var origin = CGPoint(x: bounds.minX, y: bounds.minY)
            if let posVal = AXValueCreate(.cgPoint, &origin) {
                _ = AXUIElementSetAttributeValue(window, kAXPositionAttribute as CFString, posVal)
            }
            var size = CGSize(width: bounds.width, height: bounds.height)
            if let sizeVal = AXValueCreate(.cgSize, &size) {
                _ = AXUIElementSetAttributeValue(window, kAXSizeAttribute as CFString, sizeVal)
            }
            var posRef: CFTypeRef?
            if AXUIElementCopyAttributeValue(window, kAXPositionAttribute as CFString, &posRef) == .success,
               let posRef, CFGetTypeID(posRef) == AXValueGetTypeID() {
                var current = CGPoint.zero
                if AXValueGetValue(posRef as! AXValue, .cgPoint, &current), bounds.contains(current) {
                    return true
                }
            }
            Thread.sleep(forTimeInterval: retryDelay)
        }
        return false
    }
}
