import CoreGraphics
import XCTest
@testable import OpenComputerUseKit

final class ActionSafetyGuardTests: XCTestCase {
    private let enabledEnv = ["OPEN_COMPUTER_USE_SAFETY_GUARD": "1"]

    func testBlocksDirectRiskyLabelsAndAllowsAfterUserConfirmation() {
        for risky in ["Place Order", "Pay Now", "Delete Account", "Transfer $500", "Send Email", "Sign Out"] {
            let decision = ActionSafetyGuard.evaluateClick(
                targetLabel: risky,
                targetIndex: 1,
                localPoint: CGPoint(x: 50, y: 50),
                candidates: [],
                environment: enabledEnv
            )
            if case .block(let reason, let matched) = decision {
                XCTAssertEqual(matched, risky)
                XCTAssertTrue(reason.contains("confirmed_label"))
            } else {
                XCTFail("Expected block for '\(risky)'")
            }

            // Retrying with confirmed_label allows the action to proceed
            XCTAssertEqual(
                ActionSafetyGuard.evaluateClick(
                    targetLabel: risky,
                    targetIndex: 1,
                    localPoint: CGPoint(x: 50, y: 50),
                    candidates: [],
                    confirmedLabel: risky,
                    environment: enabledEnv
                ),
                .allow
            )
        }
    }

    func testDoesNotFalsePositiveOnBenignPhrasesAndSupportsCustomLocalePattern() {
        for benign in ["Order history", "Sort order", "Address Book", "Reset zoom", "Confirm email", "View Cart"] {
            XCTAssertEqual(
                ActionSafetyGuard.evaluateClick(
                    targetLabel: benign,
                    targetIndex: 1,
                    localPoint: CGPoint(x: 50, y: 50),
                    candidates: [],
                    environment: enabledEnv
                ),
                .allow,
                "Should not block benign label '\(benign)'"
            )
        }

        // Custom pattern enables non-English UIs
        let zhEnv = ["OPEN_COMPUTER_USE_SAFETY_GUARD": "1", "OPEN_COMPUTER_USE_SAFETY_GUARD_PATTERN": "(立即支付|提交订单|删除)"]
        if case .block(_, let matched) = ActionSafetyGuard.evaluateClick(
            targetLabel: "立即支付",
            targetIndex: 1,
            localPoint: CGPoint(x: 10, y: 10),
            candidates: [],
            environment: zhEnv
        ) {
            XCTAssertEqual(matched, "立即支付")
        } else {
            XCTFail("Expected custom locale pattern to block")
        }
    }

    func testResolvesLabelsFromElementIdentityForGetAppStateSnapshots() {
        let record = ElementRecord(
            index: 11,
            identifier: nil,
            element: nil,
            localFrame: CGRect(x: 20, y: 710, width: 360, height: 60),
            role: "AXButton",
            title: nil,
            value: nil,
            rawActions: ["AXPress"],
            prettyActions: ["Press"],
            identity: ElementIdentity(role: "AXButton", subrole: nil, title: "Add Payment Method", description: nil, identifier: nil, value: nil)
        )
        XCTAssertEqual(ActionSafetyGuard.label(of: record), "Add Payment Method")
    }

    func testRiskyUnderCatchesStaleOverlayOverPaymentButtonAndCoordinateClicks() {
        let candidates = [
            SafetyGuardCandidate(index: 10, label: "1 item added · Continue", frame: CGRect(x: 0, y: 700, width: 400, height: 80)),
            SafetyGuardCandidate(index: 11, label: "Add Payment Method", frame: CGRect(x: 20, y: 710, width: 360, height: 60)),
        ]
        // Element click overlapping risky element
        let decision = ActionSafetyGuard.evaluateClick(
            targetLabel: "1 item added · Continue",
            targetIndex: 10,
            localPoint: CGPoint(x: 200, y: 740),
            candidates: candidates,
            environment: enabledEnv
        )
        if case .block(let reason, let matched) = decision {
            XCTAssertEqual(matched, "Add Payment Method")
            XCTAssertTrue(reason.contains("overlaps"))
        } else {
            XCTFail("Expected riskyUnder to block click overlapping 'Add Payment Method'")
        }

        // Coordinate-only click (targetLabel == nil) at same point is also blocked
        let coordDecision = ActionSafetyGuard.evaluateClick(
            targetLabel: nil,
            targetIndex: nil,
            localPoint: CGPoint(x: 200, y: 740),
            candidates: candidates,
            environment: enabledEnv
        )
        if case .block(_, let matched) = coordDecision {
            XCTAssertEqual(matched, "Add Payment Method")
        } else {
            XCTFail("Expected coordinate click over risky button to be blocked")
        }
    }

    func testBlocksPasswordFieldWriteWhenEnabled() {
        let blocked = ActionSafetyGuard.evaluateTextWrite(subrole: "AXSecureTextField", environment: enabledEnv)
        if case .block(let reason, _) = blocked {
            XCTAssertTrue(reason.contains("AXSecureTextField"))
        } else {
            XCTFail("Expected password field write to be blocked")
        }
        XCTAssertEqual(ActionSafetyGuard.evaluateTextWrite(subrole: "AXSearchField", environment: enabledEnv), .allow)
    }

    func testClickSchemaExposesConfirmedLabelParameter() throws {
        let tools = Dictionary(uniqueKeysWithValues: ToolDefinitions.all.map { ($0.name, $0) })
        let click = try XCTUnwrap(tools["click"])
        let props = click.inputSchema["properties"] as? [String: [String: Any]] ?? [:]
        XCTAssertNotNil(props["confirmed_label"])
    }
}
