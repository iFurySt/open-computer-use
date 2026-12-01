import AppKit
import CoreGraphics
import XCTest
@testable import OpenComputerUseKit

final class VisionOCRFallbackTests: XCTestCase {
    private let enabledEnv = ["OPEN_COMPUTER_USE_OCR_FALLBACK": "1"]

    override func setUp() {
        super.setUp()
        VisionOCRFallback.clearCache()
    }

    private func renderSyntheticCanvasPNG(labels: [(String, CGPoint)], size: CGSize = CGSize(width: 800, height: 600)) throws -> Data {
        let rep = try XCTUnwrap(NSBitmapImageRep(
            bitmapDataPlanes: nil,
            pixelsWide: Int(size.width),
            pixelsHigh: Int(size.height),
            bitsPerSample: 8,
            samplesPerPixel: 4,
            hasAlpha: true,
            isPlanar: false,
            colorSpaceName: .deviceRGB,
            bytesPerRow: 0,
            bitsPerPixel: 0
        ))
        NSGraphicsContext.saveGraphicsState()
        NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
        NSColor.white.setFill()
        NSBezierPath(rect: NSRect(origin: .zero, size: size)).fill()

        let attrs: [NSAttributedString.Key: Any] = [
            .font: NSFont.systemFont(ofSize: 28, weight: .semibold),
            .foregroundColor: NSColor.black,
        ]
        for (text, point) in labels {
            (text as NSString).draw(at: point, withAttributes: attrs)
        }
        NSGraphicsContext.restoreGraphicsState()
        return try XCTUnwrap(rep.representation(using: .png, properties: [:]))
    }

    func testCleanLabelStripsIconGlyphsAndControlChars() {
        XCTAssertEqual(VisionOCRFallback.cleanLabel("• Wi-Fi Settings"), "Wi-Fi Settings")
        XCTAssertEqual(VisionOCRFallback.cleanLabel("★\tFavorites\nNow"), "Favorites Now")
        XCTAssertEqual(VisionOCRFallback.cleanLabel("Submit \"Order\""), "Submit 'Order'")
    }

    func testOptInDefaultOffAndDeduplicatesAgainstElementIdentityAndCachesResults() throws {
        let png = try renderSyntheticCanvasPNG(labels: [
            ("Dashboard Overview", CGPoint(x: 40, y: 500)),
            ("Export Report", CGPoint(x: 40, y: 380)),
            ("Save Changes", CGPoint(x: 320, y: 260)),
        ])

        // Opt-in: off by default
        var defaultRecords: [Int: ElementRecord] = [:]
        var defaultLines: [String] = []
        let defaultOutcome = VisionOCRFallback.augmentSparseSnapshot(
            records: &defaultRecords,
            treeLines: &defaultLines,
            screenshotData: png,
            windowBounds: CGRect(x: 0, y: 0, width: 800, height: 600),
            environment: [:]
        )
        XCTAssertEqual(defaultOutcome.added, 0)

        // Existing AX element stored only in record.identity (title == nil, like TreeRenderer produces)
        var records: [Int: ElementRecord] = [
            0: ElementRecord(
                index: 0,
                identifier: nil,
                element: nil,
                localFrame: CGRect(x: 40, y: 100, width: 200, height: 40),
                role: "AXButton",
                title: nil,
                value: nil,
                rawActions: ["AXPress"],
                prettyActions: ["Press"],
                identity: ElementIdentity(role: "AXButton", subrole: nil, title: "Export Report", description: nil, identifier: nil, value: nil)
            ),
        ]
        var lines: [String] = []
        let first = VisionOCRFallback.augmentSparseSnapshot(
            records: &records,
            treeLines: &lines,
            screenshotData: png,
            windowBounds: CGRect(x: 0, y: 0, width: 800, height: 600),
            environment: enabledEnv
        )
        let addedOCR = records.values.filter { VisionOCRFallback.isSyntheticOCRRecord($0) }
        let addedTitles = addedOCR.compactMap(\.title)
        XCTAssertFalse(addedTitles.contains("Export Report"), "Should deduplicate against ElementIdentity.name; got \(addedTitles)")
        XCTAssertTrue(addedTitles.contains(where: { $0.contains("Dashboard Overview") }))
        XCTAssertTrue(addedTitles.contains(where: { $0.contains("Save Changes") }))

        // Second call hits SHA-256 cache cleanly
        var cachedRecords: [Int: ElementRecord] = [:]
        var cachedLines: [String] = []
        let cached = VisionOCRFallback.augmentSparseSnapshot(
            records: &cachedRecords,
            treeLines: &cachedLines,
            screenshotData: png,
            windowBounds: CGRect(x: 0, y: 0, width: 800, height: 600),
            environment: enabledEnv
        )
        XCTAssertGreaterThanOrEqual(cached.added, 3)
        XCTAssertLessThan(cached.elapsedMs, max(5.0, first.elapsedMs))
        print("VisionOCRFallback benchmark: uncached=\(first.elapsedMs) ms, cached=\(cached.elapsedMs) ms")
    }

    func testSkipsOCRWhenAXTreeIsRich() throws {
        let png = try renderSyntheticCanvasPNG(labels: [("Hidden", CGPoint(x: 40, y: 300))])
        var records: [Int: ElementRecord] = [:]
        for i in 0..<20 {
            records[i] = ElementRecord(index: i, identifier: nil, element: nil, localFrame: CGRect(x: 0, y: 0, width: 50, height: 20), role: "AXButton", title: "Btn \(i)", rawActions: [], prettyActions: [])
        }
        var lines: [String] = []
        let richOutcome = VisionOCRFallback.augmentSparseSnapshot(
            records: &records,
            treeLines: &lines,
            screenshotData: png,
            windowBounds: CGRect(x: 0, y: 0, width: 800, height: 600),
            environment: enabledEnv
        )
        XCTAssertEqual(richOutcome.added, 0)
    }
}
