import XCTest
@testable import OpenComputerUse
import OpenComputerUseKit

/// A denied `begin` must tell the operator what actually unblocks it. When the
/// Broker latched `awaitingManualUnlock` after a failed locked episode, the
/// recovery is a normal unlock with one observed request — not enable/validate.
final class LockedUseBeginDeniedErrorTests: XCTestCase {
    private func message(_ reply: LockedUseIPCReply) -> String {
        guard case let .stateUnavailable(text) = LockedUseConnection.beginDeniedError(reply) else {
            return XCTUnwrapFailure("expected a stateUnavailable error")
        }
        return text
    }

    func testAwaitingManualUnlockDenialExplainsUnlockRecovery() {
        let reply = LockedUseIPCReply(id: UUID(), result: .denied, phase: .awaitingManualUnlock)
        XCTAssertEqual(message(reply), "Locked Use is latched after a failed locked episode. Unlock the Mac and use it normally once (any Open Computer Use request while unlocked resets it), then retry the locked task.")
    }

    func testIdleDenialKeepsSetupGuidance() {
        let reply = LockedUseIPCReply(id: UUID(), result: .denied, phase: .idle)
        XCTAssertEqual(message(reply), "Locked Use is unavailable. Enable and validate it in Open Computer Use settings.")
    }

    func testActiveDenialAlsoKeepsSetupGuidance() {
        let reply = LockedUseIPCReply(id: UUID(), result: .denied, phase: .active)
        XCTAssertEqual(message(reply), "Locked Use is unavailable. Enable and validate it in Open Computer Use settings.")
    }
}

private func XCTUnwrapFailure(_ reason: String) -> String {
    XCTFail(reason)
    return reason
}
