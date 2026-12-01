import AppKit
import CoreGraphics
import XCTest
@testable import OpenComputerUseKit

final class VisionOCRFallbackTests: XCTestCase {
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

    func testVisionOCRAugmentsEmptyAXCanvasAndMeasuresWarmLatency() throws {
        let png = try renderSyntheticCanvasPNG(labels: [
            ("Dashboard Overview", CGPoint(x: 40, y: 500)),
            ("Export Report", CGPoint(x: 40, y: 380)),
            ("Cancel", CGPoint(x: 40, y: 260)),
            ("Save Changes", CGPoint(x: 320, y: 260)),
        ])

        // Warm-up run
        let warmUp = try VisionOCRFallback.recognize(imageData: png, windowSize: CGSize(width: 800, height: 600))
        XCTAssertGreaterThanOrEqual(warmUp.elements.count, 4)

        // Measured warm run via augmentSparseSnapshot
        var records: [Int: ElementRecord] = [:]
        var lines: [String] = []
        let outcome = VisionOCRFallback.augmentSparseSnapshot(
            records: &records,
            treeLines: &lines,
            screenshotData: png,
            windowBounds: CGRect(x: 0, y: 0, width: 800, height: 600),
            environment: [:]
        )

        let texts = records.values.compactMap(\.title)
        XCTAssertTrue(texts.contains(where: { $0.contains("Dashboard Overview") }), "Got: \(texts)")
        XCTAssertTrue(texts.contains(where: { $0.contains("Export Report") }), "Got: \(texts)")
        XCTAssertTrue(texts.contains(where: { $0.contains("Save Changes") }), "Got: \(texts)")
        XCTAssertGreaterThanOrEqual(outcome.added, 4)
        XCTAssertTrue(lines.first?.contains("[OCR fallback:") == true)
        print("VisionOCRFallback benchmark: cold=\(warmUp.elapsedMs) ms, warm=\(outcome.elapsedMs) ms, elements=\(outcome.added)")
    }

    func testSkipsOCRWhenAXTreeIsRichOrDisabled() throws {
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
            windowBounds: CGRect(x: 0, y: 0, width: 800, height: 600)
        )
        XCTAssertEqual(richOutcome.added, 0)

        var emptyRecords: [Int: ElementRecord] = [:]
        let disabledOutcome = VisionOCRFallback.augmentSparseSnapshot(
            records: &emptyRecords,
            treeLines: &lines,
            screenshotData: png,
            windowBounds: CGRect(x: 0, y: 0, width: 800, height: 600),
            environment: ["OPEN_COMPUTER_USE_OCR_FALLBACK": "0"]
        )
        XCTAssertEqual(disabledOutcome.added, 0)
    }
}
