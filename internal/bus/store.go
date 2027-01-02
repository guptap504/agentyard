package bus

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go/jetstream"
)

// The store may break, and its disk may be full. The server goes on then, so
// links work, and only what should be kept is refused, with the reason; the
// store is opened again as soon as it can be written.

// retryEvery is how often a store that can't be used is tried again.
var retryEvery = 2 * time.Second

// Damaged is between the store's name and when a damaged one was set aside.
const Damaged = ".damaged-"

type store struct {
	sm      sync.Mutex
	trouble error
	down    chan struct{} // closed while there's trouble
	opened  int           // how many times the store was opened

	kick, stop, over chan struct{}
}

// Trouble is why messages can't be kept now (nil: they can).
func (b *Bus) Trouble() error {
	b.sm.Lock()
	defer b.sm.Unlock()
	return b.trouble
}

// Opened counts the times the store was opened. After another one, what a
// Queue has may differ from what was said of it.
func (b *Bus) Opened() int {
	b.sm.Lock()
	defer b.sm.Unlock()
	return b.opened
}

func (b *Bus) whenDown() <-chan struct{} {
	b.sm.Lock()
	defer b.sm.Unlock()
	return b.down
}

func (b *Bus) fail(err error) {
	err = fmt.Errorf("messages can't be kept in %s: %w", b.dir, err)
	b.sm.Lock()
	first := b.trouble == nil
	if first {
		b.trouble = err
		close(b.down)
	}
	b.sm.Unlock()
	if first {
		b.log.Error("bus: " + err.Error() + " (trying again until they can)")
		select {
		case b.kick <- struct{}{}:
		default:
		}
	}
}

func (b *Bus) usable() {
	b.sm.Lock()
	again := b.trouble != nil
	if again {
		b.trouble, b.down = nil, make(chan struct{})
	}
	b.opened++
	b.sm.Unlock()
	if again {
		b.log.Info("bus: messages can be kept again")
	}
}

// storeError is an error the server logged. It answers a write that failed
// with nothing else, and refuses the stream's others until it's opened again.
func (b *Bus) storeError(msg string) {
	if !strings.HasPrefix(msg, "JetStream") && !strings.HasPrefix(msg, "Filestore") {
		b.log.Debug("bus: " + msg)
		return
	}
	b.fail(errors.New(strings.TrimSpace(msg[strings.LastIndex(msg, ": ")+1:])))
}

func (b *Bus) openStore() {
	b.down, b.kick = make(chan struct{}), make(chan struct{}, 1)
	b.stop, b.over = make(chan struct{}), make(chan struct{})
	err := b.enable()
	if err != nil && b.writable() == nil { // it's not the disk, so it's what's there
		aside := b.asideName()
		if rerr := os.Rename(b.dir, aside); rerr == nil {
			b.log.Error("bus: the messages kept for other machines are in a store that can't be opened: set it aside and began a new one", "damaged", aside, "error", err.Error())
			err = b.enable()
		}
	}
	if err != nil {
		b.fail(err)
	} else {
		b.usable()
	}
	go b.mind()
}

// enable opens the store. The server repairs what it finds by cutting it off
// where it's damaged, and doesn't say so: a copy of before tells, and keeps
// what was lost. There's little in the store most of the time.
func (b *Bus) enable() error {
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return err
	}
	// It looks at the messages only if it has no index of them.
	index, _ := filepath.Glob(filepath.Join(b.dir, blocks, "index.db"))
	for _, path := range index {
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	before := b.dir + ".before"
	if _, err := os.Stat(before); err != nil { // else it's of a start that was cut short itself
		part := before + ".new"
		_ = os.RemoveAll(part)
		err := os.CopyFS(part, os.DirFS(b.dir))
		if err == nil {
			err = os.Rename(part, before)
		}
		if err != nil {
			_ = os.RemoveAll(part)
			b.log.Debug("bus: no copy of the store before opening it", "error", err.Error())
		}
	}
	err := b.srv.EnableJetStream(&server.JetStreamConfig{StoreDir: b.dir, SyncAlways: true, SyncInterval: 2 * time.Minute, Strict: true,
		MaxMemory: 64 << 20,
		MaxStore:  1 << 50, // each queue has its own limit: this one is only for their sum
	})
	if err != nil {
		_ = b.srv.ShutdownJetStream()
		return err
	}
	b.setAsideIfCut(before)
	return nil
}

// blocks is where the server has the messages of each stream.
var blocks = filepath.Join("jetstream", "*", "streams", "*", "msgs")

func (b *Bus) asideName() string { return b.dir + Damaged + time.Now().Format("20060102-150405.000") }

// closeStore ends its keeping open; the server closes it.
func (b *Bus) closeStore() {
	close(b.stop)
	<-b.over
	b.sm.Lock()
	defer b.sm.Unlock()
	if b.trouble == nil {
		close(b.down)
	}
	b.trouble = errors.New("agentyard is shutting down")
}

// mind opens the store again after trouble.
func (b *Bus) mind() {
	defer close(b.over)
	t := time.NewTicker(retryEvery)
	defer t.Stop()
	for {
		select {
		case <-b.stop:
			return
		case <-b.kick:
		case <-t.C:
		}
		if b.Trouble() == nil || b.writable() != nil {
			continue
		}
		select {
		case <-b.stop:
			return
		default:
		}
		_ = b.srv.ShutdownJetStream()
		if err := b.enable(); err != nil {
			b.log.Debug("bus: opening the store again", "error", err.Error())
			continue
		}
		b.usable()
	}
}

// writable writes some where the store is or is to be, as the disk may have
// room for a name and not for what's to be in it.
func (b *Bus) writable() error {
	in := b.dir
	if fi, err := os.Stat(in); err != nil || !fi.IsDir() {
		in = filepath.Dir(in)
	}
	f, err := os.CreateTemp(in, ".try-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(make([]byte, 64<<10))
	return errors.Join(err, f.Sync(), f.Close())
}

// setAsideIfCut keeps before, a copy of the store, if the store has less
// than it: a stream that isn't there, or a file that was cut off. Otherwise
// it's deleted.
func (b *Bus) setAsideIfCut(before string) {
	if _, err := os.Stat(before); err != nil {
		return
	}
	if !b.cut(before) {
		if err := os.RemoveAll(before); err != nil {
			b.log.Warn("bus: a copy of the store is left", "copy", before, "error", err.Error())
		}
		return
	}
	aside := b.asideName()
	if err := os.Rename(before, aside); err != nil {
		aside = before
	}
	b.log.Error("bus: the store of the messages kept for other machines was damaged, and some may be lost: the damaged one is set aside", "damaged", aside)
}

func (b *Bus) cut(before string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), answerWait)
	defer cancel()
	files, _ := filepath.Glob(filepath.Join(before, blocks, "*.blk"))
	first := map[string]uint64{} // the place of each stream's first message
	for _, path := range files {
		was, err := os.ReadFile(path)
		if err != nil || len(was) == 0 {
			continue
		}
		name := filepath.Base(filepath.Dir(filepath.Dir(path)))
		if _, ok := first[name]; !ok {
			st, err := b.js.Stream(ctx, name)
			if err != nil {
				return errors.Is(err, jetstream.ErrStreamNotFound)
			}
			first[name] = st.CachedInfo().State.FirstSeq
		}
		rel, _ := filepath.Rel(before, path)
		now, err := os.ReadFile(filepath.Join(b.dir, rel))
		if err != nil {
			// Gone as all of it was dropped, or as its first message is
			// damaged. A message's place follows its length, of 4 bytes.
			if len(was) < 12 || binary.LittleEndian.Uint64(was[4:]) >= first[name] {
				return true
			}
		} else if len(now) < len(was) && bytes.HasPrefix(was, now) {
			return true
		}
	}
	return false
}
