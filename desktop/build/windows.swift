// Prints the windows of D-Router that are on the screen: layer, width, height.
import CoreGraphics

let all = CGWindowListCopyWindowInfo([.optionOnScreenOnly], kCGNullWindowID) as? [[String: Any]] ?? []
for w in all where w["kCGWindowOwnerName"] as? String == "D-Router" {
    let b = w["kCGWindowBounds"] as? [String: Any] ?? [:]
    print(w["kCGWindowLayer"] ?? "?", b["Width"] ?? "?", b["Height"] ?? "?")
}
