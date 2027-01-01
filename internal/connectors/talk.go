package connectors

// A connector of a chat service is also a way for the user to write to their
// agents, and to hear from them. That's agentyard's own (internal/chat); here
// is what the user set up for it. It's theirs alone: no agent, and no script,
// has a part in it.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/sys"
)

// ChatTelegram is the one chat service there is.
const ChatTelegram = "telegram"

const telegramHost = "api.telegram.org"

func (c *Connector) checkChat() error {
	switch {
	case c.Chat == "":
		return nil
	case c.API < 4:
		return errors.New("chat needs api = 4")
	case c.Chat != ChatTelegram:
		return fmt.Errorf("chat: agentyard can't chat over %q, only over %q", c.Chat, ChatTelegram)
	case c.Sign.Kind != SignKey || !slices.Contains(c.Hosts, telegramHost):
		return fmt.Errorf("chat: a bot signs in with key { … }, and %s is one of the hosts", telegramHost)
	}
	return nil
}

// Talk is how the user writes to their agents with a connector.
type Talk struct {
	// Agents are those they can: whole ones, whose subagents come with them.
	// Nobody else is heard of there. api@devbox is one on another machine.
	Agents []string `json:"agents"`
	// Act: they can write to agents from there, answer them and approve.
	// Without it, it only tells.
	Act bool `json:"act"`
	// Tell says when an agent needs them, failed, or asks for an approval.
	Tell bool `json:"tell"`
	// Screen shows an agent's screen there.
	Screen bool `json:"screen"`
	// Topics gives each agent a thread of its own.
	Topics bool `json:"topics"`
	// Between shows what agents send each other.
	Between bool `json:"between"`
	// Standby is the machine that listens while this computer is away, asleep
	// or off: one that this one dials. "": none.
	Standby string `json:"standby,omitempty"`
	// User is who it listens to, nil until they paired.
	User *TalkUser `json:"user,omitempty"`
}

// TalkUser is the user's account there, and the bot they paired with.
type TalkUser struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	Bot  string `json:"bot"`
}

// Has says whether the user is in touch with agent: one, or a subagent of it.
func (t Talk) Has(agent string) bool { return slices.Contains(t.Agents, config.MainOf(agent)) }

// TalkInfo is Talk and how it goes now.
type TalkInfo struct {
	Talk
	On      bool      `json:"on,omitempty"`      // it's connected
	Bot     string    `json:"bot,omitempty"`     // its name there
	Trouble string    `json:"trouble,omitempty"` // why it isn't
	Note    string    `json:"note,omitempty"`    // what the user could change
	Link    string    `json:"link,omitempty"`    // waits for the user to open it, until Until
	Until   time.Time `json:"until,omitzero"`
	// Stands: Talk.Standby is ready to. Standing is why it isn't.
	Stands   bool   `json:"stands,omitempty"`
	Standing string `json:"standing,omitempty"`
}

func (s *Set) talkFile() string { return filepath.Join(s.dir(), "talk.json") }

// TalkState is the file in which internal/chat keeps where it is with a
// connector.
func (s *Set) TalkState(id string) string { return filepath.Join(s.dir(), "talk-"+id+".json") }

func (s *Set) talks() (map[string]Talk, error) {
	all := map[string]Talk{}
	b, err := sys.ReadAtomic(s.talkFile())
	if errors.Is(err, fs.ErrNotExist) {
		return all, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &all)
	}
	if err != nil {
		return nil, fmt.Errorf("reading what your chats are set to: %v", err)
	}
	return all, nil
}

// Talk is a connector's.
func (s *Set) Talk(id string) (Talk, error) {
	all, err := s.talks()
	if t, ok := all[id]; ok || err != nil {
		return t, err
	}
	return Talk{Act: true, Tell: true, Screen: true, Topics: true}, nil
}

func (s *Set) changeTalks(fn func(map[string]Talk)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.talks()
	if err != nil {
		return err
	}
	fn(all)
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir(), 0o700); err != nil {
		return err
	}
	return sys.WriteAtomic(s.talkFile(), append(b, '\n'), 0o600)
}

// SetTalk sets it up. Who it listens to stays: only pairing changes that.
func (s *Set) SetTalk(id string, t Talk) error {
	_, c, err := s.with(id)
	if err != nil {
		return err
	}
	if c.Chat == "" {
		return fmt.Errorf("%s is no chat you can write to agents from", c.Title)
	}
	was, err := s.Talk(id)
	if err != nil {
		return err
	}
	t.Agents = slices.Compact(slices.Sorted(slices.Values(t.Agents)))
	for _, a := range t.Agents {
		if a == "" || config.MainOf(a) != a || strings.ContainsAny(a, " \n#") {
			return fmt.Errorf("%q is no agent of its own", a)
		}
	}
	return s.changeTalks(func(all map[string]Talk) {
		if x, ok := all[id]; ok {
			was = x
		}
		t.User = was.User
		all[id] = t
	})
}

// PairTalk sets who it listens to, nil for nobody.
func (s *Set) PairTalk(id string, u *TalkUser) error {
	t, err := s.Talk(id)
	if err != nil {
		return err
	}
	return s.changeTalks(func(all map[string]Talk) {
		if x, ok := all[id]; ok {
			t = x
		}
		t.User = u
		all[id] = t
	})
}

func (s *Set) forgetTalk(id string) error {
	all, err := s.talks()
	if err != nil {
		return err
	}
	if _, ok := all[id]; ok {
		if err := s.changeTalks(func(all map[string]Talk) { delete(all, id) }); err != nil {
			return err
		}
	}
	return sys.Remove(s.TalkState(id))
}

// DropTalkState removes the file of a connector that's gone.
func (s *Set) DropTalkState(id string) {
	if _, err := s.find(id); errors.Is(err, errGone) {
		_ = sys.Remove(s.TalkState(id))
	}
}

// keepTalk leaves out this computer's agents that are gone: another of such a
// name starts as one nobody writes to from outside. One on another machine
// stays: this one may not know of it now.
func (s *Set) keepTalk(here func(agent string) bool) error {
	gone := func(a string) bool { return !strings.Contains(a, "@") && !here(a) }
	all, err := s.talks()
	if err != nil {
		return err
	}
	for _, t := range all {
		if slices.ContainsFunc(t.Agents, gone) {
			return s.changeTalks(func(all map[string]Talk) {
				for id, t := range maps.Clone(all) {
					t.Agents = slices.DeleteFunc(slices.Clone(t.Agents), gone)
					all[id] = t
				}
			})
		}
	}
	return nil
}

// Chat is a connector of a chat service that's signed in, for internal/chat.
type Chat struct {
	ID, Name, Service, Key string
	Talk                   Talk
}

// Chats are all of them.
func (s *Set) Chats() ([]Chat, error) {
	all, err := s.made()
	if err != nil {
		return nil, err
	}
	var out []Chat
	for _, m := range all {
		c, err := s.get(m.Plugin)
		if err != nil || c.Chat == "" {
			continue
		}
		s.mu.Lock()
		key := s.held(m.ID, c).Key
		s.mu.Unlock()
		if key == "" {
			continue
		}
		t, err := s.Talk(m.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, Chat{ID: m.ID, Name: m.Name, Service: c.Chat, Key: key, Talk: t})
	}
	return out, nil
}
