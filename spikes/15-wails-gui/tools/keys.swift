// keys <pid> <spec>...: posts key events to one process only (CGEventPostToPid).
// spec: "cmd+1", "ctrl+c", "shift+return", "alt+x", "up", "text:hello", "sleep:200"
import CoreGraphics
import Foundation
let pid = pid_t(CommandLine.arguments[1])!
let codes: [String: CGKeyCode] = [
  "a":0,"s":1,"d":2,"f":3,"h":4,"g":5,"z":6,"x":7,"c":8,"v":9,"b":11,"q":12,"w":13,"e":14,"r":15,"y":16,"t":17,
  "1":18,"2":19,"3":20,"4":21,"6":22,"5":23,"=":24,"9":25,"7":26,"-":27,"8":28,"0":29,"]":30,"o":31,"u":32,"[":33,
  "i":34,"p":35,"return":36,"l":37,"j":38,"'":39,"k":40,";":41,"\\":42,",":43,"/":44,"n":45,"m":46,".":47,
  "tab":48,"space":49,"`":50,"backspace":51,"esc":53,"left":123,"right":124,"down":125,"up":126,
]
let src = CGEventSource(stateID: .hidSystemState)
func post(_ code: CGKeyCode, _ flags: CGEventFlags, _ text: String? = nil) {
  for down in [true, false] {
    let e = CGEvent(keyboardEventSource: src, virtualKey: code, keyDown: down)!
    e.flags = flags
    if let t = text { var u = Array(t.utf16); e.keyboardSetUnicodeString(stringLength: u.count, unicodeString: &u) }
    e.postToPid(pid)
    usleep(8000)
  }
}
for spec in CommandLine.arguments.dropFirst(2) {
  if spec.hasPrefix("sleep:") { usleep(useconds_t(Int(spec.dropFirst(6))! * 1000)); continue }
  if spec.hasPrefix("text:") {
    for ch in spec.dropFirst(5) {
      let s = String(ch)
      if let c = codes[s.lowercased()] { post(c, s != s.lowercased() ? .maskShift : [], s) }
      else if s == " " { post(49, [], " ") } else { post(0, [], s) }
    }
    continue
  }
  var parts = spec.split(separator: "+").map(String.init)
  let key = parts.removeLast()
  var f: CGEventFlags = []
  for m in parts { switch m { case "cmd": f.insert(.maskCommand); case "ctrl": f.insert(.maskControl); case "alt": f.insert(.maskAlternate); case "shift": f.insert(.maskShift); default: break } }
  guard let c = codes[key] else { print("unknown key \(key)"); exit(1) }
  post(c, f)
}
