package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/browseproxy"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/wire"
)

// browserCall runs a browser tool for caller: in the app, on the user's
// computer, as this only checks it and hands it on (Config.Browse).
func (b *Broker) browserCall(ctx context.Context, caller, method string, params json.RawMessage) (any, error) {
	c := wire.BrowseCall{Agent: config.MainOf(caller), Method: method} // a subagent uses its main agent's browser
	if len(params) > 0 && string(params) != "null" {
		d := json.NewDecoder(bytes.NewReader(params))
		d.DisallowUnknownFields()
		if err := d.Decode(&c.Params); err != nil {
			return nil, toolErr("invalid arguments: %v (%s's schema has the fields)", strings.TrimPrefix(err.Error(), "json: "), method)
		}
	}
	if b.cfg.Browse == nil {
		return nil, toolErr("there's no browser here")
	}
	b.mu.Lock()
	a := b.agents[caller]
	if a == nil || a.spec == nil {
		b.mu.Unlock()
		return nil, toolErr("no local agent %s", caller)
	}
	if c.Any = b.unisolated(a.spec); !c.Any {
		c.Hosts = slices.Clone(a.spec.Egress)
	}
	b.mu.Unlock()
	if method == wire.MethodBrowserOpen {
		u, err := webAddress(c.Params.URL)
		if err != nil {
			return nil, err
		}
		if err := (browseproxy.Rule{Any: c.Any, Hosts: c.Hosts}).Check(u.Hostname()); err != nil {
			return nil, toolErr("%v", err)
		}
		c.Params.URL = u.String()
	}
	r, err := b.cfg.Browse(ctx, c)
	b.browsed(c, err)
	if err != nil {
		return nil, toolErr("%v", err)
	}
	return r, nil
}

// webAddress is the address an agent gave: with no scheme https, or http on
// localhost, as in a browser.
func webAddress(s string) (*url.URL, error) {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "://") {
		host, _, _ := strings.Cut(strings.SplitN(s, "/", 2)[0], ":")
		if browseproxy.Local(host) {
			s = "http://" + s
		} else {
			s = "https://" + s
		}
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" || len(s) > 8000 {
		return nil, toolErr("url must be a web address, like https://example.com/page or localhost:3000")
	}
	return u, nil
}

// browsed records a call: an audit entry (never what was typed), and for a
// page opened a line in Activity.
func (b *Broker) browsed(c wire.BrowseCall, err error) {
	detail := map[string]any{"tool": c.Method}
	did := c.Params.Do
	if c.Method == wire.MethodBrowserOpen {
		u, _ := url.Parse(c.Params.URL)
		u.User, u.RawQuery, u.Fragment = nil, "", ""
		detail["url"] = u.String()
		did = "opened " + u.String() + " in its browser"
	} else if did != "" {
		detail["do"] = did
	}
	if err != nil {
		detail["error"] = err.Error()
	}
	b.mu.Lock()
	b.audit(audit.Entry{Kind: "browser", Agent: c.Agent, Detail: detail})
	b.mu.Unlock()
	if err == nil && c.Method == wire.MethodBrowserOpen {
		b.note(c.Agent, progress.OpBrowser, progress.StepBrowser, did, map[string]any{"url": detail["url"]})
	}
}
