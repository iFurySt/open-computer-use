import CoreGraphics
import XCTest
@testable import OpenComputerUseKit

final class ActionSafetyGuardTests: XCTestCase {
    private let enabledEnv = ["OPEN_COMPUTER_USE_SAFETY_GUARD": "1"]

    func testBlocksDirectRiskyLabelsWhenEnabled() {
        for risky in ["Place Order", "Pay Now", "Delete Account", "Transfer $500", "Send Email", "Sign Out"] {
            let decision = ActionSafetyGuard.evaluateClick(
                targetLabel: risky,
                targetIndex: 1,
                localPoint: CGPoint(x: 50, y: 50),
                candidates: [],
                environment: enabledEnv
            )
            if case .block(_, let matched) = decision {
                XCTAssertEqual(matched, risky)
            } else {
                XCTFail("Expected block for '\(risky)'")
            }
        }
    }

    func testAllowsBenignLabelsAndRespectsOptInDefaultOff() {
        XCTAssertEqual(
            ActionSafetyGuard.evaluateClick(
                targetLabel: "View Cart",
                targetIndex: 1,
                localPoint: CGPoint(x: 50, y: 50),
                candidates: [],
                environment: enabledEnv
            ),
            .allow
        )
        XCTAssertEqual(
            ActionSafetyGuard.evaluateClick(
                targetLabel: "Place Order",
                targetIndex: 1,
                localPoint: CGPoint(x: 50, y: 50),
                candidates: [],
                environment: [:]
            ),
            .allow
        )
    }

    func testRiskyUnderCatchesStaleOverlayOverPaymentButton() {
        let candidates = [
            SafetyGuardCandidate(index: 10, label: "1 item added · Continue", frame: CGRect(x: 0, y: 700, width: 400, height: 80)),
            SafetyGuardCandidate(index: 11, label: "Add Payment Method", frame: CGRect(x: 20, y: 710, width: 360, height: 60)),
        ]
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
}
