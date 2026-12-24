// Package canvas is an agent's canvas tab: Excalidraw, in a web view.
//
// STUB. It must provide the pane app.Canvas. It replaces CanvasTab.tsx and
// CanvasView.tsx.
//
//   - core.CanvasLoad and CanvasSave; a core.Progress event with
//     progress.OpCanvas says that the agent drew (its tab opens by itself).
//   - The page is served by the app, never from the network, and has no way out:
//     no navigation, no new windows, links through App.OpenLink.
//   - Excalidraw 0.18.1 asks for frames for ever; the spike's canvasdist has the
//     patched build. Free the web view as its tab closes.
//   - Start from MyGo's examples/embed-webview: menus and dialogs draw over it.
//   - The web view gets keys before the window: hand it the app's (App.Key).
package canvas

import (
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// New is the feature.
func New(a *app.App) app.Feature {
	return app.Feature{Name: "canvas", Panes: map[app.Pane]app.PaneOf{app.Canvas: {
		Title: "Canvas", Words: "whiteboard draw excalidraw", Icon: icon.PenTool,
		View: func(agent string) { kit.Placeholder("canvas", "The canvas of "+agent+" will be here.") },
	}}}
}
