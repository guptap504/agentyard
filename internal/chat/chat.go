// Package chat lets the user write to their agents from a chat service, and
// tells them there when one needs them: a bot of theirs at Telegram, one for
// each connector of it that's set up so (connectors.Talk).
//
// What's said there is the user's own word: a task from them, an approval, an
// answer to a prompt. So a bot listens to one account alone, which paired
// with a code that only agentyard's app shows, in a private chat; whoever
// else writes to it gets no answer. The connection goes out from this
// computer.
package chat

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/wire"
)

// Agents is the daemon, as the user has it.
type Agents interface {
	Live(ctx context.Context) (map[string]registry.Live, error)
	Tasks() []wire.Task
	TaskDetail(id string) (wire.Task, error)
	SendFromUser(to, message string) (wire.Task, error)
	Approve(task string) error
	Deny(task string) error
	Accept(task string) error
	Defer(task string) error
	Prompt(ctx context.Context, agent string) (wire.Prompt, error)
	AnswerPrompt(ctx context.Context, p wire.PromptAnswer) error
}

// Config is what a Service needs.
type Config struct {
	Set      *connectors.Set
	Agents   Agents
	Computer string // its name, for the user who has several
	Log      *slog.Logger
	// Telegram is its API's address, for tests.
	Telegram string
	// Wait is how long a prompt or an approval waits before the user hears
	// of it there: they may be at the computer. Every is how often it looks.
	Wait, Every time.Duration
}

// Service runs every chat that's set up.
type Service struct {
	c   Config
	ctx context.Context
	wg  sync.WaitGroup

	sync sync.Mutex // held while chats are started and stopped
	mu   sync.Mutex
	on   map[string]*room // by the connector's ID
}

const pairFor = 10 * time.Minute

// Start runs them until ctx ends; Wait then waits for that.
func Start(ctx context.Context, c Config) *Service {
	if c.Wait == 0 {
		c.Wait = 20 * time.Second
	}
	if c.Every == 0 {
		c.Every = 1500 * time.Millisecond
	}
	s := &Service{c: c, ctx: ctx, on: map[string]*room{}}
	s.Changed()
	return s
}

// Wait waits for all to end.
func (s *Service) Wait() { s.wg.Wait() }

// Changed has it look at how the connectors are set up now.
func (s *Service) Changed() {
	s.sync.Lock()
	defer s.sync.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	chats, err := s.c.Set.Chats()
	if err != nil {
		s.c.Log.Warn("chats: can't read how they're set up, so they stay as they are", "error", err.Error())
		return
	}
	for id, r := range s.rooms() {
		i := slices.IndexFunc(chats, func(c connectors.Chat) bool { return c.ID == id })
		if i >= 0 && chats[i].Key == r.chat().Key && s.wanted(chats[i], r.code()) {
			continue
		}
		r.stop()
		<-r.done
		s.mu.Lock()
		delete(s.on, id)
		s.mu.Unlock()
		s.c.Set.DropTalkState(id) // what it wrote as it was removed
	}
	for _, c := range chats {
		if r := s.room(c.ID); r != nil {
			r.set(c)
		} else if s.wanted(c, pairing{}) {
			s.run(c, pairing{})
		}
	}
}

// wanted: one that nobody paired with has nothing to do, but while it waits
// for that.
func (s *Service) wanted(c connectors.Chat, p pairing) bool {
	return c.Talk.User != nil || p.waits()
}

func (s *Service) rooms() map[string]*room {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]*room{}
	for id, r := range s.on {
		out[id] = r
	}
	return out
}

func (s *Service) room(id string) *room {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.on[id]
}

func (s *Service) run(c connectors.Chat, p pairing) *room {
	ctx, cancel := context.WithCancel(s.ctx)
	r := newRoom(s, c, p)
	r.stop = cancel
	s.mu.Lock()
	s.on[c.ID] = r
	s.mu.Unlock()
	s.wg.Add(1)
	crash.Go(func() {
		defer s.wg.Done()
		defer close(r.done)
		r.run(ctx)
	})
	return r
}

// pairing is a code that waits for the user.
type pairing struct {
	code  string
	until time.Time
}

func (p pairing) waits() bool { return p.code != "" && time.Now().Before(p.until) }

func (p pairing) is(code string) bool {
	return p.waits() && subtle.ConstantTimeCompare([]byte(code), []byte(p.code)) == 1
}

// Pair gives an address that the user opens in the chat's app. Who does, once
// and soon, is who the connector listens to from then on.
func (s *Service) Pair(ctx context.Context, id string) (string, error) {
	s.sync.Lock()
	defer s.sync.Unlock()
	chats, err := s.c.Set.Chats()
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(chats, func(c connectors.Chat) bool { return c.ID == id })
	if i < 0 {
		return "", errors.New("sign in to it first")
	}
	me, err := newTelegram(s.c.Telegram, chats[i].Key).Open(ctx)
	if err != nil {
		return "", err
	}
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	p := pairing{code: base64.RawURLEncoding.EncodeToString(b), until: time.Now().Add(pairFor)}
	if r := s.room(id); r != nil {
		r.pair(p)
	} else {
		s.run(chats[i], p)
	}
	return me.Link + "?start=" + p.code, nil
}

// Unpair has the connector listen to nobody.
func (s *Service) Unpair(id string) error {
	if r := s.room(id); r != nil {
		r.pair(pairing{})
	}
	if err := s.c.Set.PairTalk(id, nil); err != nil {
		return err
	}
	s.Changed()
	return nil
}

// Tell fills in how the connectors' chats go now.
func (s *Service) Tell(all []connectors.Info) {
	for i := range all {
		if all[i].Talk == nil {
			continue
		}
		if r := s.room(all[i].ID); r != nil {
			r.tell(all[i].Talk)
		}
	}
}

func quoted(names []string) string { return strings.Join(names, ", ") }
