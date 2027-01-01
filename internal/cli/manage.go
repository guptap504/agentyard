package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/detect"
	"github.com/guptap504/agentyard/internal/ui"
)

// Managing a machine's agents from the one that set it up (the app's add
// dialog, remove, and its folder picker there). The machine that dials in
// over ssh is this machine's own user, so its daemon answers these with
// the same code the app runs here (daemon.Options.Manage).

// Manage requests, and what they carry.
const (
	manageToolchains   = "toolchains"    // pathParams → []detect.Found
	manageDirs         = "dirs"          // pathParams → ui.Dirs
	managePlanAdd      = "plan_add"      // ui.AddRequest → ui.AddPlan, Opaque a token
	manageAdd          = "add"           // tokenParams → nameResult
	manageRemove       = "remove"        // agentParams → {}
	managePurge        = "remove_purge"  // agentParams → {}: remove, and delete its sandbox and state
	manageRemoval      = "removal"       // agentParams → ui.Removal: what those take with them
	manageSettings     = "settings"      // agentParams → ui.Settings
	manageSaveSettings = "save_settings" // saveParams → {}
	manageOwnLogin     = "own_login"     // ownLoginParams → {}
	manageSubagent     = "subagent"      // agentParams → config.SubagentFields
	manageSaveSubagent = "save_subagent" // saveSubParams → {}
	manageAllow        = "allow_links"   // allowParams → {}
	manageIsolation    = "isolation"     // isolationParams → {}
)

// isolationParams is the machine's default: "" for its best.
type isolationParams struct {
	Isolation string `json:"isolation"`
}

type saveParams struct {
	Agent    string      `json:"agent"`
	Settings ui.Settings `json:"settings"`
}

type saveSubParams struct {
	Agent    string                `json:"agent"` // web/review
	Subagent config.SubagentFields `json:"subagent"`
	New      bool                  `json:"new,omitempty"`
}

// ownLoginParams has Agent sign in to Harness itself, for it alone.
type ownLoginParams struct {
	Agent   string `json:"agent"`
	Harness string `json:"harness"`
}

// allowParams are links to allow, each from an agent to another, by their
// addresses there: one of the two is that machine's own.
type allowParams struct {
	Links [][2]string `json:"links"`
}

type pathParams struct {
	Path string `json:"path"`
}

type tokenParams struct {
	Token string `json:"token"`
}

type agentParams struct {
	Agent string `json:"agent"`
}

type nameResult struct {
	Name string `json:"name"`
}

// manager answers manage requests on the machine being managed: plans
// wait here for their add, by token, for a while.
type manager struct {
	b     *uiBackend
	mu    sync.Mutex
	next  int
	plans map[string]plannedAdd
}

type plannedAdd struct {
	plan ui.AddPlan
	at   time.Time
	done bool // added: asked again, its answer was lost on the way
}

const planTTL = 30 * time.Minute

func newManager(env Env) *manager {
	return &manager{b: newUIBackend(env), plans: map[string]plannedAdd{}}
}

func (m *manager) handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case manageToolchains:
		var p pathParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return m.b.localToolchains(p.Path), nil
	case manageDirs:
		var p pathParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return listDirs(m.b.env.UserHome, p.Path)
	case managePlanAdd:
		var req ui.AddRequest
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, err
		}
		req.Host = ""
		plan, err := m.b.PlanAdd(ctx, req)
		if taken := (*folderTaken)(nil); errors.As(err, &taken) {
			// The machine that asks knows whether it lists that one.
			return ui.AddPlan{Request: req, Dir: taken.Dir, Name: taken.Name, Already: taken.Name}, nil
		}
		if err != nil {
			return nil, err
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		for k, p := range m.plans {
			if time.Since(p.at) > planTTL {
				delete(m.plans, k)
			}
		}
		m.next++
		tok := "r" + strconv.Itoa(m.next)
		m.plans[tok] = plannedAdd{plan: plan, at: time.Now()}
		plan.Opaque = tok
		return plan, nil
	case manageAdd:
		var p tokenParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		m.mu.Lock()
		pa, ok := m.plans[p.Token]
		m.mu.Unlock()
		if !ok {
			return nil, errors.New("that plan is gone: work it out again")
		}
		if pa.done {
			if mesh, err := config.LoadMesh(m.b.meshFile(), m.b.env.UserHome); err != nil {
				return nil, err
			} else if p := mesh.Project(pa.plan.Name); p == nil || !config.SameFolder(p.Path, pa.plan.Dir) {
				return nil, errors.New("that plan is gone: work it out again") // removed since
			}
			return nameResult{Name: pa.plan.Name}, nil
		}
		if err := m.b.Add(ctx, pa.plan); err != nil {
			return nil, err // the plan stays, to try again
		}
		pa.done = true
		m.mu.Lock()
		m.plans[p.Token] = pa
		m.mu.Unlock()
		return nameResult{Name: pa.plan.Name}, nil
	case manageRemove, managePurge, manageRemoval, manageSettings, manageSubagent:
		var p agentParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		if err := m.ownAgent(p.Agent); err != nil {
			return nil, err
		}
		switch method {
		case manageSettings:
			return m.b.Settings(p.Agent)
		case manageSubagent:
			return m.b.Subagent(p.Agent)
		case manageRemoval:
			return m.b.Removal(ctx, p.Agent)
		}
		return struct{}{}, m.b.Remove(ctx, p.Agent, method == managePurge)
	case manageSaveSettings:
		var p saveParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		if err := m.ownAgent(p.Agent); err != nil {
			return nil, err
		}
		return struct{}{}, m.b.SaveSettings(p.Agent, p.Settings)
	case manageSaveSubagent:
		var p saveSubParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		if err := m.ownAgent(p.Agent); err != nil {
			return nil, err
		}
		return struct{}{}, m.b.SaveSubagent(p.Agent, p.Subagent, p.New)
	case manageOwnLogin:
		var p ownLoginParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		if err := m.ownAgent(p.Agent); err != nil {
			return nil, err
		}
		return struct{}{}, m.b.OwnLogin(p.Agent, p.Harness)
	case manageAllow:
		var p allowParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return struct{}{}, m.allow(p.Links)
	case manageIsolation:
		var p isolationParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return struct{}{}, m.b.DefaultIsolation(ctx, "", p.Isolation)
	}
	return nil, fmt.Errorf("unknown request %q (this machine's agentyard may be older: update it in Machines)", method)
}

// allow writes links between this machine's agents and others in its
// mesh.yaml, where the others' are listed too.
func (m *manager) allow(links [][2]string) error {
	var theirs []config.Address
	for _, l := range links {
		own := 0
		for _, addr := range l {
			a, err := config.ParseAddress(addr)
			if err != nil {
				return err
			}
			if a.Host != "" {
				theirs = append(theirs, a)
				continue
			}
			own++
			if err := m.ownAgent(a.Name); err != nil {
				return err
			}
		}
		if own != 1 {
			return fmt.Errorf("%s to %s isn't a link between an agent of this machine and another's", l[0], l[1])
		}
	}
	for _, a := range theirs {
		if err := config.AddRemoteProject(m.b.meshFile(), m.b.env.UserHome, a.Name, a.Host); err != nil {
			return err
		}
	}
	for _, l := range links {
		if err := m.b.Peer(l[0], l[1], true); err != nil {
			return err
		}
	}
	return nil
}

// ownAgent checks that agent is one of this machine's own projects.
func (m *manager) ownAgent(agent string) error {
	mesh, err := config.LoadMesh(m.b.meshFile(), m.b.env.UserHome)
	if err != nil {
		return err
	}
	if mesh.Project(config.MainOf(agent)) == nil {
		return fmt.Errorf("%s isn't a project of %s", agent, mesh.SelfName())
	}
	return nil
}

// listDirs is a folder's subfolders, for picking a project folder on a
// machine without a file dialog: "" is the home folder.
func listDirs(home, path string) (ui.Dirs, error) {
	if strings.TrimSpace(path) == "" {
		path = "~"
	}
	dir, err := config.ExpandPath(path, home)
	if err != nil {
		return ui.Dirs{}, err
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return ui.Dirs{}, err
	}
	out := ui.Dirs{Path: config.AbbrevPath(dir, home), Git: isDir(filepath.Join(dir, ".git")), Dirs: []ui.Dir{}}
	if parent := filepath.Dir(dir); parent != dir {
		out.Parent = config.AbbrevPath(parent, home)
	}
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		if !e.IsDir() {
			if e.Type()&os.ModeSymlink == 0 || !isDir(full) {
				continue
			}
		}
		out.Dirs = append(out.Dirs, ui.Dir{Name: e.Name(), Git: isDir(filepath.Join(full, ".git"))})
	}
	slices.SortFunc(out.Dirs, func(a, b ui.Dir) int {
		if a.Git != b.Git { // repositories first
			if a.Git {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// ---- the managing side

// hostManager is a daemon connection that relays manage requests.
type hostManager interface {
	Manage(ctx context.Context, host, method string, params, out any) error
}

func (b *uiBackend) manage(ctx context.Context, host, method string, params, out any) error {
	src, err := b.src(ctx)
	if err != nil {
		return err
	}
	hm, ok := src.(hostManager)
	if !ok {
		return errors.New("this daemon can't manage other machines: agentyard daemon restart")
	}
	if err := hm.Manage(ctx, host, method, params, out); err != nil {
		if strings.Contains(err.Error(), "unknown method manage") {
			return errors.New("the daemon here is older than this app: agentyard daemon restart")
		}
		return err
	}
	return nil
}

// remoteEntry says whether agent (an address, or a name as someone typed
// it: config.FindProject) is declared here as running on another host, and
// its name there. A bare name that this machine's own agent has is that
// agent, whatever other machines have.
func (b *uiBackend) remoteEntry(agent string) (host, name string, ok bool) {
	m, err := config.LoadMesh(b.meshFile(), b.env.UserHome)
	if err != nil {
		return "", "", false
	}
	if a, err := config.ParseAddress(agent); err == nil && a.Sub != "" {
		return a.Host, a.There(), a.Host != "" && m.ProjectAt(a.Main()) != nil
	}
	if p, _ := m.FindProject(agent); p != nil && p.Host != "" {
		return p.Host, p.Name, true
	}
	return "", "", false
}

// remotePlan is a plan worked out on another machine: its token there.
type remotePlan struct {
	Host, Token string
	// Listed is a project there already, which is only listed here.
	Listed string
}

func (b *uiBackend) planAddOn(ctx context.Context, req ui.AddRequest) (ui.AddPlan, error) {
	if len(req.Peers) > 0 {
		return ui.AddPlan{}, fmt.Errorf("peers across machines aren't set in the add dialog yet: add %s without peers", req.Path)
	}
	var plan ui.AddPlan
	if err := b.manage(ctx, req.Host, managePlanAdd, req, &plan); err != nil {
		return ui.AddPlan{}, err
	}
	if plan.Repo == nil && strings.Contains(plan.Note, config.SpecFileName) {
		// That agentyard is from before a repo spec was asked about: the new
		// agent's first start there takes all of it.
		return ui.AddPlan{}, fmt.Errorf("%s on %s has a %s, and %s's agentyard is too old to say what it asks for before it applies: update it in Machines first", req.Path, req.Host, config.SpecFileName, req.Host)
	}
	tok, _ := plan.Opaque.(string)
	plan.Opaque = remotePlan{Host: req.Host, Token: tok}
	plan.Request = req
	m, merr := config.LoadMesh(b.meshFile(), b.env.UserHome)
	if plan.Already != "" {
		// Listed here too, there's nothing to add. Else an add's answer was
		// lost, the machine was removed here and added again, or someone
		// added the project there.
		if merr != nil {
			return ui.AddPlan{}, merr
		}
		if m.ProjectAt(config.Address{Name: plan.Already, Host: req.Host}) != nil {
			return ui.AddPlan{}, &folderTaken{Name: plan.Already, Dir: plan.Dir, short: req.Path + " on " + req.Host}
		}
		plan.Name, plan.Opaque = plan.Already, remotePlan{Host: req.Host, Listed: plan.Already}
	}
	if merr == nil {
		// A name this computer or a third machine has is free there.
		if why := m.HostNameTaken(plan.Name); why != "" {
			return plan, errors.New(why)
		}
	}
	if plan.Already != "" {
		plan.Note = "It's already project " + plan.Name + " on " + req.Host + ", with settings of its own there, which stay as they are. This computer's mesh.yaml will list it as " + plan.Name + "@" + req.Host + "."
		return plan, nil
	}
	plan.Note = strings.TrimSpace(plan.Note + " It's added to " + req.Host + "'s own mesh.yaml, and this computer's lists it as " + plan.Name + "@" + req.Host + ".")
	return plan, nil
}

func (b *uiBackend) addOn(ctx context.Context, rp remotePlan) error {
	res := nameResult{Name: rp.Listed}
	if rp.Listed == "" {
		if err := b.manage(ctx, rp.Host, manageAdd, tokenParams{Token: rp.Token}, &res); err != nil {
			return err
		}
	}
	if err := config.AddRemoteProject(b.meshFile(), b.env.UserHome, res.Name, rp.Host); err != nil {
		return fmt.Errorf("%s was added on %s, but not here: %w", res.Name, rp.Host, err)
	}
	return nil
}

func (b *uiBackend) Dirs(ctx context.Context, host, path string) (ui.Dirs, error) {
	if host == "" {
		return listDirs(b.env.UserHome, path)
	}
	var d ui.Dirs
	err := b.manage(ctx, host, manageDirs, pathParams{Path: path}, &d)
	return d, err
}

func (b *uiBackend) Toolchains(ctx context.Context, host, path string) ([]detect.Found, error) {
	if host == "" {
		return b.localToolchains(path), nil
	}
	var found []detect.Found
	if err := b.manage(ctx, host, manageToolchains, pathParams{Path: path}, &found); err != nil {
		return []detect.Found{}, err
	}
	if found == nil {
		found = []detect.Found{}
	}
	return found, nil
}

func (b *uiBackend) localToolchains(path string) []detect.Found {
	dir, err := config.ExpandPath(path, b.env.UserHome)
	if err != nil {
		return []detect.Found{} // not a folder yet: nothing to show
	}
	found := detect.FoundIn(dir)
	if found == nil {
		found = []detect.Found{}
	}
	return found
}
