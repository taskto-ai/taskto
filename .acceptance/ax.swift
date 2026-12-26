import AppKit
import ApplicationServices

let args = Array(CommandLine.arguments.dropFirst())
func get(_ e: AXUIElement, _ a: String) -> AnyObject? { var v: AnyObject?; return AXUIElementCopyAttributeValue(e, a as CFString, &v) == .success ? v : nil }
func kids(_ e: AXUIElement) -> [AXUIElement] { get(e, "AXChildren") as? [AXUIElement] ?? [] }
func role(_ e: AXUIElement) -> String { get(e, "AXRole") as? String ?? "" }
func names(_ e: AXUIElement) -> [String] { ["AXTitle", "AXDescription", "AXValue", "AXHelp"].compactMap { get(e, $0) as? String }.filter { !$0.isEmpty } }
func walk(_ e: AXUIElement, _ depth: Int = 0, _ f: (AXUIElement, Int) -> Void) { if depth > 45 { return }; f(e, depth); for k in kids(e) { walk(k, depth + 1, f) } }
let apps = NSWorkspace.shared.runningApplications.filter { ($0.executableURL?.path ?? "").hasSuffix("/taskto-desktop") }
let roots = apps.map { AXUIElementCreateApplication($0.processIdentifier) }
for r in roots { AXUIElementSetAttributeValue(r, "AXManualAccessibility" as CFString, kCFBooleanTrue); AXUIElementSetAttributeValue(r, "AXEnhancedUserInterface" as CFString, kCFBooleanTrue) }
if !AXIsProcessTrusted() { print("not trusted for accessibility") }
func windows() -> [AXUIElement] { roots.flatMap { get($0, "AXWindows") as? [AXUIElement] ?? [] } }
func label(_ e: AXUIElement) -> String { let own = names(e); if !own.isEmpty { return own.joined(separator: " / ") }; var t: [String] = []; walk(e) { k, _ in if role(k) == "AXStaticText" { t += names(k) } }; return t.joined(separator: " ") }
func isDialog(_ w: AXUIElement) -> Bool { let s = get(w, "AXSubrole") as? String ?? ""; return s == "AXDialog" || s == "AXSystemDialog" || role(w) == "AXSheet" }
func press(_ e: AXUIElement) { let r = AXUIElementPerformAction(e, "AXPress" as CFString); print("clicked", role(e), label(e), r.rawValue) }
func extras() -> [AXUIElement] { roots.compactMap { get($0, "AXExtrasMenuBar") }.flatMap { kids($0 as! AXUIElement) } }
func key(_ code: CGKeyCode, _ flags: CGEventFlags) { for down in [true, false] { let e = CGEvent(keyboardEventSource: nil, virtualKey: code, keyDown: down)!; e.flags = flags; e.post(tap: .cghidEventTap); usleep(80000) } }

switch args.first ?? "" {
case "dump":
  for w in windows() { walk(w) { e, _ in let n = names(e); if !n.isEmpty { print(role(e), "|", n.joined(separator: " / ").prefix(300)) } } }
case "click":
  let wanted = args[1], which = args.count > 2 ? args[2] : "first"
  var found: [AXUIElement] = []
  let all = windows()
  let search = which == "dialog" ? all.filter(isDialog) : all
  for w in search { walk(w) { e, _ in if ["AXButton", "AXLink", "AXTab", "AXRadioButton", "AXMenuItem"].contains(role(e)), label(e) == wanted { found.append(e) } } }
  if let e = which == "first" ? found.first : found.last { press(e) } else { print("not found", wanted, "windows", all.map { "\(get($0, "AXTitle") as? String ?? "") \(get($0, "AXSubrole") as? String ?? "")" }) }
case "focused":
  for r in roots { if let f = get(r, "AXFocusedUIElement") { let e = f as! AXUIElement; print(role(e), label(e)) } }
  for w in windows() where isDialog(w) { if let d = get(w, "AXDefaultButton") { print("default button:", label(d as! AXUIElement)) }; if let c = get(w, "AXCancelButton") { print("cancel button:", label(c as! AXUIElement)) } }
case "type":
  apps.last?.activate(options: [])
  for w in windows() { walk(w) { e, _ in if role(e) == "AXTextField", label(e).contains(args[1]) || (get(e, "AXTitleUIElement").map { label($0 as! AXUIElement).contains(args[1]) } ?? false) {
    AXUIElementSetAttributeValue(e, "AXFocused" as CFString, kCFBooleanTrue); usleep(300000)
    for c in args[2].utf16 { var u = c; for down in [true, false] { let k = CGEvent(keyboardEventSource: nil, virtualKey: 0, keyDown: down)!; k.keyboardSetUnicodeString(stringLength: 1, unicodeString: &u); k.post(tap: .cghidEventTap) }; usleep(15000) }
    print("typed in", label(e)) } } }
case "close":
  for w in windows() where (get(w, "AXTitle") as? String) == args[1] { if let b = get(w, "AXCloseButton") { press(b as! AXUIElement) } }
case "tray", "traymenu":
  for x in extras() {
    print("menu bar item:", names(x), (get(x, "AXPosition")).map { "\($0)" } ?? "")
    if args[0] == "tray" { walk(x) { e, _ in if role(e) == "AXMenuItem" { print("  item", names(e), get(e, "AXEnabled") as? Bool ?? false) } } }
    else {
      AXUIElementPerformAction(x, "AXPress" as CFString); usleep(900000)
      let p = Process(); p.executableURL = URL(fileURLWithPath: "/usr/sbin/screencapture"); p.arguments = ["-x", (ProcessInfo.processInfo.environment["ACC_SHOTS"] ?? "/tmp") + "/menu-\(args[1]).png"]; try? p.run(); p.waitUntilExit()
      var hit: AXUIElement?; walk(x) { e, _ in if role(e) == "AXMenuItem", names(e).contains(where: { $0.hasPrefix(args[1]) }) { hit = e } }
      if let h = hit { press(h) } else { print("no item", args[1]); key(53, []) }
    }
  }
case "key": apps.first?.activate(options: []); usleep(500000); key(12, .maskCommand); print("sent cmd+q")
case "dock":
  let dock = NSWorkspace.shared.runningApplications.first { $0.bundleIdentifier == "com.apple.dock" }!
  walk(AXUIElementCreateApplication(dock.processIdentifier)) { e, _ in if role(e) == "AXDockItem", names(e).contains(where: { $0.hasPrefix("taskto") }) {
    print("dock item", names(e)); AXUIElementPerformAction(e, "AXShowMenu" as CFString); usleep(1200000)
    walk(e) { m, _ in if role(m) == "AXMenuItem" { print("  item", names(m)); if names(m).contains(where: { $0.hasPrefix(args[1]) }) { press(m); exit(0) } } } } }
default: print("usage")
}
