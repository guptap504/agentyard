package chat

// A bot listens where its connector is. While that computer is away, asleep
// or off, another machine can stand in for it: one that it dials, which the
// user chose (connectors.Talk.Standby).
//
// The computer with the connector asks that machine every few seconds to
// stand by, and hands it all it needs: the key, the settings, and where the
// chat is (kept). Once it's silent for Config.Gone, the machine listens: to
// the same user, in the same topics, for its own agents. What's for others it
// keeps (kept.Waits). Before the computer listens again it asks for the chat
// back, and gets where it is by then. So there's one listener at a time. Some
// services see to that themselves: a second one ends the first's wait. For the
// others it's marked in the chat (attend, yield).

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/vcs"
	"github.com/guptap504/agentyard/internal/wire"
)

// Stand is what a computer asks the machine that stands in for it.
type Stand struct {
	ID       string          `json:"id"` // the connector's, there
	End      bool            `json:"end,omitempty"`
	Name     string          `json:"name,omitempty"`
	Key      string          `json:"key,omitempty"`
	Second   string          `json:"second,omitempty"` // these are connectors.Chat's
	Source   string          `json:"source,omitempty"`
	Computer string          `json:"computer,omitempty"`
	Host     string          `json:"host,omitempty"` // what that computer calls this machine
	Talk     connectors.Talk `json:"talk,omitzero"`
	Away     []string        `json:"away,omitempty"` // the agents in the chat that aren't this machine's
	State    json.RawMessage `json:"state,omitempty"`
	// Turn is the last turn of this machine's that the computer knows of.
	Turn int `json:"turn,omitempty"`
}

// Stood is the answer: where the chat is, if this machine listened since.
type Stood struct {
	State json.RawMessage `json:"state,omitempty"`
	Turn  int             `json:"turn,omitempty"`
}

// ErrNoHost: this computer has no such machine any more.
var ErrNoHost = errors.New("no such machine")

// forgetAfter is when a machine gives up on a computer it never heard of
// again: the bot's key goes.
const forgetAfter = 14 * 24 * time.Hour

// ---- the machine that stands by

type standby struct {
	s    *Service
	file string

	mu   sync.Mutex
	at   stood
	seen time.Time
	room *room
}

// stood is its file.
type stood struct {
	From string `json:"from"`
	Stand
	Last time.Time `json:"last"`
}

func (s *Service) standFile(from, id string) string {
	sum := sha256.Sum256([]byte(from + "\n" + id))
	return filepath.Join(s.c.Home, "secrets", "stand-"+hex.EncodeToString(sum[:8])+".json")
}

func (s *Service) loadStands() {
	all, _ := filepath.Glob(filepath.Join(s.c.Home, "secrets", "stand-*.json"))
	for _, f := range all {
		b, err := sys.ReadAtomic(f)
		x := &standby{s: s, file: f, seen: time.Now()}
		if err != nil || json.Unmarshal(b, &x.at) != nil || x.at.Key == "" {
			s.c.Log.Warn("chats: can't read what it stands in for, so it doesn't", "file", filepath.Base(f))
			continue
		}
		s.stands[f] = x
	}
}

// Stand has this machine stand by for a computer that dials it, and gives
// back what it did in its place.
func (s *Service) Stand(from string, x Stand) (Stood, error) {
	s.sync.Lock()
	defer s.sync.Unlock()
	if s.ctx.Err() != nil {
		return Stood{}, s.ctx.Err()
	}
	f := s.standFile(from, x.ID)
	b := s.stands[f]
	if x.End {
		if b == nil {
			return Stood{}, nil
		}
		b.rest()
		return b.answer(x.Turn), s.dropStand(b)
	}
	if x.ID == "" || x.Key == "" || x.Host == "" || x.Talk.User == nil {
		return Stood{}, errors.New("it doesn't say whose chat that is")
	}
	if b == nil {
		b = &standby{s: s, file: f}
		s.stands[f] = b
		s.c.Log.Info("chats: stands by for "+from+"'s "+x.Name, "host", from)
	}
	b.rest()
	out := b.answer(x.Turn)
	b.mu.Lock()
	defer b.mu.Unlock()
	was := b.at
	b.at, b.seen = stood{From: from, Stand: x, Last: time.Now()}, time.Now()
	if out.Turn > 0 { // till that computer has it
		b.at.State, b.at.Turn = was.State, was.Turn
	}
	return out, b.save()
}

// answer is what the computer doesn't know yet.
func (b *standby) answer(turn int) Stood {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.at.Turn <= turn {
		return Stood{}
	}
	return Stood{State: b.at.State, Turn: b.at.Turn}
}

// save writes its file. Callers hold mu.
func (b *standby) save() error {
	raw, err := json.Marshal(b.at)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(b.file), 0o700)
	}
	if err == nil {
		err = sys.WriteAtomic(b.file, raw, 0o600)
	}
	return err
}

// keep is where its room is now.
func (b *standby) keep(state []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.at.State = state
	return b.save()
}

// rest ends its room. Callers hold the service's sync.
func (b *standby) rest() {
	if b.room == nil {
		return
	}
	b.room.stop()
	<-b.room.done
	b.room = nil
	b.s.c.Log.Info("chats: "+b.at.From+" is back, and listens itself", "host", b.at.From)
}

func (s *Service) dropStand(b *standby) error {
	b.rest()
	delete(s.stands, b.file)
	return sys.Remove(b.file)
}

// watch has it stand in for who's gone, and let go of who's gone for good.
func (s *Service) watch() {
	tick := time.NewTicker(max(s.c.Gone/10, 10*time.Millisecond))
	defer tick.Stop()
	for {
		select {
		case <-s.ctx.Done():
			s.sync.Lock()
			for _, b := range s.stands {
				b.rest()
			}
			s.sync.Unlock()
			return
		case <-tick.C:
		}
		s.lookAtStands()
	}
}

func (s *Service) lookAtStands() {
	s.sync.Lock()
	defer s.sync.Unlock()
	for _, b := range s.stands {
		b.mu.Lock()
		at, silent := b.at, time.Since(b.seen)
		b.mu.Unlock()
		switch {
		case time.Since(at.Last) > forgetAfter, s.c.Dials != nil && !s.c.Dials(at.From):
			s.c.Log.Info("chats: stands in for "+at.From+" no more", "host", at.From)
			_ = s.dropStand(b)
		case b.room == nil && silent > s.c.Gone:
			s.standIn(b)
		}
	}
}

// standIn starts its turn. Callers hold sync.
func (s *Service) standIn(b *standby) {
	b.mu.Lock()
	b.at.Turn++
	at := b.at
	b.mu.Unlock()
	s.c.Log.Info("chats: "+at.From+" is away, so this machine listens for "+at.Name, "host", at.From)
	c := connectors.Chat{ID: at.ID, Name: at.Name, Key: at.Key, Second: at.Second, Source: at.Source, Talk: at.Talk}
	r := newRoom(s, c, pairing{})
	r.in, r.host, r.computer = b, at.Host, at.Computer
	r.d = &standIn{Agents: s.c.Agents, host: at.Host, from: at.From, away: at.Away}
	_ = json.Unmarshal(at.State, &r.k)
	r.k.fill()
	r.k.Turn = at.Turn
	r.save()
	b.room = r
	s.begin(r)
}

// standIn is this machine's agents as the computer it stands in for has them:
// by the names they have there, and with the others away.
type standIn struct {
	Agents
	host, from string
	away       []string
}

var errAway = errors.New("its computer is away")

func (d *standIn) here(name string) (string, error) {
	if n, ok := strings.CutSuffix(name, "@"+d.host); ok {
		return n, nil
	}
	return "", errAway
}

func (d *standIn) Live(ctx context.Context) (map[string]registry.Live, error) {
	live, err := d.Agents.Live(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]registry.Live{}
	for _, a := range d.away {
		out[a] = registry.Live{State: state.Unknown, StateReason: state.ReasonLinkDown}
	}
	for a, l := range live {
		if !strings.Contains(a, "@") {
			out[a+"@"+d.host] = l
		}
	}
	return out, nil
}

func (d *standIn) Tasks() []wire.Task {
	var out []wire.Task
	for _, t := range d.Agents.Tasks() {
		out = append(out, Afar(t, d.host, d.from))
	}
	return out
}

func (d *standIn) TaskDetail(id string) (wire.Task, error) {
	n, err := d.here(id)
	if err != nil {
		return wire.Task{}, err
	}
	t, err := d.Agents.TaskDetail(n)
	return Afar(t, d.host, d.from), err
}

func (d *standIn) SendFromUser(to, message string) (wire.Task, error) {
	n, err := d.here(to)
	if err != nil {
		return wire.Task{}, err
	}
	t, err := d.Agents.SendFromUser(n, message)
	return Afar(t, d.host, d.from), err
}

func (d *standIn) Decide(ctx context.Context, task, what string) error {
	n, err := d.here(task)
	if err != nil {
		return err
	}
	return d.Agents.Decide(ctx, n, what)
}

func (d *standIn) Prompt(ctx context.Context, agent string) (wire.Prompt, error) {
	n, err := d.here(agent)
	if err != nil {
		return wire.Prompt{}, err
	}
	return d.Agents.Prompt(ctx, n)
}

func (d *standIn) AnswerPrompt(ctx context.Context, p wire.PromptAnswer) (err error) {
	if p.Agent, err = d.here(p.Agent); err != nil {
		return err
	}
	return d.Agents.AnswerPrompt(ctx, p)
}

func (d *standIn) Changes(ctx context.Context, agent string) (vcs.Status, error) {
	n, err := d.here(agent)
	if err != nil {
		return vcs.Status{}, err
	}
	return d.Agents.Changes(ctx, n)
}

func (d *standIn) Steer(ctx context.Context, agent, what string) error {
	n, err := d.here(agent)
	if err != nil {
		return err
	}
	return d.Agents.Steer(ctx, n, what)
}

func (d *standIn) Held(context.Context, []string) map[string][]wire.Task { return nil }

// Afar is a task of host's as the computer named self there has it.
func Afar(t wire.Task, host, self string) wire.Task {
	if t.TaskID == "" {
		return t
	}
	t.TaskID += "@" + host
	for _, who := range []*string{&t.From, &t.To} {
		if n, ok := strings.CutSuffix(*who, "@"+self); ok {
			*who = n
		} else if !strings.Contains(*who, "@") && *who != "" && !strings.Contains(*who, " ") { // "the user" is that on every machine
			*who += "@" + host
		}
	}
	return t
}

// ---- the computer whose bot it is

// lease is how it goes with the machine that stands in for it.
type lease struct {
	at    time.Time // when that one last answered, by the clock: a sleeping computer's other one stands still
	alone bool      // it can't be reached, so there's nobody to wait for
	err   string
	back  time.Time // when its agents could be reached again, before it said what they got (unheard)
}

func clock() time.Time { return time.Now().Round(0) }

// standby is the machine that stands in for this room, "" for none.
func (r *room) standby() string {
	if c := r.chat(); r.in == nil && c.Talk.User != nil && r.s.c.Hand != nil {
		return c.Talk.Standby
	}
	return ""
}

// lost says that the other one may listen by now.
func (r *room) lost() bool {
	if r.standby() == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return !r.lease.alone && r.old()
}

func (r *room) old() bool { return clock().Sub(r.lease.at) > r.s.c.Gone*2/3 }

// hold returns once this room is the one that listens: the other one said so,
// or can't be asked.
func (r *room) hold(ctx context.Context) {
	for end := time.Now().Add(r.s.c.Gone / 2); r.lost() && ctx.Err() == nil; {
		if r.ask(ctx) == nil {
			return
		}
		if time.Now().After(end) {
			r.mu.Lock()
			r.lease.alone = true
			r.mu.Unlock()
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(r.s.c.Gone / 20):
		}
	}
}

// renew asks for it again and again.
func (r *room) renew(ctx context.Context) {
	every := r.s.c.Gone / 3
	last, sent := time.Time{}, 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(every / 10):
		}
		r.mu.Lock()
		n := r.saves
		r.mu.Unlock()
		if r.standby() == "" || time.Since(last) < every && n == sent && !r.wanted() {
			continue
		}
		last, sent = time.Now(), n
		_ = r.ask(ctx)
	}
}

// unheard says that what's for this agent has to wait a moment: it's one of
// the other machine's, which can be reached again, but may have given it this
// itself and hasn't said so yet. It has as long as Config.Gone to say it.
func (r *room) unheard(live map[string]registry.Live, agent string) bool {
	host := r.standby()
	if host == "" || !strings.HasSuffix(agent, "@"+host) {
		return false
	}
	away := r.away(live, agent) != ""
	r.mu.Lock()
	defer r.mu.Unlock()
	if away || !r.lease.alone && !r.old() {
		r.lease.back = time.Time{}
		return false
	}
	if r.lease.back.IsZero() {
		r.lease.back = clock()
	}
	return r.awaited()
}

func (r *room) awaited() bool {
	return !r.lease.back.IsZero() && clock().Sub(r.lease.back) < r.s.c.Gone
}

// wanted says that unheard waits for the answer.
func (r *room) wanted() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.awaited()
}

// ask has the other one stand by, and takes back what it did.
func (r *room) ask(ctx context.Context) error {
	r.asking.Lock()
	defer r.asking.Unlock()
	host, c := r.standby(), r.chat()
	if host == "" {
		return nil
	}
	x := Stand{ID: c.ID, Name: c.Name, Key: c.Key, Second: c.Second, Source: c.Source, Computer: r.s.c.Computer, Host: host, Talk: c.Talk}
	if live, err := r.d.Live(ctx); err == nil {
		for a := range live {
			if c.Talk.Has(a) && !strings.HasSuffix(a, "@"+host) {
				x.Away = append(x.Away, a)
			}
		}
		slices.Sort(x.Away)
	}
	r.mu.Lock()
	x.State, x.Turn = r.saved, r.turn
	r.mu.Unlock()
	if err := r.s.noteStand(c.ID, host); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, max(r.s.c.Gone/4, time.Second))
	defer cancel()
	began := clock()
	got, err := r.s.c.Hand(ctx, host, x)
	// That it's over may have got there first, as the two go side by side. Then
	// it's told once more.
	_ = r.s.noteStand(c.ID, host)
	if err == nil && got.Turn > x.Turn {
		var k kept
		if json.Unmarshal(got.State, &k) == nil {
			k.Turn = got.Turn
			b := back{k: k, host: host, done: make(chan struct{})}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case r.back <- b:
				<-b.done
			}
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		r.lease.err = cut(safe(err.Error()), 300)
		return err
	}
	if r.lease.alone || r.old() {
		r.breaks++
	}
	r.lease = lease{at: began}
	return nil
}

// A service may let both listen, if each can reach it and they can't reach each
// other. So while the computer itself can't ask the other one, it changes a
// message in the chat now and then, and the other one looks at how old that
// is. Of a service that ends the older connection, the plugin has no marked.

// attend keeps that message. It's there before it's needed, so that the other
// one knows of it.
func (r *room) attend(ctx context.Context) {
	host := r.standby()
	if host == "" || !r.line.can("marked") {
		return
	}
	r.mu.Lock()
	alone, on := r.lease.alone, !r.lease.at.IsZero()
	r.mu.Unlock()
	computer := cmp.Or(r.s.c.Computer, "this computer")
	switch {
	case on && !alone && r.k.MarkOf != host:
		if id, err := r.say(ctx, message{Quiet: true, Text: "While " + computer + " is away, " + host + " answers here."}); err == nil {
			r.k.Mark, r.k.MarkOf = id, host
			r.save()
		}
	case alone && r.k.MarkOf == host && time.Since(r.marked) > r.s.c.Gone/3:
		r.marked = time.Now()
		if err := r.line.Edit(ctx, r.k.Mark, message{Text: computer + " can't reach " + host + ", and answers here itself. It last said so at " + time.Now().Format("15:04:05") + "."}); err != nil && ctx.Err() == nil {
			r.s.c.Log.Warn("chats: can't say that "+r.name()+" is listened to", "error", err.Error())
		}
	}
}

// yield says that one that stands in isn't to listen: the computer itself does.
func (r *room) yield(ctx context.Context) error {
	r.mu.Lock()
	mark := r.mark
	r.mu.Unlock()
	if r.in == nil || mark == "" || !r.line.can("marked") {
		return nil
	}
	age, err := r.line.Marked(ctx, mark)
	if err != nil || age > r.s.c.Gone {
		return nil
	}
	r.line.Rest()
	return &refused{Kind: taken, Text: cmp.Or(r.computer, "The computer") + " listens itself."}
}

// back is where the other one got to.
type back struct {
	k    kept
	host string
	done chan struct{}
}

// join takes in what host did in this room's place.
func (k *kept) join(o kept, host string) {
	o.fill()
	k.Turn = o.Turn
	if o.Bot != k.Bot {
		return
	}
	k.Next = further(k.Next, o.Next)
	if o.User != k.User {
		return
	}
	far := func(id string) bool { return strings.HasSuffix(id, "@"+host) }
	over := func(id string) bool { return slices.Contains(o.Over, id) }
	for _, m := range [][2]map[string]string{{k.Topics, o.Topics}, {k.Own, o.Own}} {
		for a, b := range m[1] {
			if m[0][a] == "" {
				m[0][a] = b
			}
		}
	}
	for _, x := range o.About {
		if !slices.Contains(k.About, x) {
			k.About = append(k.About, x)
		}
	}
	k.About = k.About[max(0, len(k.About)-mostAbout):]
	k.Sent = slices.DeleteFunc(k.Sent, func(x sent) bool { return over(x.Task) })
	for _, x := range o.Sent {
		if far(x.Task) && !slices.Contains(k.Sent, x) {
			k.Sent = append(k.Sent, x)
		}
	}
	maps.DeleteFunc(k.Notes, func(key string, _ *note) bool { return over(key) })
	for key, n := range o.Notes {
		if far(key) {
			k.Notes[key] = n
		}
	}
	for _, x := range o.Waits {
		if !slices.Contains(k.Waits, x) && !slices.Contains(k.Did, didKey(x)) {
			k.Waits = append(k.Waits, x)
		}
	}
	k.Waits = slices.DeleteFunc(k.Waits, func(x sent) bool { return slices.Contains(o.Did, didKey(x)) })
	for _, x := range o.Did {
		if !slices.Contains(k.Did, x) {
			k.Did = append(k.Did, x)
		}
	}
	k.Did = k.Did[max(0, len(k.Did)-mostDid):]
	for _, x := range o.Seen {
		if !slices.Contains(k.Seen, x) {
			k.Seen = append(k.Seen, x)
		}
	}
	k.Seen = k.Seen[max(0, len(k.Seen)-mostSeen):]
	maps.Copy(k.Turns, o.Turns)
	maps.Copy(k.Asks, o.Asks)
	k.Mute = o.Mute
}

// stands.json: which machine stands in for which connector, so that it's told
// when that's over, also if it can't be reached just then.
func (s *Service) standsFile() string { return filepath.Join(s.c.Home, "connectors", "stands.json") }

func (s *Service) standing(change func(map[string]string)) (map[string]string, error) {
	s.noted.Lock()
	defer s.noted.Unlock()
	all := map[string]string{}
	b, err := sys.ReadAtomic(s.standsFile())
	if err == nil {
		err = json.Unmarshal(b, &all)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if change == nil {
		return all, nil
	}
	was := maps.Clone(all)
	change(all)
	if maps.Equal(was, all) {
		return all, nil
	}
	if b, err = json.Marshal(all); err == nil {
		err = os.MkdirAll(filepath.Dir(s.standsFile()), 0o700)
	}
	if err == nil {
		err = sys.WriteAtomic(s.standsFile(), b, 0o600)
	}
	return all, err
}

func (s *Service) noteStand(id, host string) error {
	_, err := s.standing(func(all map[string]string) { all[id+"@"+host] = host })
	return err
}

// endStands tells the machines that needn't stand by any more.
func (s *Service) endStands() {
	if s.c.Hand == nil {
		return
	}
	all, err := s.standing(nil)
	if err != nil || len(all) == 0 {
		return
	}
	chats, err := s.c.Set.Chats()
	if err != nil {
		return
	}
	for key, host := range all {
		id := strings.TrimSuffix(key, "@"+host)
		if slices.ContainsFunc(chats, func(c connectors.Chat) bool {
			return c.ID == id && c.Talk.Standby == host && c.Talk.User != nil
		}) {
			continue
		}
		ctx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
		_, err := s.c.Hand(ctx, host, Stand{ID: id, End: true, Turn: 1 << 30})
		cancel()
		if err == nil || errors.Is(err, ErrNoHost) {
			_, _ = s.standing(func(all map[string]string) { delete(all, key) })
		}
	}
}

// ends looks for those now and then, and when something changed.
func (s *Service) ends() {
	for {
		s.endStands()
		select {
		case <-s.ctx.Done():
			return
		case <-s.ended:
		case <-time.After(max(s.c.Gone, 50*time.Millisecond)):
		}
	}
}

// away says why an agent can't be reached, "" if it can.
func (r *room) away(live map[string]registry.Live, agent string) string {
	l, ok := live[agent]
	if !ok {
		l, ok = live[config.MainOf(agent)]
	}
	if !ok || l.StateReason != state.ReasonLinkDown {
		return ""
	}
	if r.in != nil {
		return cmp.Or(r.computer, "its computer") + " is away"
	}
	if _, host, far := strings.Cut(agent, "@"); far {
		return host + " isn't connected"
	}
	return "its machine isn't connected"
}

// knows says whether the task's machine can be asked about it.
func (r *room) knows(task string) bool {
	_, host, far := strings.Cut(task, "@")
	switch {
	case r.in != nil:
		return host == r.host
	case !far:
		return true
	}
	_, ok := r.afar[host]
	return ok
}
