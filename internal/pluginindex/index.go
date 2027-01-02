// Package pluginindex is the list of plugins that agentyard reads: what each
// is, and the files it's made of. A repository's CI makes it from its folders
// and serves it beside those files. Connectors have one (internal/connectors),
// and coding agents another (internal/harness/plugins), in the same format.
//
// It's read by agentyards of every age, so it only grows:
//   - What an agentyard doesn't know it leaves out: a field, or a whole plugin
//     of another kind.
//   - A plugin that needs more of agentyard than there was says a higher API.
//     An older agentyard lists it, and says that it needs a newer one.
//   - Format changes only if an older one would read it wrongly. That one says
//     that it has to be updated, so the old index stays where it is, and the
//     new one gets another address.
package pluginindex

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/plaintext"
)

const (
	Format = 1
	Name   = "index.json"
	// Most is how long a list may be, and getFor how long getting one, or a
	// file of a plugin, may take.
	Most   = 8 << 20
	getFor = 30 * time.Second

	// The kinds of plugin there are.
	Connector = "connector"
	Harness   = "harness"
)

// Index is the list.
type Index struct {
	Format  int      `json:"format"`
	Plugins []Plugin `json:"plugins"`
}

// Plugin is one of it.
type Plugin struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	API  int    `json:"api"` // what it needs of agentyard
	// Version goes up with each change, for a kind that agentyard keeps at
	// its newest by itself (0: one that the user updates).
	Version int    `json:"version,omitempty"`
	Title   string `json:"title"`
	About   string `json:"about"`
	Files   []File `json:"files"`
	// Folder is what it's listed under, "" for none: the folder of the
	// repository that its own is in, such as google.
	Folder string `json:"folder,omitempty"`
	// Connector is what one of that kind declares, in short. The script says
	// it in full, and is what the user is shown before it's added.
	Connector *Summary `json:"connector,omitempty"`
	// Harness is the same of a coding agent.
	Harness *HarnessSummary `json:"harness,omitempty"`

	// Newer: this agentyard is too old for it. It isn't in the index, nor is
	// From, the repository it's from if that isn't agentyard's own.
	Newer bool   `json:"newer,omitempty"`
	From  string `json:"from,omitempty"`
}

// File is one of a plugin's.
type File struct {
	Path   string `json:"path"`   // in the plugin's folder
	SHA256 string `json:"sha256"` // of what's in it
	At     string `json:"at"`     // where it is, from the index's address
}

// Summary is a connector in short.
type Summary struct {
	Hosts []string      `json:"hosts"`
	MCP   string        `json:"mcp,omitempty"` // it's that server, which says its tools
	Sign  string        `json:"sign_in"`       // the kind
	Tools []ToolSummary `json:"tools"`
}

// HarnessSummary is a coding agent in short: the hosts that it, its login and
// its installs go to, where it looks for a login, and the kinds of isolation
// it runs in.
type HarnessSummary struct {
	Hosts      []string `json:"hosts,omitempty"`
	Logins     []string `json:"logins,omitempty"`
	Isolations []string `json:"isolations,omitempty"`
}

// ToolSummary is a tool in short.
type ToolSummary struct {
	Name  string `json:"name"`
	About string `json:"about"`
	Write bool   `json:"write,omitempty"`
}

var (
	shaRE  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	nameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)
	fileRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*(\.[A-Za-z0-9_-]+)+$`)
)

// IsName reports whether a plugin can have that name.
func IsName(s string) bool { return nameRE.MatchString(s) }

// IsFile reports whether a plugin's file can have that name: it's directly in
// its folder, and the same on every system.
func IsFile(s string) bool { return len(s) <= 100 && fileRE.MatchString(s) }

// Script is the file that a plugin is, among those it has.
func (p *Plugin) Script() (File, bool) {
	i := slices.IndexFunc(p.Files, func(f File) bool { return f.Path == p.Name+".lua" })
	if i < 0 || !shaRE.MatchString(p.Files[i].SHA256) {
		return File{}, false
	}
	return p.Files[i], true
}

// whole says what's wrong with the files of a plugin of several.
func (p *Plugin) whole() error {
	seen := map[string]bool{}
	for _, f := range p.Files {
		if low := strings.ToLower(f.Path); !IsFile(f.Path) || seen[low] { // one file where capitals don't count
			return fmt.Errorf("%.80q is no file it can have", f.Path)
		} else {
			seen[low] = true
		}
		if !shaRE.MatchString(f.SHA256) || f.At == "" {
			return fmt.Errorf("the list doesn't say where its %s is", f.Path)
		}
	}
	return nil
}

// Read reads one that somebody else made, for the plugins of a kind that api
// is the newest of: what's wrong with a plugin leaves out that one. of is what
// they're called, such as connectors.
func Read(b []byte, kind, of string, api int) (list []Plugin, broken []string, err error) {
	var x struct {
		Format  int               `json:"format"`
		Plugins []json.RawMessage `json:"plugins"`
	}
	if err := json.Unmarshal(b, &x); err != nil || x.Format < 1 {
		return nil, nil, errors.New("what's there is no list of " + of)
	}
	if x.Format > Format {
		return nil, nil, errors.New("the list of " + of + " needs a newer agentyard")
	}
	seen := map[string]bool{}
	for _, raw := range x.Plugins {
		var is struct{ Name, Kind string }
		if json.Unmarshal(raw, &is) == nil && is.Kind != kind {
			continue
		}
		var p Plugin
		err := json.Unmarshal(raw, &p)
		_, ok := p.Script()
		p.Name, p.Newer, p.From = is.Name, p.API > api, ""
		switch {
		case !nameRE.MatchString(is.Name):
			broken = append(broken, "one has no name that can be used")
		case seen[is.Name]:
			broken = append(broken, is.Name+": it's there twice")
		case !p.Newer && (err != nil || !ok):
			broken = append(broken, is.Name+": the list doesn't say where its script is")
		case kind == Harness && !p.Newer && p.Version < 1:
			broken = append(broken, is.Name+": the list doesn't say which version it is")
		case kind == Harness && !p.Newer && p.whole() != nil:
			broken = append(broken, is.Name+": "+p.whole().Error())
		default:
			seen[p.Name] = true
			if !nameRE.MatchString(p.Folder) {
				p.Folder = ""
			}
			p.Title, p.About = cmp.Or(oneLine(p.Title), p.Name), oneLine(p.About)
			list = append(list, p)
		}
	}
	return list, broken, nil
}

func oneLine(s string) string { return strings.Join(strings.Fields(plaintext.Visible(s)), " ") }

// Hash is a file's SHA-256, in hex.
func Hash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ---- the folders of a repository

// Located is where a plugin is in a clone of its repository: a folder for
// each, itself in a folder of several or not.
type Located struct{ In, Name string }

func (p Located) Path() string { return filepath.Join(p.In, p.Name) }

// Named says what's wrong with the folder it's in.
func (p Located) Named() error {
	if p.In != "" && !nameRE.MatchString(p.In) {
		return fmt.Errorf("the folder %q has to be lower case letters, digits and _", p.In)
	}
	return nil
}

// Places finds them. A folder with none in it is one that's broken.
func Places(root *os.Root) ([]Located, error) {
	dirs := func(at string) (out []string, err error) {
		f, err := root.Open(at)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		des, err := f.ReadDir(-1)
		for _, de := range des {
			if de.IsDir() && !strings.HasPrefix(de.Name(), ".") {
				out = append(out, de.Name())
			}
		}
		slices.Sort(out)
		return out, err
	}
	is := func(p Located) bool {
		_, err := root.Stat(filepath.Join(p.Path(), p.Name+".lua"))
		return err == nil
	}
	top, err := dirs(".")
	if err != nil {
		return nil, err
	}
	var out []Located
	for _, name := range top {
		if is(Located{"", name}) {
			out = append(out, Located{"", name})
			continue
		}
		in, _ := dirs(name)
		if !slices.ContainsFunc(in, func(n string) bool { return is(Located{name, n}) }) {
			out = append(out, Located{"", name})
			continue
		}
		for _, n := range in {
			out = append(out, Located{name, n})
		}
	}
	slices.SortFunc(out, func(a, b Located) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.In, b.In)) })
	return out, nil
}

// ReadFile is a regular file of a plugin's folder, up to a byte more than
// most, so that whoever asks can say that it's too long.
func ReadFile(root *os.Root, at string, most int64) ([]byte, error) {
	if fi, err := root.Stat(at); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is no file", filepath.ToSlash(at))
	}
	f, err := root.Open(at)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, most+1))
}

// Write writes the index of list to the folder to, and the files, by where
// they are from there. A file's name has its hash, so those that are there
// stay: an index somebody still has names them.
func Write(to string, list []Plugin, files map[string][]byte) error {
	b, err := json.MarshalIndent(Index{Format: Format, Plugins: list}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(to, "files"), 0o755); err != nil {
		return err
	}
	for at, text := range files {
		if err := os.WriteFile(filepath.Join(to, filepath.FromSlash(at)), text, 0o644); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(to, Name), append(b, '\n'), 0o644)
}

// ---- getting it

// Secure reports whether u is https, or a server on this computer.
func Secure(u *url.URL) bool {
	return u.Host != "" && (u.Scheme == "https" || u.Scheme == "http" && Loopback(u.Host))
}

// Loopback reports whether host is this computer.
func Loopback(host string) bool {
	name, _, err := net.SplitHostPort(host)
	if err != nil {
		name = host
	}
	return name == "localhost" || name == "127.0.0.1"
}

// Get gets what's at an address, which may be told from that of the index.
// It's https, but for a server on this computer that has both.
func Get(ctx context.Context, home string, client *http.Client, index, at string, most int64) ([]byte, error) {
	if IsSSH(index) {
		return fromSSH(ctx, home, index, at, most)
	}
	base, err := url.Parse(index)
	if err != nil || !Secure(base) {
		return nil, fmt.Errorf("%q is no https:// address", index)
	}
	u, err := base.Parse(at)
	if err != nil || !Secure(u) || u.Scheme != "https" && u.Host != base.Host {
		return nil, fmt.Errorf("%q is no https:// address", at)
	}
	ctx, cancel := context.WithTimeout(ctx, getFor)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "agentyard")
	res, err := client.Do(req)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return nil, fmt.Errorf("%s didn't answer in time", u.Host)
	case err != nil:
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, &StatusError{u.Host, res.Status}
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, most+1))
	if err == nil && int64(len(b)) > most {
		err = fmt.Errorf("what %s has is over %d KB", u.Host, most>>10)
	}
	return b, err
}

// StatusError is an answer that isn't the file.
type StatusError struct{ Host, Status string }

func (e *StatusError) Error() string { return e.Host + " answered " + e.Status }
