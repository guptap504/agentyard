module github.com/guptap504/agentyard/desktop

go 1.27.3

require (
	github.com/egoist/mygo v1.0.0-beta.15
	github.com/guptap504/agentyard v0.0.0
	golang.org/x/term v0.49.0
)

require (
	github.com/cloudflare/circl v1.6.2 // indirect
	github.com/coder/websocket v1.8.14 // indirect
	github.com/ebitengine/purego v0.11.1 // indirect
	github.com/go-text/typesetting v0.3.5 // indirect
	golang.org/x/crypto v0.57.0 // indirect
	golang.org/x/image v0.46.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.43.0 // indirect
)

replace github.com/guptap504/agentyard => ../

replace github.com/egoist/mygo => ./third_party/mygo
