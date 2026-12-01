import CoreGraphics
import XCTest
@testable import OpenComputerUseKit

final class ScrollCoordinateAndContinuousTests: XCTestCase {
    func testScrollSchemaAllowsOmittedElementIndexAndSupportsCoordinatesAndMode() throws {
        let tools = Dictionary(uniqueKeysWithValues: ToolDefinitions.all.map { ($0.name, $0) })
        let scroll = try XCTUnwrap(tools["scroll"])
        let required = scroll.inputSchema["required"] as? [String] ?? []
        XCTAssertEqual(Set(required), Set(["app", "direction"]))
        XCTAssertFalse(required.contains("element_index"))

        let props = scroll.inputSchema["properties"] as? [String: [String: Any]] ?? [:]
        XCTAssertNotNil(props["x"])
        XCTAssertNotNil(props["y"])
        XCTAssertNotNil(props["element_index"])
        XCTAssertEqual(props["scroll_mode"]?["enum"] as? [String], ["line", "continuous"])
    }

    func testParseScrollModeDefaultsAndValidates() throws {
        XCTAssertEqual(try parseScrollMode(nil), .line)
        XCTAssertEqual(try parseScrollMode("line"), .line)
        XCTAssertEqual(try parseScrollMode("CONTINUOUS"), .continuous)
        XCTAssertThrowsError(try parseScrollMode("smooth"))
    }

    func testScrollRejectsHalfCoordinatePair() {
        let dispatcher = ComputerUseToolDispatcher()
        let result = dispatcher.callToolAsResult(
            name: "scroll",
            arguments: ["app": "Finder", "direction": "down", "x": 100]
        )
        XCTAssertTrue(result.isError)
        XCTAssertTrue(result.primaryText?.contains("both x and y") == true)
    }

    func testMakeScrollEventContinuousSetsPixelUnitsAndContinuousFlag() throws {
        let lineEvent = try InputSimulation.makeScrollEvent(
            at: CGPoint(x: 200, y: 300),
            direction: "down",
            pages: 1.0,
            mode: .line
        )
        XCTAssertEqual(lineEvent.getIntegerValueField(.scrollWheelEventIsContinuous), 0)
        XCTAssertEqual(lineEvent.getIntegerValueField(.scrollWheelEventDeltaAxis1), -12)

        let continuousEvent = try InputSimulation.makeScrollEvent(
            at: CGPoint(x: 200, y: 300),
            direction: "down",
            pages: 0.5,
            mode: .continuous
        )
        XCTAssertEqual(continuousEvent.getIntegerValueField(.scrollWheelEventIsContinuous), 1)
        XCTAssertEqual(continuousEvent.getIntegerValueField(.scrollWheelEventPointDeltaAxis1), -210)
        XCTAssertEqual(continuousEvent.location.x, 200, accuracy: 0.5)
        XCTAssertEqual(continuousEvent.location.y, 300, accuracy: 0.5)
    }

    func testPixelScrollDirections() {
        XCTAssertEqual(InputSimulation.pixelWheel1(direction: "up", pages: 1), 420)
        XCTAssertEqual(InputSimulation.pixelWheel1(direction: "down", pages: 1), -420)
        XCTAssertEqual(InputSimulation.pixelWheel2(direction: "left", pages: 0.5), 210)
        XCTAssertEqual(InputSimulation.pixelWheel2(direction: "right", pages: 0.5), -210)
    }
}
