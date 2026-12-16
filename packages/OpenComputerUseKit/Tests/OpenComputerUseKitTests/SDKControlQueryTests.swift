import XCTest
@testable import OpenComputerUseKit

final class SDKControlQueryTests: XCTestCase {
    private func record(_ index: Int, _ role: String, parent: Int? = nil, name: String = "", value: String? = nil) -> ElementRecord {
        ElementRecord(index: index, identifier: nil, element: nil, localFrame: nil, role: role, value: value,
                      rawActions: [], prettyActions: [], isValueSettable: role == "AXTextField", parentIndex: parent, name: name)
    }

    private func query(_ options: [String: Any] = [:]) throws -> SDKControlQuery {
        let params: [String: Any] = ["appSessionId": "mail", "windowId": "42", "selector": ["role": "AXTextField"]]
        return try SDKControlQuery(params.merging(options) { _, new in new })
    }

    func testFiltersIntersectAcrossMultipleLevelsWithoutMatchingSiblings() throws {
        var records = Dictionary(uniqueKeysWithValues: (0..<57).map { ($0, record($0, "AXRow")) })
        records[57] = record(57, "AXWindow")
        records[58] = record(58, "AXTextField", parent: 57, value: "input")
        records[59] = record(59, "AXGroup", parent: 58)
        records[60] = record(60, "AXButton", parent: 59, name: "搜索")
        records[61] = record(61, "AXTextField", parent: 57, value: "input")
        let selector: [String: Any] = [
            "role": "AXTextField", "value": "input", "action": "setValue",
            "hasAncestor": ["role": "AXWindow"], "hasDescendant": ["role": "AXButton", "name": "搜索"]
        ]
        let request = try query(["selector": selector])
        let pages = try SDKControlPages(query: request, records: records, truncation: [], cancellation: SDKCancellation())
        XCTAssertEqual(pages.uniqueID, "58")
        let incomplete = try SDKControlPages(query: request, records: records, truncation: ["depth"], cancellation: SDKCancellation())
        XCTAssertNil(incomplete.uniqueID)
        let cancelled = SDKCancellation()
        cancelled.cancel()
        XCTAssertThrowsError(try request.select(records, cancellation: cancelled)) { error in
            XCTAssertEqual((error as? SDKDomainError)?.code, "CANCELLED")
        }
        records.removeValue(forKey: 59)
        XCTAssertThrowsError(try request.select(records, cancellation: SDKCancellation()))
    }

    func testCursorIsSingleUseAndBoundToScopeBudgetAndSnapshot() throws {
        let request = try query(["limit": 1])
        let records = [0: record(0, "AXTextField"), 1: record(1, "AXTextField")]
        let pages = try SDKControlPages(query: request, records: records, truncation: [], cancellation: SDKCancellation())
        let first = try pages.page(request, snapshotID: "s")
        XCTAssertEqual(first["matchCount"] as? Int, 2)
        XCTAssertNil(pages.uniqueID)
        let cursor = try XCTUnwrap(first["nextCursor"] as? [String: String])
        let next: [String: Any] = ["cursor": cursor, "limit": 1]
        for change: [String: Any] in [["appSessionId": "other"], ["windowId": "43"], ["limit": 2],
                                     ["selector": ["name": "other"]], ["maxTreeNodes": 500]] {
            let altered = try query(next.merging(change) { _, new in new })
            XCTAssertThrowsError(try pages.page(altered, snapshotID: "s"))
        }
        let continuation = try query(next)
        XCTAssertThrowsError(try pages.page(continuation, snapshotID: "foreign"))
        let last = try pages.page(continuation, snapshotID: "s")
        XCTAssertNil(last["nextCursor"])
        XCTAssertEqual((last["matches"] as? [[String: Any]])?.first?["id"] as? String, "1")
        XCTAssertThrowsError(try pages.page(continuation, snapshotID: "s"))
    }

    func testByteBudgetPaginatesThenReportsUnreturnableRecord() throws {
        let request = try query()
        let text = String(repeating: "字", count: 12000)
        let records = [0: record(0, "AXTextField", value: text), 1: record(1, "AXTextField", value: text),
                       2: record(2, "AXTextField", value: text + text)]
        let pages = try SDKControlPages(query: request, records: records, truncation: [], cancellation: SDKCancellation())
        let first = try pages.page(request, snapshotID: "s")
        XCTAssertEqual(first["matchCount"] as? Int, 3)
        XCTAssertEqual(first["incomplete"] as? [String], ["bytes"])
        XCTAssertEqual((first["matches"] as? [[String: Any]])?.count, 1)
        let cursor = try XCTUnwrap(first["nextCursor"] as? [String: String])
        let last = try pages.page(query(["cursor": cursor]), snapshotID: "s")
        XCTAssertNil(last["nextCursor"])
        XCTAssertEqual((last["matches"] as? [[String: Any]])?.count, 1)
    }

    func testMalformedRequestsDoNotWidenTheQueryOrChangeActivation() {
        for invalid: [String: Any] in [
            ["selector": [:]], ["selector": ["hasAncestor": [:]]], ["selector": ["name": 1]],
            ["selector": ["action": "unsupported"]], ["selector": ["hasAncestor": ["hasDescendant": ["name": "x"]]]],
            ["limit": true], ["limit": 101], ["maxTreeNodes": 5001], ["maxTreeDepth": 257],
            ["windowId": ""], ["cursor": ["token": "missing-snapshot"]], ["activation": "allow"], ["includeScreenshot": true]
        ] {
            XCTAssertThrowsError(try query(invalid)) { error in
                XCTAssertEqual((error as? SDKDomainError)?.code, "INVALID_ARGUMENT")
            }
        }
    }
}
