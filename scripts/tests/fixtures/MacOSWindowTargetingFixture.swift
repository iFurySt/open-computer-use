import AppKit

final class Fixture: NSObject {
    let directory = URL(fileURLWithPath: CommandLine.arguments[1], isDirectory: true)
    let a = NSWindow(contentRect: NSRect(x: 100, y: 260, width: 360, height: 220), styleMask: [.titled, .closable], backing: .buffered, defer: false)
    let b = NSWindow(contentRect: NSRect(x: 500, y: 260, width: 360, height: 220), styleMask: [.titled, .closable], backing: .buffered, defer: false)
    let fieldA = NSTextField(string: "alpha")
    let fieldB = NSTextField(string: "bravo")
    var clicksA = 0
    var clicksB = 0
    var timer: Timer?
    var command = ""

    override init() {
        super.init()
        for (window, field, name, action) in [(a, fieldA, "Alpha", #selector(clickA)), (b, fieldB, "Bravo", #selector(clickB))] {
            window.title = "OCU Bind " + name
            window.isReleasedWhenClosed = false
            let button = NSButton(title: name + " target", target: self, action: action)
            button.frame = CGRect(x: 24, y: 80, width: 140, height: 30)
            field.frame = CGRect(x: 24, y: 138, width: 180, height: 30)
            field.setAccessibilityIdentifier(name + "Field")
            window.contentView?.addSubview(button)
            window.contentView?.addSubview(field)
            window.orderFrontRegardless()
        }
        NSApp.activate(ignoringOtherApps: true)
        a.makeKeyAndOrderFront(nil)
        a.makeFirstResponder(fieldA)
        timer = Timer.scheduledTimer(withTimeInterval: 0.03, repeats: true) { [self] _ in tick() }
    }

    @objc func clickA() { clicksA += 1 }
    @objc func clickB() { clicksB += 1 }

    func tick() {
        let next = (try? String(contentsOf: directory.appendingPathComponent("command"), encoding: .utf8)) ?? ""
        if next != command {
            command = next
            if command == "close" { b.close() }
        }
        let data = try! JSONSerialization.data(withJSONObject: [
            "a": fieldA.stringValue, "b": fieldB.stringValue, "key": NSApp.keyWindow?.title ?? "",
            "clicksA": clicksA, "clicksB": clicksB, "visibleB": b.isVisible
        ])
        try? data.write(to: directory.appendingPathComponent("state.json"), options: .atomic)
    }
}
let app = NSApplication.shared
app.setActivationPolicy(.accessory)
let fixture = Fixture()
Timer.scheduledTimer(withTimeInterval: 120, repeats: false) { _ in app.terminate(nil) }
app.run()
