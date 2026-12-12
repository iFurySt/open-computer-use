import CoreGraphics
import XCTest
@testable import OpenComputerUseKit

final class UISettleDetectorTests: XCTestCase {
    func testSteadyLabelNormalizesClocksAndSearchHintsWhilePreservingNumbers() {
        XCTAssertEqual(
            UISettleDetector.steadyLabel("12:45:03"),
            UISettleDetector.steadyLabel("12:45:04")
        )
        XCTAssertEqual(
            UISettleDetector.steadyLabel("Search 'pizza'"),
            UISettleDetector.steadyLabel("Search 'sushi'")
        )
        // Genuine numeric transitions (pagination, calculator, counters) MUST remain distinct
        XCTAssertNotEqual(
            UISettleDetector.steadyLabel("Page 1"),
            UISettleDetector.steadyLabel("Page 2")
        )
        XCTAssertNotEqual(
            UISettleDetector.steadyLabel("Cart (1)"),
            UISettleDetector.steadyLabel("Cart (2)")
        )
    }

    func testFastTransitionSettlesQuicklyInsteadOfFixedOneSecondSleep() {
        var fakeTime: TimeInterval = 0
        let initial = UISettleDetector.signature(windowTitle: "Inbox", elements: [
            UISettleElementSummary(role: "AXButton", label: "Compose", origin: CGPoint(x: 10, y: 10))
        ])
        let after = UISettleDetector.signature(windowTitle: "New Message", elements: [
            UISettleElementSummary(role: "AXTextField", label: "To", origin: CGPoint(x: 20, y: 40))
        ])

        let outcome = UISettleDetector.waitUntilSettled(
            initialSignature: initial,
            config: UISettleConfig(pollInterval: 0.03, stableDuration: 0.15, noChangeTimeout: 0.50, maxTimeout: 2.50),
            now: { fakeTime },
            sleep: { fakeTime += $0 },
            probe: {
                // UI transitions at 30 ms and holds steady
                return (fakeTime >= 0.03 ? after : initial, false)
            }
        )

        XCTAssertTrue(outcome.changed)
        XCTAssertEqual(outcome.reason, .changedAndStable)
        XCTAssertLessThanOrEqual(outcome.elapsedMs, 210.0)
        print("UISettleDetector fast-transition benchmark: settled in \(outcome.elapsedMs) ms vs 1000 ms fixed CLI sleep (\(String(format: "%.1f", 1000.0 / outcome.elapsedMs))x faster)")
    }

    func testSlowLoadingOverlayWaitsUntilContentArrives() {
        var fakeTime: TimeInterval = 0
        let initial = UISettleDetector.signature(windowTitle: "Search", elements: [])
        let loadingElements = [UISettleElementSummary(role: "AXProgressIndicator", label: "Loading")]
        let loadedElements = [
            UISettleElementSummary(role: "AXStaticText", label: "Result 1", origin: CGPoint(x: 10, y: 100)),
            UISettleElementSummary(role: "AXStaticText", label: "Result 2", origin: CGPoint(x: 10, y: 140)),
        ]
        let loadingSig = UISettleDetector.signature(windowTitle: "Search", elements: loadingElements)
        let loadedSig = UISettleDetector.signature(windowTitle: "Search", elements: loadedElements)

        let outcome = UISettleDetector.waitUntilSettled(
            initialSignature: initial,
            config: UISettleConfig(pollInterval: 0.03, stableDuration: 0.15, noChangeTimeout: 0.50, maxTimeout: 2.50),
            now: { fakeTime },
            sleep: { fakeTime += $0 },
            probe: {
                if fakeTime < 0.45 {
                    return (loadingSig, UISettleDetector.looksLoading(elements: loadingElements))
                }
                return (loadedSig, UISettleDetector.looksLoading(elements: loadedElements))
            }
        )

        XCTAssertTrue(outcome.changed)
        XCTAssertEqual(outcome.reason, .changedAndStable)
        // Must wait past the 450 ms loading screen instead of racing at 150 ms
        XCTAssertGreaterThanOrEqual(outcome.elapsedMs, 600.0)
        XCTAssertLessThan(outcome.elapsedMs, 700.0)
    }

    func testTickingClockDoesNotPreventNoChangeSettle() {
        var fakeTime: TimeInterval = 0
        var tick = 0
        let initial = UISettleDetector.signature(windowTitle: "Clock", elements: [
            UISettleElementSummary(role: "AXStaticText", label: "10:00:00")
        ])

        let outcome = UISettleDetector.waitUntilSettled(
            initialSignature: initial,
            config: UISettleConfig(pollInterval: 0.03, stableDuration: 0.15, noChangeTimeout: 0.30, maxTimeout: 2.50),
            now: { fakeTime },
            sleep: { fakeTime += $0 },
            probe: {
                tick += 1
                let sig = UISettleDetector.signature(windowTitle: "Clock", elements: [
                    UISettleElementSummary(role: "AXStaticText", label: "10:00:\(String(format: "%02d", tick % 60))")
                ])
                return (sig, false)
            }
        )

        XCTAssertFalse(outcome.changed)
        XCTAssertEqual(outcome.reason, .noChangeTimeout)
        XCTAssertLessThanOrEqual(outcome.elapsedMs, 350.0)
    }
}
