//go:build !mygo_nowebview || ios || android || js

package mygo

// webViewBuilt tells that windows can show pages. The tag mygo_nowebview
// leaves the web engine out of the desktops' backends (webview_off.go),
// and with it what only pages use here; phones keep their pages, and
// browsers have no backend of windows to leave out.
const webViewBuilt = true
