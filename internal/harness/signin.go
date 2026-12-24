package harness

import "errors"

// Signing in: a login to reuse that isn't there, and how the user makes one
// with the harness's own program.

// Place is somewhere a harness's login was looked for on the host.
type Place struct {
	Kind string `json:"kind"` // PlaceFile, PlaceItem, PlaceEnv or PlaceCommand
	Name string `json:"name"` // the path, item, variable or command line
	// Store names the OS store an item is in ("macOS Keychain").
	Store string `json:"store,omitempty"`
	// Note is why it couldn't be looked in ("": it was, and holds none).
	Note string `json:"note,omitempty"`
}

// Kinds of Place.
const (
	PlaceFile    = "file"
	PlaceItem    = "item"
	PlaceEnv     = "env"
	PlaceCommand = "command"
)

// FilePlace is a file, by path.
func FilePlace(path string) Place { return Place{Kind: PlaceFile, Name: path} }

// CommandPlace is a program asked for a login.
func CommandPlace(line string) Place { return Place{Kind: PlaceCommand, Name: line} }

// EnvPlaces are variables of the user's login shell.
func EnvPlaces(keys ...string) []Place {
	out := make([]Place, len(keys))
	for i, k := range keys {
		out[i] = Place{Kind: PlaceEnv, Name: k}
	}
	return out
}

type nowhere struct {
	error
	places []Place
}

func (e *nowhere) Unwrap() error { return e.error }

// Nowhere is err (one that wraps ErrNoLogin) with the places that were
// looked in: PlacesOf reads them back.
func Nowhere(err error, places ...Place) error { return &nowhere{err, places} }

// PlacesOf are the places err, and every error it wraps or joins, says
// were looked in, in the order they were.
func PlacesOf(err error) []Place {
	var out []Place
	add := func(p Place) {
		for i, o := range out {
			if o.Kind == p.Kind && o.Name == p.Name && o.Store == p.Store {
				if o.Note == "" {
					out[i].Note = p.Note
				}
				return
			}
		}
		out = append(out, p)
	}
	var walk func(error)
	walk = func(err error) {
		if err == nil {
			return
		}
		if n, ok := err.(*nowhere); ok {
			for _, p := range n.places {
				add(p)
			}
		}
		switch u := err.(type) {
		case interface{ Unwrap() error }:
			walk(u.Unwrap())
		case interface{ Unwrap() []error }:
			for _, e := range u.Unwrap() {
				walk(e)
			}
		}
	}
	walk(err)
	return out
}

// ErrNotReusable means the host has a login of the harness that agentyard
// can't give an agent; an adapter's own error for it says why. A new
// sign-in of another kind is one way out of it.
var ErrNotReusable = errors.New("the login there can't be reused")

type notReusable string

func (e notReusable) Error() string     { return string(e) }
func (e notReusable) Is(err error) bool { return err == ErrNotReusable }

// NotReusable is an adapter's own ErrNotReusable, worded as text.
func NotReusable(text string) error { return notReusable(text) }

// SignIn is how the user signs in to a harness on the host, with its own
// program, home and environment: agentyard runs it in a terminal the user
// sees, and only looks at the host's login (HostLogin.Find) again.
type SignIn struct {
	// Args are the program's arguments; RemoteArgs those for a machine
	// whose browser the user doesn't see (nil: Args).
	Args, RemoteArgs []string
	// Pick are what the user chooses from first, its ID going after the
	// arguments: for a harness whose sign-in needs a provider named.
	Pick []SignInPick
	// Then is what to do in it, when that isn't plain ("").
	Then string
	// Adds: a new sign-in goes beside the ones there, so it helps when
	// those can't be reused.
	Adds bool
	// Stays: the program goes on once signed in, as the harness itself, so
	// it's ended when the login is found.
	Stays bool
	// Instead says what to do when the program can't sign in here ("": it
	// can).
	Instead string
}

// SignInPick is one choice of SignIn.Pick.
type SignInPick struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// Argv is the program's arguments for a sign-in, with pick's ID (the first
// of Pick when it names none of them).
func (s SignIn) Argv(remote bool, pick string) []string {
	args := s.Args
	if remote && s.RemoteArgs != nil {
		args = s.RemoteArgs
	}
	args = append([]string{}, args...)
	if len(s.Pick) == 0 {
		return args
	}
	id := s.Pick[0].ID
	for _, p := range s.Pick {
		if p.ID == pick {
			id = p.ID
		}
	}
	return append(args, id)
}

// AgentSignIn is a login made in one agent's own window, for it alone.
type AgentSignIn struct {
	// How is what to do in its window.
	How string
	// Why it can't be done under this isolation ("": it can).
	Why string
}
