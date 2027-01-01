package report

import (
	"cmp"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Known are the user's own names, which nothing about a text gives away.
type Known struct {
	Home     string            // the home folder
	User     []string          // the account, and the person's name
	Machines []string          // this computer's and the others'
	Agents   []string          // by address, name@machine for those elsewhere
	Folders  map[string]string // an agent's address: its project's folder
	// Public are names and hosts that aren't the user's though a text may
	// have them: the harnesses' own.
	Public []string
}

// Scrubber takes out of a text what says who or where the user is, and what
// could be a key. Each agent and machine has a number instead of its name, the
// same all through a report. What it leaves is shown to the user before
// anything goes anywhere: it needn't be perfect, but it errs on taking out.
type Scrubber struct {
	literal [][2]string // as they are, longest first
	words   [][2]string // where they're a word of their own
	agents  map[string]string
	hosts   map[string]string
	public  map[string]bool // in lower case
}

// plain are names that say nothing about anyone, and that agentyard's own
// messages use: an agent named so keeps its name in a sentence, or the
// sentence would make no sense.
var plain = map[string]bool{}

func init() {
	for w := range strings.FieldsSeq(`account admin agent agents agentyard api app auth backend bash browser build canvas check cli client
		code command computer config container core create daemon data db debug default demo desktop dev directory docker docs down
		editor env error event failed file files folder frontend git github go gvisor harness helper home host http image infra input install internal
		is it launch layer lead lib link linux local localhost log login machine main mcp mesh message messages mobile model mysql native network new node
		none npm open operation orchestrator output page path peer permission port process prod project proxy python queue ready
		reason release remote report request response restart rex root run running rust sandbox script server service session settings setup shell site
		smolvm spec ssh start state status step stop stopped system tab task template term terminal test tests the tool tools ubuntu ui up update user users version
		vm web website window windows worker working you zsh`) {
		plain[w] = true
	}
}

// NewScrubber knows the user's names. Agents and machines that a text may
// also have, as those since removed, are to be among them.
func NewScrubber(k Known) *Scrubber {
	s := &Scrubber{agents: map[string]string{}, hosts: map[string]string{}, public: map[string]bool{}}
	for _, p := range k.Public {
		s.public[strings.ToLower(p)] = true
	}
	for _, m := range k.Machines {
		s.machine(m)
	}
	for _, a := range k.Agents {
		if _, host, ok := strings.Cut(a, "@"); ok {
			s.machine(host)
		}
	}
	for _, a := range k.Agents {
		if a == "" || s.agents[a] != "" {
			continue
		}
		name, host, far := strings.Cut(a, "@")
		id := "agent-" + strconv.Itoa(len(s.agents)+1)
		if far {
			id += "@" + s.hosts[host]
			s.literal = append(s.literal, [2]string{a, id})
		}
		s.agents[a] = id
		s.word(name, id)
	}
	for a, dir := range k.Folders {
		id := s.agents[a]
		if id == "" {
			id = "project"
		}
		if len(strings.Trim(dir, `/\~`)) > 2 { // not a whole disk
			s.path(dir, "["+id+" folder]")
			if rest, ok := strings.CutPrefix(dir, "~"); ok && k.Home != "" {
				s.path(k.Home+rest, "["+id+" folder]")
			} else if rest, ok := strings.CutPrefix(dir, k.Home); ok && k.Home != "" {
				s.path("~"+rest, "["+id+" folder]")
			}
		}
	}
	if len(strings.Trim(k.Home, `/\`)) > 2 {
		s.path(k.Home, "~")
	}
	for _, u := range k.User {
		if utf8.RuneCountInString(u) >= 3 {
			s.word(u, "[user]")
		}
	}
	long := func(a, b [2]string) int { return cmp.Or(len(b[0])-len(a[0]), strings.Compare(a[0], b[0])) }
	slices.SortStableFunc(s.literal, long)
	slices.SortStableFunc(s.words, long)
	return s
}

func (s *Scrubber) plain(name string) bool {
	name = strings.ToLower(name)
	return plain[name] || s.public[name]
}

func (s *Scrubber) machine(name string) {
	if name == "" || s.hosts[name] != "" {
		return
	}
	s.hosts[name] = "machine-" + strconv.Itoa(len(s.hosts)+1)
	s.word(name, s.hosts[name])
	if short, _, ok := strings.Cut(name, "."); ok && len(short) > 2 && s.hosts[short] == "" && strings.ContainsFunc(short, unicode.IsLetter) {
		s.word(short, s.hosts[name])
	}
}

func (s *Scrubber) word(name, id string) {
	if !s.plain(name) && strings.ContainsFunc(name, unicode.IsLetter) {
		s.words = append(s.words, [2]string{name, id})
	}
}

// path has a folder's name out as this system writes it, and as JSON or Go
// quotes it.
func (s *Scrubber) path(dir, id string) {
	s.literal = append(s.literal, [2]string{dir, id})
	if strings.Contains(dir, `\`) {
		s.literal = append(s.literal, [2]string{strings.ReplaceAll(dir, `\`, `\\`), id}, [2]string{strings.ReplaceAll(dir, `\`, "/"), id})
	}
}

// Agent is an agent's number, for its name as the daemon gives it.
func (s *Scrubber) Agent(name string) string {
	if name == "" || name == "setup" { // this computer's, before any agent
		return name
	}
	if id := s.agents[name]; id != "" {
		return id
	}
	return "agent-?"
}

// Machine is a machine's number.
func (s *Scrubber) Machine(name string) string {
	if name == "" {
		return ""
	}
	return cmp.Or(s.hosts[name], "machine-?")
}

// Text is what agentyard or a program said, scrubbed.
func (s *Scrubber) Text(text string) string {
	text = s.names(secrets(text))
	return s.each(s.tokens(text, false), false)
}

// Own is what the user wrote, for others to read: the web addresses and the
// paths they gave stay, but for the home folder's and what a query holds.
func (s *Scrubber) Own(text string) string {
	text = s.names(secrets(text))
	return s.each(s.tokens(text, true), true)
}

func (s *Scrubber) names(text string) string {
	for _, l := range s.literal {
		text = replace(text, l[0], l[1], inName)
	}
	return homes.ReplaceAllStringFunc(text, func(m string) string {
		x := homes.FindStringSubmatch(m)
		if x[2] == "Shared" || x[2] == "linuxbrew" || x[2] == "Public" {
			return m
		}
		return x[1] + "~"
	})
}

// homes are other accounts' folders, as those of another machine.
var homes = regexp.MustCompile(`(?i)(^|[^\w.\]~-])(?:[a-z]:)?(?:[\\/]+(?:users|home)[\\/]+([^\\/\s"'<>|:;,)\]]+)|/root\b)`)

func (s *Scrubber) each(text string, own bool) string {
	for _, w := range s.words {
		text = replace(text, w[0], w[1], unicode.IsLetter)
	}
	if !own {
		text = said.ReplaceAllString(text, "“…”")
	}
	text = reached.ReplaceAllStringFunc(text, func(m string) string {
		x := reached.FindStringSubmatch(m)
		if strings.HasPrefix(x[2], "machine-") || s.known(x[2]) || s.plain(x[2]) || strings.EqualFold(x[2], "127.0.0.1") {
			return m
		}
		return x[1] + "[host]"
	})
	text = runsAs.ReplaceAllString(text, "${1}[user]")
	return others.ReplaceAllString(text, "using [computer]'s ")
}

var (
	said   = regexp.MustCompile(`“[^”]*(”|$)`) // agentyard quotes people and pages so
	runsAs = regexp.MustCompile(`(?i)\b((?:runs|running|signed in|logged in) as )[^\s,;.)\[]+`)
	// ssh and Go name a host as the user's own ssh settings do, which nothing
	// here has read.
	reached = regexp.MustCompile(`(?i)\b((?:connect to|connection to|connecting to|connected to|resolve|disconnected from|closed by|reset by|key for|lookup|ssh to)(?: address| host| hostname| user [^\s]+)? ["']?)([A-Za-z0-9_][\w.-]*\w)`)
	others  = regexp.MustCompile(`\busing [\w.-]+'s `)
)

func inName(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) }

// replace puts to in place of each from, in any case, that no character of
// the kind in goes on from before or after.
func replace(text, from, to string, in func(rune) bool) string {
	if from == "" {
		return text
	}
	var out strings.Builder
	n := len(from)
	last := 0
	for i := 0; i+n <= len(text); i++ {
		if !strings.EqualFold(text[i:i+n], from) {
			continue
		}
		before, _ := utf8.DecodeLastRuneInString(text[last:i])
		after, _ := utf8.DecodeRuneInString(text[i+n:])
		if i > last && in(before) || i+n < len(text) && in(after) {
			continue
		}
		out.WriteString(text[last:i])
		out.WriteString(to)
		last = i + n
		i = last - 1
	}
	return out.String() + text[last:]
}

var (
	pem      = regexp.MustCompile(`(?s)-----BEGIN [^-\n]+-----.*?(?:-----END [^-\n]+-----|$)`)
	header   = regexp.MustCompile(`(?i)\b((?:proxy-)?authorization|(?:set-)?cookie|x-[\w-]*(?:key|token))(["']?\s*[:=]\s*["']?)[^\n"']+`)
	bearer   = regexp.MustCompile(`(?i)\b(bearer )[^\s"',;]{8,}`)
	assigned = regexp.MustCompile(`(?i)([\w-]*(?:key|token|secret|passw(?:or)?d|passphrase|pwd|credential)s?)(["']?\s*[=:]\s*)("[^"\n]*"|'[^'\n]*'|[^\s"',;&)\]}]+)`)
	issued   = regexp.MustCompile(`\b(?:sk-|sk_|pk_|rk_|gh[a-z]_|github_pat_|glpat-|xox[a-z]-|xapp-|AKIA|ASIA|AIza|ya29\.|1//|eyJ|hf_|npm_|pypi-|dop_v1_|AGE-SECRET-KEY-)[\w./+=-]{8,}`)
	inURL    = regexp.MustCompile(`(://)[^\s/@"'<>]+@`)
)

func secrets(text string) string {
	text = pem.ReplaceAllString(text, "[key]")
	text = header.ReplaceAllString(text, "${1}${2}[key]")
	text = bearer.ReplaceAllString(text, "${1}[key]")
	text = inURL.ReplaceAllString(text, "${1}")
	text = issued.ReplaceAllString(text, "[key]")
	return assigned.ReplaceAllStringFunc(text, func(m string) string {
		x := assigned.FindStringSubmatch(m)
		v := strings.Trim(x[3], `"'`)
		name := strings.ToLower(x[1])
		sure := strings.Contains(x[2], "=") || strings.Contains(name, "secret") || strings.Contains(name, "pass") || strings.Contains(name, "pwd")
		number := len(v) < 9 && strings.Trim(v, "0123456789") == "" // tokens: 1200
		if v == "" || v == "[key]" || number && !strings.Contains(name, "pass") || !sure && len(v) < 16 && !strings.ContainsAny(v, "0123456789") {
			return m
		}
		return x[1] + x[2] + "[key]"
	})
}

// tokens' groups.
const (
	tURL = iota + 1
	tAccount
	tQuoted
	tPath
	tV6
	tV4
	tHost
	tRandom
)

var tokens = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^\s"'<>` + "`" + `]+)` +
	`|([\w.+%-]+@[\w.-]+\w)` +
	`|("(?:~|[A-Za-z]:)?[\\/][^"\n]*"|'(?:~|[A-Za-z]:)?[\\/][^'\n]*')` +
	`|((?:~|[A-Za-z]:)?[\\/]+[^\s"'<>|,;:()\[\]{}` + "`" + `]*)` +
	`|((?:[0-9a-fA-F]{0,4}:){2,}[0-9a-fA-F:.]*)` +
	`|(\d{1,3}(?:\.\d{1,3}){3})` +
	`|((?:[A-Za-z0-9_](?:[A-Za-z0-9_-]*[A-Za-z0-9_])?\.)+[A-Za-z]{2,}(?:/[^\s"'<>,;)\]]*)?)` +
	`|([A-Za-z0-9+_=-]{20,})`)

var inner = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)

func (s *Scrubber) tokens(text string, own bool) string {
	var out strings.Builder
	last := 0
	for _, m := range tokens.FindAllStringSubmatchIndex(text, -1) {
		t := text[m[0]:m[1]]
		before, _ := utf8.DecodeLastRuneInString(text[:m[0]])
		inside := m[0] > 0 && (inName(before) || strings.ContainsRune("_.-]~", before))
		out.WriteString(text[last:m[0]])
		last = m[1]
		kind := 1
		for m[2*kind] < 0 {
			kind++
		}
		t = s.token(kind, t, inside, own)
		if kind != tV4 && kind != tRandom { // in what stays of an address or a path
			t = inner.ReplaceAllStringFunc(t, func(m string) string {
				if a, err := netip.ParseAddr(m); err != nil || a.IsLoopback() || a.IsUnspecified() {
					return m
				}
				return "[ip]"
			})
		}
		out.WriteString(t)
	}
	return out.String() + text[last:]
}

func (s *Scrubber) token(kind int, t string, inside, own bool) string {
	switch kind {
	case tURL:
		return s.link(t, own)
	case tAccount:
		left, right, _ := strings.Cut(t, "@")
		if strings.HasPrefix(right, "machine-") || strings.HasPrefix(right, "v") && len(right) > 1 && right[1] >= '0' && right[1] <= '9' || right[0] >= '0' && right[0] <= '9' && strings.Count(right, ".") < 3 && !strings.Contains(left, ".") {
			return t // an agent, or a package's version
		}
		return "[account]"
	case tQuoted:
		return t[:1] + path(t[1:len(t)-1], own) + t[len(t)-1:]
	case tPath:
		if inside { // a/b
			return t
		}
		return path(t, own)
	case tV6:
		if a, err := netip.ParseAddr(strings.TrimRight(t, ".:")); err == nil && !a.IsLoopback() && !a.IsUnspecified() && !inside {
			return "[ip]"
		}
	case tV4:
		if a, err := netip.ParseAddr(t); err == nil && !a.IsLoopback() && !a.IsUnspecified() && !inside {
			return "[ip]"
		}
	case tHost:
		if !own && !inside {
			return s.host(t)
		}
	case tRandom:
		return random(t)
	}
	return t
}

// ours are the places on the web that agentyard itself deals with.
var ours = []string{"github.com", "githubusercontent.com", "ghcr.io", "npmjs.org", "pypi.org", "golang.org", "gopkg.in", "anthropic.com", "openai.com",
	"googleapis.com", "cef-builds.spotifycdn.com", "microsoft.com", "apple.com", "prashgu.pt"}

func (s *Scrubber) known(host string) bool {
	host = strings.ToLower(host)
	for h := host; ; {
		if s.public[h] && strings.Contains(h, ".") {
			return true
		}
		var more bool
		if _, h, more = strings.Cut(h, "."); !more {
			break
		}
	}
	return host == "localhost" || slices.ContainsFunc(ours, func(o string) bool { return host == o || strings.HasSuffix(host, "."+o) })
}

func (s *Scrubber) link(t string, own bool) string {
	tail := t[len(strings.TrimRight(t, `.,;:!?)]}*_`)):]
	t = strings.TrimSuffix(t, tail)
	scheme, rest, _ := strings.Cut(t, "://")
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		rest = rest[:i]
	}
	if strings.EqualFold(scheme, "file") {
		return scheme + "://" + path(rest, own) + tail
	}
	host, at, _ := strings.Cut(rest, "/")
	name, _, _ := strings.Cut(host, ":")
	if a, err := netip.ParseAddr(name); err == nil {
		if a.IsLoopback() || a.IsUnspecified() {
			return scheme + "://" + host + tail
		}
		return "[url]" + tail
	}
	switch {
	case own && strings.Contains(name, "."), strings.HasPrefix(at, "guptap504/agentyard") && strings.EqualFold(name, "github.com"):
		return scheme + "://" + rest + tail
	case s.known(name): // the path can name a repository or an account
		return scheme + "://" + host + tail
	}
	return "[url]" + tail
}

// system are folders every computer has, and agentyard's own.
var system = regexp.MustCompile(`(?i)^(?:/(?:bin|sbin|usr|etc|dev|proc|sys|lib|lib64|opt/homebrew|home/linuxbrew|run|var/log|System|v\d+|api)(?:/|$)|/Applications/(?:agentyard|Rex)\.app|/Library/Frameworks` +
	`|~[\\/]+\.agentyard(?:[\\/]|$)|~[\\/]+\.local[\\/]+(?:bin|share[\\/]+agentyard)(?:[\\/]|$)|~[\\/]+(?:Library[\\/]+Caches|\.cache|AppData[\\/]+Local)[\\/]+(?:agentyard|smolvm|rex)(?:[\\/]|$)|[a-z]:[\\/]+(?:Windows|Program Files(?: \(x86\))?)(?:[\\/]|$))`)

func path(t string, own bool) string {
	body := strings.TrimRight(t, ".")
	tail := t[len(body):]
	switch {
	case strings.Trim(body, `/\~`) == "", own, system.MatchString(body):
		return t
	case strings.HasPrefix(body, "~"):
		return "~/[path]" + tail
	}
	return "[path]" + tail
}

// host is a name with dots, and what may follow it: a computer's, not a
// file's or a function's.
func (s *Scrubber) host(t string) string {
	name, at, more := strings.Cut(t, "/")
	switch {
	case s.known(name) && more && !strings.HasPrefix(at, "guptap504/agentyard"):
		return name + "/[path]"
	case s.known(name):
		return t
	}
	switch strings.ToLower(name[strings.LastIndex(name, ".")+1:]) {
	case "app", "at", "be", "dev", "home", "in", "is", "it", "me", "no", "page", "site", "store", "to": // files, methods and prose have these too
		if strings.Count(name, ".") < 2 {
			return t
		}
	case "com", "net", "org", "io", "ai", "co", "us", "uk", "de", "fr", "eu", "au", "ca", "jp", "cn", "nl", "ch", "se", "ru", "br", "tv", "cloud", "tech", "xyz", "info", "biz", "edu", "gov",
		"mil", "local", "lan", "internal", "intranet", "corp", "arpa", "private", "online", "pt", "es", "pl", "dk", "fi", "nz", "sg", "kr", "za", "mx":
	default:
		return t
	}
	return "[host]"
}

var uuid = regexp.MustCompile(`^[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// random is a long run of letters and digits that no one would write: a key,
// or an id.
func random(t string) string {
	if uuid.MatchString(t) {
		return "[id]"
	}
	var upper, lower, digits int
	hex := true
	for _, c := range t {
		switch {
		case c >= '0' && c <= '9':
			digits++
		case c >= 'A' && c <= 'Z':
			upper++
			hex = hex && c <= 'F'
		case c >= 'a' && c <= 'z':
			lower++
			hex = hex && c <= 'f'
		default:
			hex = false
		}
	}
	if hex && len(t) >= 32 || digits >= 2 && upper >= 2 && lower >= 2 {
		return "[key]"
	}
	return t
}
