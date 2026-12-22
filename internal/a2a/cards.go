package a2a

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/registry"
)

// Discovery (PLAN.md §4.3). A2A 1.0 has no "list of agents" document: an
// Agent Card describes one agent and the interfaces it's reached on. So
// each mesh agent is an A2A agent of its own, with its card at
// /agents/<name>/.well-known/agent-card.json and its JSON-RPC interface at
// /agents/<name>; and the mesh's card at /.well-known/agent-card.json is
// a router agent at /, with one skill per agent (skill id = the agent's
// name), which routes a message by its metadata.agent. A client that only
// knows the base URL finds every agent from that one card.
//
// Cards are per client: only its peers appear, as a2a_list_peers shows an
// agent only its peers (§4.1). Without a token the mesh card is a stub
// that lists nothing and says how to authenticate; the full one is the
// same URL with the token, or GetExtendedAgentCard.

// ExtensionURI marks the agentyard fields an agent card carries (its
// capabilities.extensions params): state, kind, harness, inbound policy.
const ExtensionURI = "https://github.com/guptap504/agentyard/a2a/agent-state/v1"

var (
	inputModes  = []string{"text/plain", "application/json"}
	outputModes = []string{"text/plain", "application/json"}
)

func security() (a2a.NamedSecuritySchemes, a2a.SecurityRequirementsOptions) {
	return a2a.NamedSecuritySchemes{
		"bearer": a2a.HTTPAuthSecurityScheme{Scheme: "Bearer", Description: "the agentyard A2A token: agentyard a2a token prints it"},
	}, a2a.SecurityRequirementsOptions{
		{"bearer": a2a.SecuritySchemeScopes{}},
	}
}

// localCards are the cards a client may see and reach: its peers on this
// host.
func (s *Server) localCards(c *config.A2AClient) []registry.Card {
	var out []registry.Card
	for _, card := range s.o.Backend.ExternalCards(c.Principal()) {
		if card.Host == nil {
			out = append(out, card)
		}
	}
	return out
}

// agentCard is one agent's A2A card.
func (s *Server) agentCard(base string, c registry.Card) *a2a.AgentCard {
	schemes, reqs := security()
	desc := ""
	if c.Description != nil {
		desc = *c.Description
	}
	if desc == "" {
		desc = fmt.Sprintf("The %s agent of an agentyard mesh (%s).", c.Address, c.Harness)
	}
	return &a2a.AgentCard{
		Name:        c.Address,
		Description: desc,
		Version:     s.o.Version,
		SupportedInterfaces: []*a2a.AgentInterface{
			{URL: base + "/agents/" + c.Address, ProtocolBinding: a2a.TransportProtocolJSONRPC, ProtocolVersion: a2a.Version},
		},
		Capabilities: a2a.AgentCapabilities{
			Streaming: true,
			Extensions: []a2a.AgentExtension{{
				URI:         ExtensionURI,
				Description: "agentyard agent state",
				Params:      agentParams(c),
			}},
		},
		DefaultInputModes:    inputModes,
		DefaultOutputModes:   outputModes,
		Skills:               []a2a.AgentSkill{skill(c, desc)},
		SecuritySchemes:      schemes,
		SecurityRequirements: reqs,
	}
}

func skill(c registry.Card, desc string) a2a.AgentSkill {
	return a2a.AgentSkill{
		ID: c.Address, Name: c.Address, Description: desc,
		Tags:       []string{"agentyard", string(c.Kind), c.Harness},
		InputModes: inputModes, OutputModes: outputModes,
	}
}

func agentParams(c registry.Card) map[string]any {
	p := map[string]any{
		"address": c.Address, "kind": string(c.Kind), "state": string(c.State), "harness": c.Harness,
		"inbound": c.Inbound, "approval_required": c.ApprovalRequired,
	}
	if c.Inbox != nil {
		p["inbox"] = c.Inbox.Total()
	}
	return p
}

// meshCard is the router card: every agent the client may reach, or (c
// nil: no token) none.
func (s *Server) meshCard(base string, c *config.A2AClient) *a2a.AgentCard {
	schemes, reqs := security()
	card := &a2a.AgentCard{
		Name:    "agentyard",
		Version: s.o.Version,
		SupportedInterfaces: []*a2a.AgentInterface{
			{URL: base + "/", ProtocolBinding: a2a.TransportProtocolJSONRPC, ProtocolVersion: a2a.Version},
		},
		Capabilities:         a2a.AgentCapabilities{Streaming: true, ExtendedAgentCard: true},
		DefaultInputModes:    inputModes,
		DefaultOutputModes:   outputModes,
		Skills:               []a2a.AgentSkill{},
		SecuritySchemes:      schemes,
		SecurityRequirements: reqs,
	}
	if c == nil {
		card.Description = "An agentyard mesh of coding agents. Send Authorization: Bearer <token> (agentyard a2a token) to see the agents you may message."
		return card
	}
	cards := s.localCards(c)
	var names []string
	var agents []any
	for _, ac := range cards {
		desc := ""
		if ac.Description != nil {
			desc = *ac.Description
		}
		card.Skills = append(card.Skills, skill(ac, desc))
		names = append(names, ac.Address)
		p := agentParams(ac)
		p["card"] = base + "/agents/" + ac.Address + "/.well-known/agent-card.json"
		p["url"] = base + "/agents/" + ac.Address
		agents = append(agents, p)
	}
	card.Description = fmt.Sprintf("An agentyard mesh of coding agents, as %s sees it: %s. Message one at POST /agents/<name> (its own card is /agents/<name>/.well-known/agent-card.json), or here with metadata.agent set to its name.", c.Principal(), orNone(names))
	if agents == nil {
		agents = []any{}
	}
	card.Capabilities.Extensions = []a2a.AgentExtension{{URI: ExtensionURI, Description: "agentyard agents", Params: map[string]any{"client": c.Principal(), "agents": agents}}}
	return card
}

// serveCard answers GET …/.well-known/agent-card.json.
func (s *Server) serveCard(w http.ResponseWriter, r *http.Request, c *config.A2AClient, agent string, perAgent bool) {
	base := s.baseURL(r)
	var card *a2a.AgentCard
	if !perAgent {
		card = s.meshCard(base, c)
	} else {
		for _, ac := range s.localCards(c) {
			if ac.Address == agent {
				card = s.agentCard(base, ac)
			}
		}
		if card == nil {
			// Not a peer looks the same as no such agent (§4.1).
			http.Error(w, fmt.Sprintf("agentyard a2a: %s has no peer %q (a2a.clients.%s.peers in mesh.yaml)", c.Principal(), agent, c.Name), http.StatusNotFound)
			return
		}
	}
	who := "anonymous"
	if c != nil {
		who = c.Principal()
	}
	s.log.Debug("a2a: agent card", "client", who, "agent", strings.TrimSpace(agent))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(card)
}
