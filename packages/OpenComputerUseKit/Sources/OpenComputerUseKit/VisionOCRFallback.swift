import CoreGraphics
import Foundation
import ImageIO
import Vision

/// Recognized text item from Apple's Vision framework, converted to top-left coordinates.
public struct OCRTextElement: Equatable, Sendable {
    public let text: String
    public let confidence: Float
    /// Pixel bounding box in the image's coordinate space (origin top-left).
    public let pixelBounds: CGRect
    /// Window-local point bounding box (origin top-left of window).
    public let localFrame: CGRect
}

/// In-process Apple Vision OCR fallback for windows with sparse or empty Accessibility trees
/// (canvas apps, games, custom WebViews, or unresponsive native dialogs).
public enum VisionOCRFallback {
    public static let defaultSparseThreshold = 15

    public static func isEnabled(environment: [String: String] = ProcessInfo.processInfo.environment) -> Bool {
        guard let raw = environment["OPEN_COMPUTER_USE_OCR_FALLBACK"]?
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased() else {
            return true
        }
        return !["0", "false", "no", "off"].contains(raw)
    }

    public static func sparseThreshold(environment: [String: String] = ProcessInfo.processInfo.environment) -> Int {
        guard let raw = environment["OPEN_COMPUTER_USE_OCR_SPARSE_THRESHOLD"],
              let value = Int(raw.trimmingCharacters(in: .whitespacesAndNewlines)),
              value >= 0 else {
            return defaultSparseThreshold
        }
        return value
    }

    /// Strips control characters and leading icon glyphs (`•`, `*`, stray non-ASCII symbol before words).
    public static func cleanLabel(_ raw: String, maxLength: Int = 120) -> String {
        var text = raw.unicodeScalars.map { scalar -> String in
            let v = scalar.value
            if v < 0x20 || (v >= 0x7F && v <= 0x9F) || v == 0x2028 || v == 0x2029 {
                return " "
            }
            return String(scalar)
        }.joined()
        text = text.replacingOccurrences(of: "\\s+", with: " ", options: .regularExpression)
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .replacingOccurrences(of: "\"", with: "'")
        // Drop leading bullets/symbols/arrows
        text = text.replacingOccurrences(of: "^[^\\p{L}\\p{N}+(]+", with: "", options: .regularExpression)
        // Drop a lone leading non-ASCII icon glyph followed by whitespace and words
        text = text.replacingOccurrences(of: "^[^\\x00-\\x7F](?=\\s+\\S)\\s+", with: "", options: .regularExpression)
        text = text.trimmingCharacters(in: .whitespacesAndNewlines)
        if text.count > maxLength {
            text = String(text.prefix(maxLength))
        }
        return text
    }

    /// Runs `VNRecognizeTextRequest` in-process on a `CGImage`.
    public static func recognize(
        cgImage: CGImage,
        windowSize: CGSize? = nil,
        recognitionLevel: VNRequestTextRecognitionLevel = .accurate,
        usesLanguageCorrection: Bool = false,
        languages: [String] = ["en-US"],
        minConfidence: Float = 0.25
    ) throws -> (elements: [OCRTextElement], elapsedMs: Double) {
        let started = DispatchTime.now().uptimeNanoseconds
        let width = CGFloat(cgImage.width)
        let height = CGFloat(cgImage.height)
        let targetSize = windowSize ?? CGSize(width: width, height: height)
        let scaleX = width > 0 ? targetSize.width / width : 1
        let scaleY = height > 0 ? targetSize.height / height : 1

        let request = VNRecognizeTextRequest()
        request.recognitionLevel = recognitionLevel
        request.usesLanguageCorrection = usesLanguageCorrection
        request.recognitionLanguages = languages

        let handler = VNImageRequestHandler(cgImage: cgImage, options: [:])
        try handler.perform([request])

        var rawItems: [OCRTextElement] = []
        for observation in request.results ?? [] {
            guard let best = observation.topCandidates(1).first,
                  best.confidence >= minConfidence else { continue }
            let cleaned = cleanLabel(best.string)
            if cleaned.isEmpty { continue }
            if cleaned.count == 1, cleaned.rangeOfCharacter(from: .decimalDigits) == nil { continue }
            if best.confidence < 0.3, cleaned.count <= 2 { continue }

            let box = observation.boundingBox
            let x1 = max(0, (box.minX * width).rounded())
            let x2 = min(width, (box.maxX * width).rounded())
            let y1 = max(0, ((1.0 - box.maxY) * height).rounded())
            let y2 = min(height, ((1.0 - box.minY) * height).rounded())
            let pixelRect = CGRect(x: x1, y: y1, width: max(1, x2 - x1), height: max(1, y2 - y1))
            let localRect = CGRect(
                x: pixelRect.origin.x * scaleX,
                y: pixelRect.origin.y * scaleY,
                width: pixelRect.width * scaleX,
                height: pixelRect.height * scaleY
            )
            rawItems.append(OCRTextElement(
                text: cleaned,
                confidence: best.confidence,
                pixelBounds: pixelRect,
                localFrame: localRect
            ))
        }

        let ordered = orderReadingOrder(rawItems)
        let elapsedMs = Double(DispatchTime.now().uptimeNanoseconds - started) / 1_000_000.0
        return (ordered, (elapsedMs * 10).rounded() / 10)
    }

    public static func recognize(
        imageData: Data,
        windowSize: CGSize? = nil,
        recognitionLevel: VNRequestTextRecognitionLevel = .accurate,
        usesLanguageCorrection: Bool = false,
        languages: [String] = ["en-US"],
        minConfidence: Float = 0.25
    ) throws -> (elements: [OCRTextElement], elapsedMs: Double) {
        guard let source = CGImageSourceCreateWithData(imageData as CFData, nil),
              let cgImage = CGImageSourceCreateImageAtIndex(source, 0, nil) else {
            return ([], 0)
        }
        return try recognize(
            cgImage: cgImage,
            windowSize: windowSize,
            recognitionLevel: recognitionLevel,
            usesLanguageCorrection: usesLanguageCorrection,
            languages: languages,
            minConfidence: minConfidence
        )
    }

    /// Groups recognized text into top-to-bottom rows (within half a line's height) and left-to-right within rows.
    static func orderReadingOrder(_ items: [OCRTextElement]) -> [OCRTextElement] {
        let sortedByY = items.sorted { $0.pixelBounds.midY < $1.pixelBounds.midY }
        var rows: [(y: CGFloat, h: CGFloat, items: [OCRTextElement])] = []
        for item in sortedByY {
            if let lastIndex = rows.indices.last,
               abs(rows[lastIndex].y - item.pixelBounds.midY) <= max(rows[lastIndex].h, item.pixelBounds.height) * 0.5 {
                rows[lastIndex].items.append(item)
            } else {
                rows.append((y: item.pixelBounds.midY, h: max(1, item.pixelBounds.height), items: [item]))
            }
        }
        return rows.flatMap { row in
            row.items.sorted { $0.pixelBounds.midX < $1.pixelBounds.midX }
        }
    }

    /// Augments a sparse AX snapshot with clickable OCR-derived `ElementRecord`s for any text
    /// not already represented in the AX tree.
    static func augmentSparseSnapshot(
        records: inout [Int: ElementRecord],
        treeLines: inout [String],
        screenshotData: Data?,
        windowBounds: CGRect?,
        environment: [String: String] = ProcessInfo.processInfo.environment
    ) -> (added: Int, elapsedMs: Double) {
        guard isEnabled(environment: environment),
              let screenshotData,
              let windowBounds,
              windowBounds.width > 0, windowBounds.height > 0 else {
            return (0, 0)
        }
        let threshold = sparseThreshold(environment: environment)
        let nonMenuElements = records.values.filter { record in
            let role = record.role ?? ""
            return role != "AXMenuBar" && role != "AXMenuBarItem" && role != "AXMenu" && role != "AXMenuItem"
        }
        guard nonMenuElements.count <= threshold else { return (0, 0) }

        guard let result = try? recognize(imageData: screenshotData, windowSize: windowBounds.size),
              !result.elements.isEmpty else {
            return (0, 0)
        }

        let existingLabels: Set<String> = Set(
            nonMenuElements.compactMap { ($0.title ?? $0.value)?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() }
                .filter { !$0.isEmpty }
        )

        var nextIndex = (records.keys.max() ?? -1) + 1
        var addedLines: [String] = []
        var addedCount = 0

        for item in result.elements.prefix(80) {
            let key = item.text.lowercased()
            if existingLabels.contains(key) { continue }
            let index = nextIndex
            nextIndex += 1
            records[index] = ElementRecord(
                index: index,
                identifier: nil,
                element: nil,
                localFrame: item.localFrame,
                role: "AXStaticText",
                title: item.text,
                value: item.text,
                rawActions: [],
                prettyActions: [],
                isSyntheticText: true,
                identity: nil
            )
            addedLines.append("\(index) ocr_text \"\(item.text)\"")
            addedCount += 1
        }

        if addedCount > 0 {
            treeLines.append("[OCR fallback: \(addedCount) text element(s) recognized in \(result.elapsedMs) ms]")
            treeLines.append(contentsOf: addedLines)
        }
        return (addedCount, result.elapsedMs)
    }
}
