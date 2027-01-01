package connectors_test

import (
	"testing"

	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/connectors"
)

const bot = `connector { api = 4, name = "telegram", title = "Telegram", about = "Bots and chats", hosts = { "api.telegram.org" }, sign_in = key { path = "/bot{key}" }, chat = "telegram" }
tool { name = "send_message", about = "Sends a message", run = function() return "" end }`

func withBot(r *uitest.Rig) {
	r.Daemon.Update(func(m *coretest.Mesh) {
		texts := map[string]string{"telegram": bot}
		for k, v := range m.ConnectorTexts {
			texts[k] = v
		}
		m.ConnectorTexts = texts
		m.Connectors = append(m.Connectors[:len(m.Connectors):len(m.Connectors)], connectors.Info{ID: "telegram", Called: "Work bot", Connector: connectors.Connector{Name: "telegram"}})
	})
}

func TestTalk(t *testing.T) {
	r := open(t)
	withBot(r)
	r.Show("home")
	r.Show("connectors")
	r.Until("the bot", func() bool { return r.HasText("Work bot") })
	r.Click("Work bot")
	r.Hasnt("Chat with your agents") // not before it's signed in
	r.Fill("Key", "1:x")
	click(r, "Save")
	r.Until("the chat", func() bool { return r.HasText("Chat with your agents") })
	r.Has("You can write to no agent there yet.", "Agents that may use it themselves")
	r.Hasnt("You can act from there")

	click(r, "Choose who you can write to…")
	r.Until("the agents", func() bool { return r.HasText("0 of 8 chosen") })
	r.Fill("Search the agents", "devbox")
	r.Settle()
	click(r, "Select all")
	r.Fill("Search the agents", "")
	r.Settle()
	click(r, "web")
	r.Has("3 of 8 chosen")
	r.Shots("talk-agents")
	click(r, "Save")
	r.Until("saved", func() bool { return r.HasText("With etl@devbox, infra@devbox and web, and their subagents") })

	click(r, "Connect your Telegram account…")
	r.Until("connected", func() bool { return r.HasText("Connected to Robin (@robin), by @yard_bot.") })
	r.Called("PairTalk telegram")
	r.Shots("talk")
	r.ScrollTo("Show what's on an agent's screen")
	click(r, "Show what's on an agent's screen")
	r.Settle()
	r.Called(`SetTalk telegram {"agents":["etl@devbox","infra@devbox","web"],"act":true,"tell":true,"screen":false,"topics":true,"between":false}`)
	r.ScrollTo("While this computer is asleep or off")
	r.Click("While this computer is asleep or off")
	r.Settle()
	r.Click("devbox answers")
	r.Settle()
	r.Called(`SetTalk telegram {"agents":["etl@devbox","infra@devbox","web"],"act":true,"tell":true,"screen":false,"topics":true,"between":false,"standby":"devbox"}`)
	r.Until("it stands by", func() bool { return r.HasText("devbox takes over within a minute") })
	r.Shots("talk-standby")
	r.Daemon.Update(func(m *coretest.Mesh) {
		all := append([]connectors.Info(nil), m.Connectors...)
		for i := range all {
			if all[i].ID == "telegram" {
				x := *all[i].Talk
				x.Trouble, x.On = "Another program listens to this bot too.", false
				x.Note = "Topics are off for this bot."
				x.Stands, x.Standing = false, "devbox's agentyard is older than this one"
				all[i].Talk = &x
			}
		}
		m.Connectors = all
	})
	click(r, "Disconnect")
	r.Until("disconnected", func() bool { return r.HasText("Connect your Telegram account…") })
	r.Has("The chat doesn't work", "Another program listens to this bot too.")
	r.Called("UnpairTalk telegram")
}
