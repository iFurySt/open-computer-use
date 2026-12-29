import Darwin
import Foundation
import LockedUseNative
import OpenComputerUseKit
import XCTest
@testable import OCULockService

final class BrokerServerAdmissionTests: XCTestCase {
    func testCrossAuditSessionSameUserIsAdmitted() {
        let result = BrokerForwardedClientPolicy.validate(
            clientUserID: 501,
            clientAuditSessionID: 100099,
            agentUserID: 501
        )
        guard case .success = result else { return XCTFail("Expected cross-session same-UID client to be admitted, got \(result)") }
    }

    func testSameAuditSessionSameUserIsAdmitted() {
        let result = BrokerForwardedClientPolicy.validate(
            clientUserID: 501,
            clientAuditSessionID: 100002,
            agentUserID: 501
        )
        guard case .success = result else { return XCTFail("Expected same-session same-UID client to be admitted, got \(result)") }
    }

    func testDifferentUserIsRejected() {
        let result = BrokerForwardedClientPolicy.validate(
            clientUserID: 502,
            clientAuditSessionID: 100002,
            agentUserID: 501
        )
        guard case .failure(.userMismatch) = result else { return XCTFail("Expected userMismatch, got \(result)") }
    }

    func testZeroAuditSessionIsRejected() {
        let result = BrokerForwardedClientPolicy.validate(
            clientUserID: 501,
            clientAuditSessionID: 0,
            agentUserID: 501
        )
        guard case .failure(.auditSessionUnavailable) = result else { return XCTFail("Expected auditSessionUnavailable, got \(result)") }
    }

    func testInspectForwardedSocketExtractsRealAuditTokenAndEnforcesUID() throws {
        var pair: [Int32] = [-1, -1]
        XCTAssertEqual(socketpair(AF_UNIX, SOCK_STREAM, 0, &pair), 0)
        defer {
            Darwin.close(pair[0])
            Darwin.close(pair[1])
        }

        let uid = geteuid()
        let ok = BrokerForwardedClientPolicy.inspectForwardedSocket(pair[0], agentUserID: uid)
        switch ok {
        case let .success(token):
            XCTAssertEqual(token.count, 32)
        case let .failure(error):
            XCTFail("Expected same-UID socket to pass inspection, got \(error)")
        }

        let mismatch = BrokerForwardedClientPolicy.inspectForwardedSocket(pair[0], agentUserID: uid &+ 1)
        XCTAssertEqual(mismatch, .failure(.userMismatch))
    }

    func testRejectedForwardedClientReceivesDeniedFrameInsteadOfEPIPE() throws {
        var channel: [Int32] = [-1, -1]
        var clientPair: [Int32] = [-1, -1]
        XCTAssertEqual(socketpair(AF_UNIX, SOCK_STREAM, 0, &channel), 0)
        XCTAssertEqual(socketpair(AF_UNIX, SOCK_STREAM, 0, &clientPair), 0)
        defer {
            Darwin.close(channel[0]); Darwin.close(channel[1])
            Darwin.close(clientPair[0]); Darwin.close(clientPair[1])
        }
        try LockedUseIPCSocket.configure(channel[0])
        try LockedUseIPCSocket.configure(channel[1])

        // Client forwards a peer descriptor and immediately writes `.begin`
        // (matching LockedUseIPCClient.init + request(.begin) timing).
        XCTAssertEqual(ocu_send_peer_socket(channel[0], clientPair[0]), 0)
        let beginMessage = LockedUseIPCMessage(
            operation: .begin,
            session: LockedUseSession(state: .locked, userID: geteuid(), auditSessionID: 100002)
        )
        let encodedBegin = try LockedUseIPCFrame.encode(beginMessage)
        try LockedUseIPCSocket.writeAll(encodedBegin, descriptor: channel[0])

        // Server receives forwarded fd and rejects it due to UID mismatch, but
        // keeps the channel open to answer the follow-up `.begin` with `.denied`.
        let receivedFD = ocu_receive_peer_socket(channel[1])
        XCTAssertGreaterThanOrEqual(receivedFD, 0)
        let inspection = BrokerForwardedClientPolicy.inspectForwardedSocket(receivedFD, agentUserID: geteuid() &+ 1)
        Darwin.close(receivedFD)
        guard case let .failure(rejection) = inspection else {
            return XCTFail("Expected forwarded socket inspection to reject mismatched UID")
        }
        let rejectionDetail = "Forwarded client rejected: \(rejection)"

        // Server reads the queued `.begin` frame and sends a structured `.denied` reply.
        var serverDecoder = LockedUseIPCFrame()
        var buffer = [UInt8](repeating: 0, count: 4096)
        let count = Darwin.read(channel[1], &buffer, buffer.count)
        XCTAssertGreaterThan(count, 0)
        let requestFrames = try serverDecoder.append(Data(buffer.prefix(count)))
        XCTAssertEqual(requestFrames.count, 1)
        let decodedRequest = try JSONDecoder().decode(LockedUseIPCMessage.self, from: requestFrames[0]).validated()
        XCTAssertEqual(decodedRequest.id, beginMessage.id)

        let denied = BrokerForwardedClientPolicy.deniedReply(
            for: decodedRequest,
            phase: .idle,
            detail: rejectionDetail
        )
        try LockedUseIPCSocket.writeAll(try LockedUseIPCFrame.encode(denied), descriptor: channel[1])

        // Client receives a valid `.denied` JSON reply with no EPIPE.
        var clientDecoder = LockedUseIPCFrame()
        let replyCount = Darwin.read(channel[0], &buffer, buffer.count)
        XCTAssertGreaterThan(replyCount, 0)
        let replyFrames = try clientDecoder.append(Data(buffer.prefix(replyCount)))
        XCTAssertEqual(replyFrames.count, 1)
        let reply = try JSONDecoder().decode(LockedUseIPCReply.self, from: replyFrames[0])
        XCTAssertEqual(reply.id, beginMessage.id)
        XCTAssertEqual(reply.result, .denied)
        XCTAssertEqual(reply.detail, "Forwarded client rejected: client user mismatch")
    }
}
