// Package bus is the message server inside the daemon (NATS, PLAN.md §7
// "NATS carries the messages"). It listens on no port: the daemon connects
// within the process, and another host's daemon through the link's socket.
//
// Names say for whom a message is and from whom, by host id, and the server
// checks them: a host that links in may write only in its own name, and read
// only what's for it (Join). The streams are out of its reach.
//
//	to.<to>.<from>.<what>   a message that its sender keeps until it's answered
//	now.<to>.<from>.<what>  one that's for now, and kept nowhere
//	out.<host>.<what>       what this home keeps for a host (Queue), by its
//	                        name here: its id isn't known before its first link
package bus

import (
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/guptap504/agentyard/internal/wire"
)

// MaxPayload is the largest message.
const MaxPayload = wire.DefaultMaxLine

const never = 365 * 24 * time.Hour

// To and Now are the names of messages, and Inbox what the names of the
// answers to host begin with.
func To(to, from, what string) string  { return "to." + to + "." + from + "." + what }
func Now(to, from, what string) string { return "now." + to + "." + from + "." + what }
func Inbox(host string) string         { return "_INBOX." + host }

// Bus is the server with its store.
type Bus struct {
	dir string
	log *slog.Logger
	srv *server.Server
	nc  *nats.Conn
	js  jetstream.JetStream
	own string // what the daemon's own connections show

	mu     sync.Mutex
	guests map[string]*guest // by ticket, until it's used

	closing sync.Once

	store // what keeps the messages (store.go)
}

// Open starts the server with its store in dir. A store that can't be used
// doesn't keep it from starting: see Trouble.
func Open(dir string, log *slog.Logger) (*Bus, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	b := &Bus{dir: filepath.Clean(dir), log: log, own: rand.Text(), guests: map[string]*guest{}}
	srv, err := server.NewServer(&server.Options{
		ServerName: "agentyard", DontListen: true, NoSigs: true, DisableJetStreamBanner: true,
		MaxPayload: MaxPayload,
		// Here, as the streams don't look at the store's own (enable).
		SyncAlways: true, SyncInterval: 2 * time.Minute,
		CustomClientAuthentication: gate{b}, AuthTimeout: 20,
		// Whether a link lives is the link's to judge, by its bytes: a pong
		// waits behind a big message, and so does a write on a slow line.
		PingInterval: never, DisableShortFirstPing: true, WriteDeadline: never, MaxPending: 256 << 20,
	})
	if err != nil {
		return nil, fmt.Errorf("bus: %w", err)
	}
	b.srv = srv
	srv.Start()
	if !srv.ReadyForConnections(10 * time.Second) {
		srv.Shutdown()
		return nil, errors.New("bus: the message server didn't start within 10 s")
	}
	srv.SetLoggerV2(logger{b}, false, false, false)
	if b.nc, err = b.Connect("agentyard"); err == nil {
		b.js, err = jetstream.New(b.nc)
	}
	if err != nil {
		srv.Shutdown()
		return nil, fmt.Errorf("bus: %w", err)
	}
	b.openStore()
	return b, nil
}

// Close stops the server, and returns when its files are closed.
func (b *Bus) Close() {
	b.closing.Do(func() {
		b.closeStore()
		b.nc.Close()
		b.srv.Shutdown()
		b.srv.WaitForShutdown()
	})
}

// Connect is a connection of the daemon's own, which may do everything;
// answers come to it under id.
func (b *Bus) Connect(id string) (*nats.Conn, error) {
	return nats.Connect("", append(clientOptions(id, b.own), nats.InProcessServer(b.srv), nats.MaxReconnects(-1))...)
}

// Dial is a client of another host's server, over conn, which is at the
// server's first word. It doesn't connect again.
func Dial(conn net.Conn, id, ticket string) (*nats.Conn, error) {
	return nats.Connect("nats://127.0.0.1", append(clientOptions(id, ticket), nats.SetCustomDialer(dialed{conn}), nats.NoReconnect())...)
}

type dialed struct{ net.Conn }

func (d dialed) Dial(_, _ string) (net.Conn, error) { return d, nil }

// Write leaves out writes of nothing, of which the client does one as it
// closes: in a pipe they'd wait for a reader, for ever.
func (d dialed) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return d.Conn.Write(p)
}

func clientOptions(id, ticket string) []nats.Option {
	return []nats.Option{nats.Name(id), nats.Token(ticket), nats.CustomInboxPrefix(Inbox(id)), nats.PingInterval(-1), nats.Timeout(20 * time.Second), nats.IgnoreDiscoveredServers(),
		nats.ErrorHandler(func(*nats.Conn, *nats.Subscription, error) {})} // else it prints them
}

// guest is another host's connection.
type guest struct {
	id, me string
	cid    uint64 // the server's, once it's in
	left   bool
}

// ValidID says whether a host's id can be a part of a name. It comes from
// the host itself: with a dot or a star in it, it would be others' names.
func ValidID(id string) bool { return idPattern.MatchString(id) }

var idPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Join lets host id in, to talk with me, this home's id, over the connection
// it returns, once it shows the ticket. leave ends it: when that returns,
// nothing of it is left on the server.
func (b *Bus) Join(id, me string) (conn net.Conn, ticket string, leave func(), err error) {
	if !ValidID(id) || id == me {
		return nil, "", nil, fmt.Errorf("bus: %q can't be another host's id", id)
	}
	if conn, err = b.srv.InProcessConn(); err != nil {
		return nil, "", nil, err
	}
	g := &guest{id: id, me: me}
	ticket = rand.Text()
	b.mu.Lock()
	b.guests[ticket] = g
	b.mu.Unlock()
	return conn, ticket, func() {
		b.mu.Lock()
		delete(b.guests, ticket)
		g.left = true
		cid := g.cid
		b.mu.Unlock()
		if cid != 0 {
			_ = b.srv.DisconnectClientByID(cid) // gone already: fine
		}
		conn.Close()
	}, nil
}

// gate says who connects, and what they may do.
type gate struct{ b *Bus }

func (a gate) Check(c server.ClientAuthentication) bool {
	shown := c.GetOpts().Token
	if shown == a.b.own {
		return true
	}
	a.b.mu.Lock()
	defer a.b.mu.Unlock()
	g := a.b.guests[shown]
	if g == nil || g.left {
		return false
	}
	delete(a.b.guests, shown)
	g.cid = c.GetID()
	c.RegisterUser(&server.User{Username: g.id, Permissions: &server.Permissions{
		Publish:   &server.SubjectPermission{Allow: []string{To(g.me, g.id, "*"), Now(g.me, g.id, "*")}},
		Subscribe: &server.SubjectPermission{Allow: []string{To(g.id, g.me, "*"), Now(g.id, g.me, "*"), Inbox(g.id) + ".>"}},
		// One answer to each thing it's asked, wherever that's to go.
		Response: &server.ResponsePermission{MaxMsgs: 1, Expires: time.Hour},
	}})
	return true
}

// logger takes what the server logs: its trouble with the store is told by
// Trouble, and nothing else of it is for the user.
type logger struct{ b *Bus }

func (l logger) Noticef(string, ...any) {}
func (l logger) Debugf(string, ...any)  {}
func (l logger) Tracef(string, ...any)  {}
func (l logger) Warnf(format string, v ...any) {
	l.b.log.Debug("bus: " + fmt.Sprintf(format, v...))
}
func (l logger) Errorf(format string, v ...any) { l.b.storeError(fmt.Sprintf(format, v...)) }
func (l logger) Fatalf(format string, v ...any) { l.b.storeError(fmt.Sprintf(format, v...)) }
