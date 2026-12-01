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

    func testStaleLabelGuardDetectsShiftedElements() {
        XCTAssertNil(AXLabelAndStaleGuard.staleLabelMismatch(expectedLabel: "Reserve", liveLabel: "reserve "))
        XCTAssertNil(AXLabelAndStaleGuard.staleLabelMismatch(expectedLabel: nil, liveLabel: "Reserve"))
        let mismatch = AXLabelAndStaleGuard.staleLabelMismatch(expectedLabel: "Reserve", liveLabel: "Cancel booking")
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
