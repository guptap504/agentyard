package connectors_test

import (
	"maps"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/connectors"
)

const bot = `connector { api = 5, name = "telegram", title = "Telegram", about = "Bots and chats", hosts = { "api.telegram.org" }, sign_in = key { path = "/bot{key}" } }
local no = function() end
chat { open = no, send = no, edit = no, poll = no }
tool { name = "send_message", about = "Sends a message", run = function() return "" end }`

func withBot(r *uitest.Rig) {
	r.Daemon.Update(func(m *coretest.Mesh) {
		texts := map[string]string{"telegram": bot}
		maps.Copy(texts, m.ConnectorTexts)
		m.ConnectorTexts = texts
		m.Connectors = append(m.Connectors[:len(m.Connectors):len(m.Connectors)], connectors.Info{ID: "telegram", Called: "Work bot", Name: "telegram"})
	})
}

func TestTalk(t *testing.T) {
	r := open(t)
	withBot(r)
	r.Show("home")
	r.Machine("", app.Connectors)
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

// A service where the user writes a code, and whose chat needs a second key.
func TestTalkByCode(t *testing.T) {
	r := open(t)
	withBot(r)
	r.Daemon.Update(func(m *coretest.Mesh) {
		texts := map[string]string{}
		maps.Copy(texts, m.ConnectorTexts)
		texts["chatter"] = `connector { api = 5, name = "chatter", title = "Chatter", hosts = { "chat.example.com" }, sign_in = key {} }
local no = function() end
chat { second = { title = "App-level token", about = "Starts with xapp-" }, open = no, send = no, edit = no, poll = no }
tool { name = "x", about = "x", run = no }`
		m.ConnectorTexts = texts
		m.Connectors = append(m.Connectors[:len(m.Connectors):len(m.Connectors)], connectors.Info{ID: "chatter", Called: "Day bot", Name: "chatter"})
	})
	r.Show("home")
	r.Machine("", app.Connectors)
	r.Until("the bot", func() bool { return r.HasText("Day bot") })
	r.Click("Day bot")
	r.Has("You can chat with your agents through it. What you write and approve there passes through this script, so use one you trust.")
	r.Has("App-level token", "Starts with xapp-. Only to chat with your agents.")
	r.Fill("App-level token", "xapp-1")
	r.Fill("Key", "xoxb-1")
	r.Shots("talk-two-keys")
	click(r, "Save")
	r.Until("the chat", func() bool { return r.HasText("Chat with your agents") })
	r.Called("SetConnectorKey chatter and a second")

	change := func(fn func(*connectors.TalkInfo)) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			all := append([]connectors.Info(nil), m.Connectors...)
			for i := range all {
				if all[i].ID == "chatter" {
					x := connectors.TalkInfo{}
					if all[i].Talk != nil {
						x = *all[i].Talk
					}
					fn(&x)
					all[i].Talk = &x
				}
			}
			m.Connectors = all
		})
	}
	change(func(x *connectors.TalkInfo) {
		x.Code, x.How = "start ABCDEFGHJKLM", "Open your app in Chatter, and write this there"
	})
	r.ScrollTo("Connect your Chatter account…")
	if err := r.Tester.Click("Connect your Chatter account…"); err != nil { // the call goes on until the user has written it
		t.Fatal(err)
	}
	for range 2000 {
		if r.App.Drain(); r.HasText("start ABCDEFGHJKLM") {
			break
		}
		r.Frame()
		time.Sleep(time.Millisecond)
	}
	r.Has("Open your app in Chatter, and write this there:", "Copy the code", "Waiting for you")
	r.Shots("talk-code")
	change(func(x *connectors.TalkInfo) { x.Code, x.User = "", &connectors.TalkUser{ID: "1", Name: "Robin"} })
	r.Until("connected", func() bool { return r.HasText("Connected to Robin") })
	change(func(x *connectors.TalkInfo) { x.User, x.Lacks = nil, "App-level token" })
	r.Show("home")
	r.Machine("", app.Connectors)
	r.Click("Day bot") // leaving closed it
	r.Until("it lacks one", func() bool {
		return r.HasText("To chat, it needs the App-level token too. Sign out above, and paste both.")
	})
}
