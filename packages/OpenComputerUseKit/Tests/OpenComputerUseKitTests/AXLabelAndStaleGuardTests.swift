import CoreGraphics
import XCTest
@testable import OpenComputerUseKit

final class AXLabelAndStaleGuardTests: XCTestCase {
    func testSynthesizesLabelForUnnamedPressableControls() {
        let label = AXLabelAndStaleGuard.synthesizeLabelFromTextTree(
            role: "AXCheckBox",
            existingTitle: nil,
            existingLabel: nil,
            descendantTexts: [["Free cancellation"], ["No prepayment needed"]]
        )
        XCTAssertEqual(label, "Free cancellation No prepayment needed")
    }

    func testDoesNotOverrideExistingLabelOrNonPressableRoles() {
        XCTAssertNil(
            AXLabelAndStaleGuard.synthesizeLabelFromTextTree(
                role: "AXButton",
                existingTitle: "Submit",
                existingLabel: nil,
                descendantTexts: [["Ignored"]]
            )
        )
        XCTAssertNil(
            AXLabelAndStaleGuard.synthesizeLabelFromTextTree(
                role: "AXGroup",
                existingTitle: nil,
                existingLabel: nil,
                descendantTexts: [["Not a pressable role"]]
            )
        )
    }

    func testRecordedLabelReadsElementIdentityForGetAppStateSnapshots() {
        let identity = ElementIdentity(
            role: "AXButton",
            subrole: nil,
            title: "Reserve",
            description: "Book room",
            identifier: nil,
            value: nil
        )
        // TreeRenderer populates identity while leaving record.title == nil
        let record = ElementRecord(
            index: 1,
            identifier: nil,
            element: nil,
            localFrame: CGRect(x: 0, y: 0, width: 100, height: 40),
            role: "AXButton",
            title: nil,
            value: nil,
            rawActions: ["AXPress"],
            prettyActions: ["Press"],
            identity: identity
        )
        XCTAssertEqual(AXLabelAndStaleGuard.recordedLabel(of: record), "Reserve")
    }

    func testStaleLabelGuardHandlesTitleAndDescriptionWithoutFalseMismatch() {
        // Matches when expected came from description even if title differs
        XCTAssertNil(AXLabelAndStaleGuard.staleLabelMismatch(expectedLabel: "Book room", liveLabels: ["Reserve", "Book room"]))
        XCTAssertNil(AXLabelAndStaleGuard.staleLabelMismatch(expectedLabel: "Reserve", liveLabels: ["reserve "]))
        XCTAssertNil(AXLabelAndStaleGuard.staleLabelMismatch(expectedLabel: nil, liveLabels: ["Reserve"]))

        let mismatch = AXLabelAndStaleGuard.staleLabelMismatch(expectedLabel: "Reserve", liveLabels: ["Cancel booking"])
        XCTAssertNotNil(mismatch)
        XCTAssertTrue(mismatch?.contains("Reserve") == true)
        XCTAssertTrue(mismatch?.contains("Cancel booking") == true)
    }

    func testWindowChromeButtonClassificationAndEnvToggles() {
        XCTAssertTrue(AXLabelAndStaleGuard.isWindowChromeButton(subrole: "AXCloseButton"))
        XCTAssertTrue(AXLabelAndStaleGuard.isWindowChromeButton(subrole: "AXMinimizeButton"))
        XCTAssertFalse(AXLabelAndStaleGuard.isWindowChromeButton(subrole: "AXButton"))

        XCTAssertTrue(AXLabelAndStaleGuard.staleLabelGuardEnabled(environment: [:]))
        XCTAssertFalse(AXLabelAndStaleGuard.staleLabelGuardEnabled(environment: ["OPEN_COMPUTER_USE_DISABLE_STALE_LABEL_GUARD": "1"]))
        XCTAssertFalse(AXLabelAndStaleGuard.shouldSkipWindowChromeButtons(environment: [:]))
        XCTAssertTrue(AXLabelAndStaleGuard.shouldSkipWindowChromeButtons(environment: ["OPEN_COMPUTER_USE_SKIP_WINDOW_BUTTONS": "1"]))
    }
}
