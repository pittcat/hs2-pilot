import AppKit

let app = NSApplication.shared
app.setActivationPolicy(.regular)
let frame1 = NSRect(x: 500, y: 350, width: 760, height: 480)
let frame2 = NSRect(x: 900, y: 450, width: 760, height: 480)
let style: NSWindow.StyleMask = [.titled, .closable, .miniaturizable, .resizable]
let w1 = NSWindow(contentRect: frame1, styleMask: style, backing: .buffered, defer: false)
let w2 = NSWindow(contentRect: frame2, styleMask: style, backing: .buffered, defer: false)
for w in [w1, w2] {
    w.title = "PILOT-SAME-NAME"
    w.isReleasedWhenClosed = false
    w.contentView = NSView(frame: NSRect(x: 0, y: 0, width: 760, height: 480))
}
w1.makeKeyAndOrderFront(nil)
w1.orderFrontRegardless()
w2.orderFrontRegardless()
app.activate(ignoringOtherApps: true)
app.run()
