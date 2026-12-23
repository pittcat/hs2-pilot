import AppKit
import ApplicationServices

// Independent macOS Accessibility probe: does not talk to Hammerspoon 2.
let args = CommandLine.arguments
let pids: [pid_t] = args.dropFirst().compactMap { pid_t($0) }
var output: [[String: Any]] = []

func stringAttr(_ el: AXUIElement, _ name: String) -> String? {
    var v: CFTypeRef?
    guard AXUIElementCopyAttributeValue(el, name as CFString, &v) == .success else { return nil }
    return v as? String
}

for pid in pids {
    let app = AXUIElementCreateApplication(pid)
    var winsRef: CFTypeRef?
    guard AXUIElementCopyAttributeValue(app, kAXWindowsAttribute as CFString, &winsRef) == .success,
          let wins = winsRef as? [AXUIElement] else { continue }
    for w in wins {
        var posRef: CFTypeRef?
        var sizeRef: CFTypeRef?
        guard AXUIElementCopyAttributeValue(w, kAXPositionAttribute as CFString, &posRef) == .success,
              AXUIElementCopyAttributeValue(w, kAXSizeAttribute as CFString, &sizeRef) == .success else { continue }
        var p = CGPoint.zero
        var s = CGSize.zero
        guard AXValueGetValue(posRef as! AXValue, .cgPoint, &p),
              AXValueGetValue(sizeRef as! AXValue, .cgSize, &s) else { continue }
        let subrole: String? = stringAttr(w, kAXSubroleAttribute as String)
        output.append([
            "pid": Int(pid), "title": stringAttr(w, kAXTitleAttribute as String) ?? "",
            "subrole": subrole ?? "",
            "x": Double(p.x), "y": Double(p.y), "w": Double(s.width), "h": Double(s.height),
        ])
    }
}
let data = try! JSONSerialization.data(withJSONObject: output, options: [])
print(String(data: data, encoding: .utf8)!)
