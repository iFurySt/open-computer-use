import CoreGraphics
import Foundation

/// Builds an advisory note using window and display frames in Quartz global coordinates.
func windowDisplayNote(
    windowBounds: CGRect?,
    activeDisplayBounds: [CGRect],
    virtualDisplayEnabled: @autoclosure () -> Bool = false
) -> String? {
    guard let windowBounds, WindowCaptureGeometry.isValid(windowBounds), !activeDisplayBounds.isEmpty else {
        return nil
    }
    guard !activeDisplayBounds.contains(where: { $0.intersects(windowBounds) }) else { return nil }

    let frame = String(format: "x=%.0f, y=%.0f, width=%.0f, height=%.0f",
                       Double(windowBounds.minX), Double(windowBounds.minY),
                       Double(windowBounds.width), Double(windowBounds.height))
    let moveHint = "Move the window onto an active display before relying on element frames."
    let placementHint = virtualDisplayEnabled()
        ? " You can also call get_app_state with window_placement=agent_display."
        : ""

    return """
    --- display note ---
    The target window is outside every active display (\(frame)). Off-display windows may expose a limited accessibility tree, and coordinate actions may not land. \(moveHint)\(placementHint)
    """
}
