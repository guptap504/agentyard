// activate <pid>: bring that app (ours) to the front, for key tests.
import AppKit
let pid = pid_t(CommandLine.arguments[1])!
NSRunningApplication(processIdentifier: pid)?.activate(options: [])
