package main

// An agent's tabs' state and listening ports, and this machine's
// forwards to them (the daemon owns them: internal/daemon/ports.go). The
// page reads TabState on "tabstate-changed".

import (
	"errors"
	"net/url"
	"strconv"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/wire"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// TabState is what shows on the agent's tabs (the program in front,
// progress, bells) and the ports its programs listen on.
func (s *Service) TabState(agent string) (wire.TabState, error) {
	return s.b.TabState(s.ctx, agent)
}

// Forward forwards one of the agent's ports to this machine's 127.0.0.1:
// your click. It's remembered until you close it.
func (s *Service) Forward(agent string, port int) (wire.TabState, error) {
	return s.b.Forward(s.ctx, agent, port, true)
}

// Unforward closes this machine's forward to one of the agent's ports.
func (s *Service) Unforward(agent string, port int) (wire.TabState, error) {
	return s.b.Forward(s.ctx, agent, port, false)
}

// SetAutoForward writes defaults.forward_ports: auto (true) or ask.
func (s *Service) SetAutoForward(auto bool) error {
	mode := config.ForwardAsk
	if auto {
		mode = config.ForwardAuto
	}
	return s.b.SetForwardPorts(s.ctx, mode)
}

// OpenPort opens a port's URL in the browser: only this machine's
// loopback (what TabState gives), never another address a sandbox named.
func (s *Service) OpenPort(raw string) error {
	if !loopbackURL(raw) {
		return errors.New("only a localhost URL opens from a port")
	}
	return application.Get().Browser.OpenURL(raw)
}

func loopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return false
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
	default:
		return false
	}
	p, err := strconv.Atoi(u.Port())
	return err == nil && p > 0 && p < 65536
}
