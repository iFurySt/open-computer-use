import CoreGraphics
import Foundation

let openAndSavePanelServiceBundleID = "com.apple.appkit.xpc.openAndSavePanelService"

struct BlockingModalOverlay: Equatable, Sendable {
    let windowID: CGWindowID
    let ownerPID: pid_t
    let ownerName: String
    let layer: Int
    let bounds: CGRect
    let isOpenSavePanelService: Bool
}

func isOpenSavePanelServiceOwner(bundleIdentifier: String?, ownerName: String?) -> Bool {
    if let bundleIdentifier,
       bundleIdentifier.caseInsensitiveCompare(openAndSavePanelServiceBundleID) == .orderedSame {
        return true
    }
    guard let ownerName = ownerName?.trimmingCharacters(in: .whitespacesAndNewlines), !ownerName.isEmpty else {
        return false
    }
    let lower = ownerName.lowercased()
    return lower == "open and save panel service" || lower.contains("openandsavepanelservice")
}

/// Inspects on-screen windows stacked above `aboveWindowID` to detect an unexposed
/// native Open/Save XPC panel or higher-layer same-app modal sheet overlapping the
/// observed window. Normal layer-0 sibling windows of the same app are never flagged.
func findBlockingModalWindow(
    aboveWindowID: CGWindowID,
    windowBounds: CGRect,
    targetLayer: Int,
    appPID: pid_t,
    ownPID: pid_t = ProcessInfo.processInfo.processIdentifier,
    windowsAbove: [[String: Any]],
    bundleIdentifierForPID: (pid_t) -> String?
) -> BlockingModalOverlay? {
    for info in windowsAbove {
        guard
            let number = info[kCGWindowNumber as String] as? NSNumber,
            let ownerNumber = info[kCGWindowOwnerPID as String] as? NSNumber,
            let layer = info[kCGWindowLayer as String] as? Int,
            let boundsDict = info[kCGWindowBounds as String] as? NSDictionary,
            let bounds = CGRect(dictionaryRepresentation: boundsDict),
            WindowCaptureGeometry.isValid(bounds)
        else {
            continue
        }

        let windowID = CGWindowID(number.uint32Value)
        let ownerPID = pid_t(ownerNumber.int32Value)
        if ownerPID == ownPID || windowID == aboveWindowID {
            continue
        }

        let area = bounds.width * bounds.height
        guard area >= 20_000, bounds.intersects(windowBounds) else {
            continue
        }

        let ownerName = (info[kCGWindowOwnerName as String] as? String) ?? ""
        let bundleID = bundleIdentifierForPID(ownerPID)
        let isOpenSavePanel = isOpenSavePanelServiceOwner(bundleIdentifier: bundleID, ownerName: ownerName)
        let isSameAppHigherLayerSheet = ownerPID == appPID && layer > targetLayer

        if isOpenSavePanel || isSameAppHigherLayerSheet {
            return BlockingModalOverlay(
                windowID: windowID,
                ownerPID: ownerPID,
                ownerName: ownerName.isEmpty ? (bundleID ?? "pid \(ownerPID)") : ownerName,
                layer: layer,
                bounds: bounds,
                isOpenSavePanelService: isOpenSavePanel
            )
        }
    }
    return nil
}

func isBlockingModalStillActive(
    _ modal: BlockingModalOverlay,
    windowsAbove: [[String: Any]]
) -> Bool {
    windowsAbove.contains { info in
        guard let number = info[kCGWindowNumber as String] as? NSNumber else { return false }
        return CGWindowID(number.uint32Value) == modal.windowID
    }
}

func blockingModalSnapshotNote(for modal: BlockingModalOverlay) -> String {
    "Note: a native modal sheet or Open/Save panel (\(modal.ownerName), window_id=\(modal.windowID)) is blocking this window and is not exposed in the app's accessibility tree. Element and background actions against the underlying window are blocked until the modal is dismissed or handled in the foreground."
}

func blockingModalActionRefusalMessage(for modal: BlockingModalOverlay) -> String {
    "A native modal sheet or Open/Save panel (\(modal.ownerName), window_id=\(modal.windowID)) is blocking the observed window and is not exposed in its accessibility tree. Refusing to send input to the underlying window; dismiss or handle the modal first, or refresh get_app_state once it closes."
}
