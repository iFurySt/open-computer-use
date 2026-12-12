import AppKit
import CoreGraphics
import XCTest
@testable import OpenComputerUseKit

final class ModalOverlayDetectionTests: XCTestCase {
    private func windowDict(
        id: CGWindowID,
        pid: pid_t,
        ownerName: String,
        layer: Int,
        bounds: CGRect
    ) -> [String: Any] {
        [
            kCGWindowNumber as String: NSNumber(value: id),
            kCGWindowOwnerPID as String: NSNumber(value: pid),
            kCGWindowOwnerName as String: ownerName,
            kCGWindowLayer as String: layer,
            kCGWindowBounds as String: bounds.dictionaryRepresentation,
        ]
    }

    func testDetectsOverlappingOpenAndSavePanelServiceWindow() {
        let firefoxBounds = CGRect(x: 100, y: 100, width: 1200, height: 800)
        let pickerBounds = CGRect(x: 250, y: 160, width: 760, height: 500)
        let windowsAbove: [[String: Any]] = [
            windowDict(id: 901, pid: 5002, ownerName: "Open and Save Panel Service", layer: 0, bounds: pickerBounds),
        ]

        let modal = findBlockingModalWindow(
            aboveWindowID: 100,
            windowBounds: firefoxBounds,
            targetLayer: 0,
            appPID: 5001,
            ownPID: 9999,
            windowsAbove: windowsAbove,
            bundleIdentifierForPID: { $0 == 5002 ? openAndSavePanelServiceBundleID : nil }
        )

        XCTAssertEqual(modal?.windowID, 901)
        XCTAssertEqual(modal?.ownerPID, 5002)
        XCTAssertEqual(modal?.isOpenSavePanelService, true)
    }

    func testIgnoresNonOverlappingOpenAndSavePanelServiceWindow() {
        let firefoxBounds = CGRect(x: 100, y: 100, width: 800, height: 600)
        let otherMonitorPicker = CGRect(x: 1800, y: 120, width: 700, height: 500)
        let windowsAbove: [[String: Any]] = [
            windowDict(id: 902, pid: 5002, ownerName: "Open and Save Panel Service", layer: 0, bounds: otherMonitorPicker),
        ]

        let modal = findBlockingModalWindow(
            aboveWindowID: 100,
            windowBounds: firefoxBounds,
            targetLayer: 0,
            appPID: 5001,
            ownPID: 9999,
            windowsAbove: windowsAbove,
            bundleIdentifierForPID: { $0 == 5002 ? openAndSavePanelServiceBundleID : nil }
        )

        XCTAssertNil(modal)
    }

    func testDetectsSameAppHigherLayerModalSheetButIgnoresNormalSiblingWindow() {
        let firefoxBounds = CGRect(x: 100, y: 100, width: 1200, height: 800)
        let siblingBounds = CGRect(x: 140, y: 140, width: 900, height: 700)
        let sheetBounds = CGRect(x: 300, y: 180, width: 640, height: 420)

        let siblingOnly: [[String: Any]] = [
            windowDict(id: 200, pid: 5001, ownerName: "Firefox", layer: 0, bounds: siblingBounds),
        ]
        XCTAssertNil(
            findBlockingModalWindow(
                aboveWindowID: 100,
                windowBounds: firefoxBounds,
                targetLayer: 0,
                appPID: 5001,
                ownPID: 9999,
                windowsAbove: siblingOnly,
                bundleIdentifierForPID: { _ in "org.mozilla.firefox" }
            )
        )

        let withSheet: [[String: Any]] = [
            windowDict(id: 201, pid: 5001, ownerName: "Firefox", layer: 3, bounds: sheetBounds),
        ]
        let modal = findBlockingModalWindow(
            aboveWindowID: 100,
            windowBounds: firefoxBounds,
            targetLayer: 0,
            appPID: 5001,
            ownPID: 9999,
            windowsAbove: withSheet,
            bundleIdentifierForPID: { _ in "org.mozilla.firefox" }
        )
        XCTAssertEqual(modal?.windowID, 201)
        XCTAssertEqual(modal?.isOpenSavePanelService, false)
    }

    func testIgnoresOwnProcessOverlayAndTracksDismissal() {
        let firefoxBounds = CGRect(x: 100, y: 100, width: 1200, height: 800)
        let ownCursorOverlay: [[String: Any]] = [
            windowDict(id: 300, pid: 9999, ownerName: "OpenComputerUse", layer: 25, bounds: CGRect(x: 200, y: 200, width: 300, height: 300)),
        ]
        XCTAssertNil(
            findBlockingModalWindow(
                aboveWindowID: 100,
                windowBounds: firefoxBounds,
                targetLayer: 0,
                appPID: 5001,
                ownPID: 9999,
                windowsAbove: ownCursorOverlay,
                bundleIdentifierForPID: { _ in nil }
            )
        )

        let modal = BlockingModalOverlay(
            windowID: 901,
            ownerPID: 5002,
            ownerName: "Open and Save Panel Service",
            layer: 0,
            bounds: CGRect(x: 250, y: 160, width: 760, height: 500),
            isOpenSavePanelService: true
        )
        let stillOpen = [windowDict(id: 901, pid: 5002, ownerName: "Open and Save Panel Service", layer: 0, bounds: modal.bounds)]
        XCTAssertTrue(isBlockingModalStillActive(modal, windowsAbove: stillOpen))
        XCTAssertFalse(isBlockingModalStillActive(modal, windowsAbove: []))
    }

    func testRenderedTextIncludesModalOverlayNoteAndInputPIDOverride() {
        let app = RunningAppDescriptor(
            name: "Firefox",
            bundleIdentifier: "org.mozilla.firefox",
            pid: 5001,
            runningApplication: NSRunningApplication.current
        )
        var snapshot = AppSnapshot(
            app: app,
            windowTitle: "Upload Page",
            windowBounds: CGRect(x: 0, y: 0, width: 1000, height: 700),
            targetWindowID: 100,
            targetWindowLayer: 0,
            screenshotData: nil,
            mode: .accessibility,
            treeLines: ["\t0 standard window Upload Page"],
            focusedSummary: nil,
            focusedElement: nil,
            selectedText: nil,
            windowElement: nil,
            elements: [:]
        )
        XCTAssertEqual(snapshot.inputPID, 5001)
        XCTAssertFalse(snapshot.renderedText.contains("Open/Save panel"))

        let modal = BlockingModalOverlay(
            windowID: 901,
            ownerPID: 5002,
            ownerName: "Open and Save Panel Service",
            layer: 0,
            bounds: CGRect(x: 100, y: 100, width: 600, height: 400),
            isOpenSavePanelService: true
        )
        snapshot.modalOverlayNote = blockingModalSnapshotNote(for: modal)
        snapshot.inputPIDOverride = 5002

        XCTAssertEqual(snapshot.inputPID, 5002)
        XCTAssertTrue(snapshot.renderedText.contains("window_id=901"))
        XCTAssertTrue(snapshot.renderedText.contains("Open and Save Panel Service"))
    }
}
