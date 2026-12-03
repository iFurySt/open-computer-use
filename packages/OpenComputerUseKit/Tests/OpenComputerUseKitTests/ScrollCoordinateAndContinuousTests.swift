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

    func testScrollRejectsHalfCoordinatePairAndMutuallyExclusiveArguments() {
        let dispatcher = ComputerUseToolDispatcher()
        let half = dispatcher.callToolAsResult(
            name: "scroll",
            arguments: ["app": "Finder", "direction": "down", "x": 100]
        )
        XCTAssertTrue(half.isError)
        XCTAssertTrue(half.primaryText?.contains("both x and y") == true)

        let both = dispatcher.callToolAsResult(
            name: "scroll",
            arguments: ["app": "Finder", "direction": "down", "element_index": "1", "x": 100, "y": 200]
        )
        XCTAssertTrue(both.isError)
        XCTAssertTrue(both.primaryText?.contains("not both") == true)
    }

    func testMakeScrollEventsContinuousEmitsPhasedGestureAndScalesToViewport() throws {
        let lineEvents = try InputSimulation.makeScrollEvents(
            at: CGPoint(x: 200, y: 300),
            direction: "down",
            pages: 1.0,
            mode: .line
        )
        XCTAssertEqual(lineEvents.count, 1)
        XCTAssertEqual(lineEvents[0].getIntegerValueField(.scrollWheelEventIsContinuous), 0)
        XCTAssertEqual(lineEvents[0].getIntegerValueField(.scrollWheelEventDeltaAxis1), -12)

        let continuousEvents = try InputSimulation.makeScrollEvents(
            at: CGPoint(x: 200, y: 300),
            direction: "down",
            pages: 0.5,
            mode: .continuous,
            viewportExtent: 1000
        )
        XCTAssertEqual(continuousEvents.count, 3)
        XCTAssertEqual(continuousEvents[0].getIntegerValueField(.scrollWheelEventScrollPhase), 1) // began
        XCTAssertEqual(continuousEvents[1].getIntegerValueField(.scrollWheelEventScrollPhase), 2) // changed
        XCTAssertEqual(continuousEvents[2].getIntegerValueField(.scrollWheelEventScrollPhase), 4) // ended
        XCTAssertEqual(continuousEvents[1].getIntegerValueField(.scrollWheelEventIsContinuous), 1)
        // 1000 * 0.7 * 0.5 = 350
        XCTAssertEqual(continuousEvents[1].getIntegerValueField(.scrollWheelEventPointDeltaAxis1), -350)
    }

    func testPixelScrollDirectionsAndMinimumClamp() {
        XCTAssertEqual(InputSimulation.pixelWheel1(direction: "up", pages: 1), 420)
        XCTAssertEqual(InputSimulation.pixelWheel1(direction: "down", pages: 1, viewportExtent: 800), -560)
        // Small popover (60 px tall) clamps basePerPage to 80 px
        XCTAssertEqual(InputSimulation.pixelWheel1(direction: "down", pages: 1, viewportExtent: 60), -80)
        XCTAssertEqual(InputSimulation.pixelWheel2(direction: "left", pages: 0.5, viewportExtent: 1000), 350)
        XCTAssertEqual(InputSimulation.pixelWheel2(direction: "right", pages: 0.5, viewportExtent: 1000), -350)
    }
}
