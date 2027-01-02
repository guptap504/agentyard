package connectors

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/guptap504/agentyard/internal/sys"
)

// Moved is an account on its way to another machine: all there is of it. It
// has the user's sign-in, so it goes from machine to machine, and is shown or
// written nowhere between.
type Moved struct {
	Called string            `json:"called"`
	Source string            `json:"source"`
	SignIn json.RawMessage   `json:"sign_in,omitempty"`
	Access map[string]Access `json:"access,omitempty"`
	Talk   *Talk             `json:"talk,omitempty"`
}

// Pack gives an account, to have it on another machine. It stays here until
// Gave.
func (s *Set) Pack(id string) (Moved, error) {
	m, c, err := s.with(id)
	if err != nil {
		return Moved{}, err
	}
	out := Moved{Called: m.Name}
	if out.Source, err = s.source(m.Plugin); err != nil {
		return Moved{}, err
	}
	access, err := s.access()
	if err != nil {
		return Moved{}, err
	}
	out.Access = access[id]
	if c.Chat != "" {
		t, err := s.Talk(id)
		if err != nil {
			return Moved{}, err
		}
		out.Talk = &t
	}
	out.SignIn = s.kept(id)
	return out, nil
}

// kept is the file of a sign-in, once no request of it is being renewed.
func (s *Set) kept(id string) json.RawMessage {
	s.renew.Lock()
	defer s.renew.Unlock()
	b, err := sys.ReadAtomic(s.secretFile(id))
	if err != nil || !json.Valid(b) {
		return nil
	}
	return b
}

// Gave takes away an account that's on another machine now. It doesn't if the
// sign-in was renewed since Pack gave it: a service may take each only once,
// and the other machine has the one before.
func (s *Set) Gave(id string, signIn json.RawMessage) error {
	if hash(string(s.kept(id))) != hash(string(signIn)) {
		return errors.New("its sign-in was renewed just then, so it stays where it was: try again")
	}
	return s.Remove(id)
}

// Unpack makes an account of what Pack gave on another machine, whose agents
// are named as they are from here.
func (s *Set) Unpack(m Moved) (id string, err error) {
	c, replaces, err := s.Review(m.Source)
	if err != nil {
		return "", err
	}
	var h held
	if len(m.SignIn) > 0 && json.Unmarshal(m.SignIn, &h) != nil {
		return "", errors.New("its sign-in can't be read")
	}
	if replaces { // what's here stays as it is, if the sign-in goes with it
		here, err := s.get(c.Name)
		if err != nil {
			return "", err
		}
		if h.in() && h.For != signedFor(here) {
			return "", fmt.Errorf("%s is another version there, which needs a sign-in of its own: have both machines use the same one first", c.Title)
		}
		id, err = s.Make(c.Name, m.Called)
		if err != nil {
			return "", err
		}
		c = here
	} else if _, id, err = s.Add(m.Source, m.Called); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = s.Remove(id)
			if !replaces {
				_ = s.RemovePlugin(c.Name)
			}
			id = ""
		}
	}()
	if h.in() || h.ClientID != "" {
		s.mu.Lock()
		err = s.hold(id, c, h)
		s.mu.Unlock()
		if err != nil {
			return id, err
		}
	}
	for _, agent := range slices.Sorted(maps.Keys(m.Access)) {
		if err := s.SetAccess(id, agent, m.Access[agent]); err != nil {
			return id, err
		}
	}
	if m.Talk != nil && c.Chat != "" {
		if err := s.SetTalk(id, *m.Talk); err != nil {
			return id, err
		}
		if m.Talk.User != nil {
			return id, s.PairTalk(id, m.Talk.User)
		}
	}
	return id, nil
}
