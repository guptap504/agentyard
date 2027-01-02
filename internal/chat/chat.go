// Package chat lets the user write to their agents from a chat service, and
// tells them there when one needs them: a bot of theirs, one for
// each connector that's set up so (connectors.Talk). How a service is talked
// to is its plugin's (line.go): none is named here.
//
// What's said there is the user's own word: a task from them, an approval, an
// answer to a prompt. So a bot listens to one account alone, which paired
// with a code that only agentyard's app shows, in a private chat; whoever
// else writes to it gets no answer. The connection goes out from this
// computer.
package chat

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/vcs"
	"github.com/guptap504/agentyard/internal/wire"
)

// Agents is the daemon, as the user has it.
type Agents interface {
	Live(ctx context.Context) (map[string]registry.Live, error)
	Tasks() []wire.Task
	TaskDetail(id string) (wire.Task, error)
	SendFromUser(to, message string) (wire.Task, error)
	// Held are the tasks that wait for the user on these machines, for those
	// that answer.
	Held(ctx context.Context, hosts []string) map[string][]wire.Task
	// Decide is the user's word on one that waits: approve, deny, accept or
	// defer.
	Decide(ctx context.Context, task, what string) error
	Prompt(ctx context.Context, agent string) (wire.Prompt, error)
	AnswerPrompt(ctx context.Context, p wire.PromptAnswer) error
	Changes(ctx context.Context, agent string) (vcs.Status, error)
	// Steer has an agent stop, restart, or interrupt what it's doing.
	Steer(ctx context.Context, agent, what string) error
}

// Config is what a Service needs.
type Config struct {
	Set      *connectors.Set
	Agents   Agents
	Computer string // its name, for the user who has several
	Log      *slog.Logger
	// Wait is how long a prompt or an approval waits before the user hears
	// of it there: they may be at the computer. Every is how often it looks.
	Wait, Every time.Duration

	// Home is agentyard's folder. Hand asks another machine to stand by for
	// one of this one's chats (Service.Stand there), and Dials says whether
	// another computer still has to do with this one.
	Home  string
	Hand  func(ctx context.Context, host string, s Stand) (Stood, error)
	Dials func(host string) bool
	// Gone is how long a computer is silent before the machine that stands
	// in for it listens.
	Gone time.Duration
	// Via carries what's said to the services, nil for the network.
	Via http.RoundTripper
}

// Service runs every chat that's set up.
type Service struct {
	c   Config
	ctx context.Context
	wg  sync.WaitGroup

	sync sync.Mutex // held while chats are started and stopped
	mu   sync.Mutex
	on   map[string]*room // by the connector's ID

	stands map[string]*standby // by their file; under sync
	noted  sync.Mutex          // stands.json
	ended  chan struct{}       // a look at it is due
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
	if c.Gone == 0 {
		c.Gone = 45 * time.Second
	}
	s := &Service{c: c, ctx: ctx, on: map[string]*room{}, stands: map[string]*standby{}, ended: make(chan struct{}, 1)}
	s.loadStands()
	s.Changed()
	s.wg.Go(func() { crash.Keep(ctx, s.watch) })
	s.wg.Go(func() { crash.Keep(ctx, s.ends) })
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
		if i >= 0 && same(chats[i], r.chat()) && s.wanted(chats[i], r.code()) {
			continue
		}
		r.stop()
		<-r.done
		s.mu.Lock()
		delete(s.on, id)
		s.mu.Unlock()
		s.c.Set.DropTalkState(id) // what it wrote as it was removed
	}
	select {
	case s.ended <- struct{}{}:
	default:
	}
	for _, c := range chats {
		if r := s.room(c.ID); r != nil {
			r.set(c)
		} else if s.wanted(c, pairing{}) {
			s.run(c, pairing{})
		}
	}
}

// same: the bot is run as before.
func same(a, b connectors.Chat) bool {
	return a.Key == b.Key && a.Second == b.Second && a.Source == b.Source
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
	maps.Copy(out, s.on)
	return out
}

func (s *Service) room(id string) *room {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.on[id]
}

func (s *Service) run(c connectors.Chat, p pairing) *room {
	r := newRoom(s, c, p)
	if b, err := sys.ReadAtomic(s.c.Set.TalkState(c.ID)); err == nil {
		_ = json.Unmarshal(b, &r.k)
	}
	r.k.fill()
	r.saved, _ = json.Marshal(r.k)
	r.turn = r.k.Turn
	s.mu.Lock()
	s.on[c.ID] = r
	s.mu.Unlock()
	s.begin(r)
	return r
}

func (s *Service) begin(r *room) {
	ctx, cancel := context.WithCancel(s.ctx)
	r.stop = cancel
	s.wg.Add(1)
	crash.Go(func() {
		defer s.wg.Done()
		defer close(r.done)
		r.run(ctx)
	})
}

// pairing is a code that waits for the user.
type pairing struct {
	code  string
	until time.Time
	tries int // that were wrong
}

func (p pairing) waits() bool { return p.code != "" && time.Now().Before(p.until) }

func (p pairing) is(code string) bool {
	return p.waits() && subtle.ConstantTimeCompare([]byte(code), []byte(p.code)) == 1
}

// Invite is how the user pairs: they open Link, and where there's a Code,
// write it as How says.
type Invite struct{ Link, Code, How string }

func (m me) invite(p pairing) (link, code, how string) {
	if m.typed() {
		return m.Link, "start " + p.code, cmp.Or(m.How, "Write this to the bot")
	}
	return strings.ReplaceAll(m.Link, codeMark, p.code), "", ""
}

// Pair gives an address that the user opens in the chat's app. Who does, once
// and soon, is who the connector listens to from then on.
func (s *Service) Pair(ctx context.Context, id string) (Invite, error) {
	s.sync.Lock()
	defer s.sync.Unlock()
	chats, err := s.c.Set.Chats()
	if err != nil {
		return Invite{}, err
	}
	i := slices.IndexFunc(chats, func(c connectors.Chat) bool { return c.ID == id })
	if i < 0 {
		return Invite{}, errors.New("sign in to it first")
	}
	who, err := newLine(s.ctx, chats[i], s.c.Via).Open(ctx)
	if err != nil {
		return Invite{}, err
	}
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	p := pairing{code: base64.RawURLEncoding.EncodeToString(b), until: time.Now().Add(pairFor)}
	if who.typed() {
		p.code = strings.ToUpper(base32.StdEncoding.EncodeToString(b)[:12])
	}
	if r := s.room(id); r != nil {
		r.pair(p)
	} else {
		s.run(chats[i], p)
	}
	link, code, how := who.invite(p)
	return Invite{Link: link, Code: code, How: how}, nil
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
