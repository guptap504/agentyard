package setup

import (
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
)

func pages(ps map[string]string) harness.Fetch {
	return func(_ context.Context, url string) ([]byte, error) {
		if b, ok := ps[url]; ok {
			return []byte(b), nil
		}
		return nil, errors.New("asked for " + url)
	}
}

func TestNewestDevcontainer(t *testing.T) {
	const url = "https://registry.npmjs.org/@devcontainers/cli/latest"
	sum := sha512.Sum512([]byte("x"))
	good := "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
	r, err := NewestDevcontainer(t.Context(), pages(map[string]string{url: `{"version":"0.94.0","dist":{"integrity":"` + good + `"}}`}))
	if err != nil || r.Version != "0.94.0" || r.Sums[anyPlatform] != hex.EncodeToString(sum[:]) {
		t.Errorf("%+v %v", r, err)
	}
	for _, bad := range []string{
		`no json`, `{}`, `{"version":"0.94.0"}`, `{"version":"0.94.0","dist":{"integrity":"sha1-AAAA"}}`,
		`{"version":"0.94.0","dist":{"integrity":"sha512-!"}}`, `{"version":"0.94.0","dist":{"integrity":"sha512-AAAA"}}`,
		`{"version":"../../x","dist":{"integrity":"` + good + `"}}`,
	} {
		if r, err := NewestDevcontainer(t.Context(), pages(map[string]string{url: bad})); err == nil {
			t.Errorf("%s: %+v", bad, r)
		}
	}
}

func TestNewestNode(t *testing.T) {
	const index = "https://nodejs.org/dist/index.json"
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	list := `[{"version":"v27.1.0","lts":false},{"version":"v24.20.0","lts":"Krypton"},{"version":"v26.16.0","lts":"Lithium"},{"version":"v26.15.1","lts":"Lithium"}]`
	sums := a + "  node-v26.16.0-darwin-arm64.tar.gz\n" + b + "  node-v26.16.0-linux-x64.tar.gz\n" + b + "  node-v26.16.0-linux-x64.tar.xz\n"
	r, err := NewestNode(t.Context(), pages(map[string]string{index: list, "https://nodejs.org/dist/v26.16.0/SHASUMS256.txt": sums}))
	if err != nil || r.Version != "26.16.0" || len(r.Sums) != 2 || r.Sums["darwin/arm64"] != a || r.Sums["linux/amd64"] != b {
		t.Errorf("%+v %v", r, err)
	}
	for _, bad := range []string{`no json`, `[]`, `[{"version":"v27.1.0","lts":false}]`, `[{"version":"v26/../x","lts":"L"}]`} {
		if r, err := NewestNode(t.Context(), pages(map[string]string{index: bad})); err == nil {
			t.Errorf("%s: %+v", bad, r)
		}
	}
	if r, err := NewestNode(t.Context(), pages(map[string]string{index: list, "https://nodejs.org/dist/v26.16.0/SHASUMS256.txt": "../x  node-v26.16.0-linux-x64.tar.gz\n"})); err == nil {
		t.Errorf("a sum that's none: %+v", r)
	}
}

// devMachine was set up with Docker, and downloads the devcontainer CLI
// 9.8.7 and Node.js 98.7.0, besides what's in have. It has no node.
func devMachine(t *testing.T) (m *machine, files map[string][]byte) {
	cli := func(says string) []byte { return gz(tarOf(t, []entry{{name: "package/devcontainer.js", body: says}})) }
	node := func(v string) []byte {
		return gz(tarOf(t, []entry{{name: "node-v" + v + "-linux-arm64/bin/node", body: "node " + v}, {name: "node-v" + v + "-linux-arm64/README.md", body: "x"}}))
	}
	files = map[string][]byte{
		"https://registry.npmjs.org/@devcontainers/cli/-/cli-9.8.7.tgz": cli("new"),
		"https://registry.npmjs.org/@devcontainers/cli/-/cli-9.8.6.tgz": cli("old"),
		nodeURL("98.7.0", "linux/arm64"):                                node("98.7.0"),
		nodeURL("98.6.0", "linux/arm64"):                                node("98.6.0"),
	}
	m = newMachine(t, false, nil)
	m.o.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		b, ok := files[r.URL.String()]
		if !ok {
			return nil, errors.New("offline: " + r.URL.Host)
		}
		return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Body: io.NopCloser(bytes.NewReader(b))}, nil
	})}
	m.o.Run = func(_ context.Context, name string, args ...string) ([]byte, error) {
		b, err := os.ReadFile(name)
		return []byte(strings.Replace(string(b), "node ", "v", 1)), err
	}
	was := theirNodes
	theirNodes = nil
	know := func(name, v, platform, url string) {
		sum := shaOf(files[url])
		if name == Devcontainer {
			s := sha512.Sum512(files[url])
			sum = hex.EncodeToString(s[:])
		}
		harness.Know(name, harness.Release{Version: v, Sums: map[string]string{platform: sum}})
	}
	for _, v := range []string{"9.8.6", "9.8.7"} {
		know(Devcontainer, v, anyPlatform, "https://registry.npmjs.org/@devcontainers/cli/-/cli-"+v+".tgz")
	}
	for _, v := range []string{"98.6.0", "98.7.0"} {
		know(Node, v, "linux/arm64", nodeURL(v, "linux/arm64"))
	}
	t.Cleanup(func() {
		theirNodes = was
		harness.Use(Devcontainer, "")
		harness.Use(Node, "")
	})
	b, _ := json.Marshal(Manifest{Pins: pins(), Sandbox: SandboxNone, Rex: &Tool{Path: m.o.Home}, GVisor: &GVisor{}, Container: &Container{Engine: "/docker", Kind: "docker"}})
	if err := writeFile(manifestFile(m.o.Home), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return m, files
}

// What runs is the version in use, also in a home that was set up before
// with another; one that can't be had gives way to one that's here, and what
// ran is what's said.
func TestDevcontainerInUseIsTheOneThatRuns(t *testing.T) {
	m, files := devMachine(t)
	runs := func(cli, node, script, bin string) {
		t.Helper()
		got, err := EnsureDevcontainer(t.Context(), m.o, m.rep())
		if err != nil {
			t.Fatal(err)
		}
		s, _ := os.ReadFile(got.Script)
		n, _ := os.ReadFile(got.Node)
		if got.Version != cli || got.NodeVersion != node || string(s) != script || string(n) != bin {
			t.Errorf("%+v runs %q on %q", got, s, n)
		}
		if man, ok := m.o.load(); !ok || man.Container.CLI != got.Script || man.Container.Node != got.Node || man.Container.Engine != "/docker" {
			t.Errorf("recorded: %v %+v", ok, man.Container)
		}
		if !RunsOwnNode(m.o.Home) {
			t.Error("it runs on agentyard's node")
		}
	}
	use := func(cli, node string) { harness.Use(Devcontainer, cli); harness.Use(Node, node) }
	use("9.8.6", "98.6.0")
	runs("9.8.6", "98.6.0", "old", "node 98.6.0")

	// Installed beside: the ones in use stay in use.
	if _, err := InstallDevcontainer(t.Context(), m.o, m.rep(), "9.8.7"); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallNode(t.Context(), m.o, m.rep(), "98.7.0"); err != nil {
		t.Fatal(err)
	}
	runs("9.8.6", "98.6.0", "old", "node 98.6.0")
	use("9.8.7", "98.7.0")
	runs("9.8.7", "98.7.0", "new", "node 98.7.0")

	// Going back needs no download.
	clear(files)
	use("9.8.6", "98.6.0")
	runs("9.8.6", "98.6.0", "old", "node 98.6.0")

	// Ones that can't be had: the one that ran last goes on, though there's
	// a newer one here, and it says so.
	m.events = nil
	use(DevcontainerCLIVersion, NodeVersion)
	runs("9.8.6", "98.6.0", "old", "node 98.6.0")
	if !m.said(progress.Warn, StepContainer, "agents go on with the devcontainer CLI 9.8.6") || !m.said(progress.Warn, StepContainer, "agents go on with Node.js 98.6.0") {
		t.Errorf("said %+v", m.events)
	}
	// It's gone too: the newest that didn't fail here.
	if err := os.RemoveAll(filepath.Dir(cliScript(m.o.Home, "9.8.6"))); err != nil {
		t.Fatal(err)
	}
	harness.Avoid(Devcontainer, "9.8.7")
	if got, err := EnsureDevcontainer(t.Context(), m.o, m.rep()); err == nil {
		t.Errorf("one that failed here: %+v", got)
	}
	harness.Avoid(Devcontainer, "")
	runs("9.8.7", "98.6.0", "new", "node 98.6.0")

	// The machine's own node is used only while agentyard's can't be had.
	own := filepath.Join(t.TempDir(), "node")
	if err := os.WriteFile(own, []byte("node 99.0.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	theirNodes = []string{own}
	if got, err := EnsureDevcontainer(t.Context(), m.o, m.rep()); err != nil || got.NodeVersion != "98.6.0" || !RunsOwnNode(m.o.Home) {
		t.Errorf("with a node of the machine's too: %+v %v", got, err)
	}
	use("9.8.7", "98.6.0")
	runs("9.8.7", "98.6.0", "new", "node 98.6.0")
	nodes := nodeDirs(m.o.Home)
	if err := os.Rename(nodes, nodes+"-away"); err != nil {
		t.Fatal(err)
	}
	if node, cli := findCLI(m.o); node != own || cli == "" {
		t.Errorf("setup finds %q %q", node, cli)
	}
	m.events = nil
	if got, err := EnsureDevcontainer(t.Context(), m.o, m.rep()); err != nil || got.Node != own || got.NodeVersion != "" || RunsOwnNode(m.o.Home) || !m.said(progress.Warn, StepContainer, "agents go on with Node.js at "+own) {
		t.Errorf("offline, the machine's is all there is: %+v %v", got, err)
	}
	os.RemoveAll(nodes) // the download's empty folder
	if err := os.Rename(nodes+"-away", nodes); err != nil {
		t.Fatal(err)
	}
	runs("9.8.7", "98.6.0", "new", "node 98.6.0")

	// Only what's kept stays.
	RemoveDevcontainers(t.Context(), m.o, Devcontainer, nil)
	RemoveDevcontainers(t.Context(), m.o, Node, []string{"98.7.0"})
	for p, want := range map[string]bool{
		cliScript(m.o.Home, "9.8.7"): false,
		nodeBin(m.o.Home, "98.6.0"):  false, nodeBin(m.o.Home, "98.7.0"): true,
	} {
		if fileExists(p) != want {
			t.Errorf("%s: there %v", p, !want)
		}
	}
}

func TestInstallDevcontainerRefuses(t *testing.T) {
	m, files := devMachine(t)
	files["https://registry.npmjs.org/@devcontainers/cli/-/cli-9.8.7.tgz"] = files["https://registry.npmjs.org/@devcontainers/cli/-/cli-9.8.6.tgz"]
	files[nodeURL("98.7.0", "linux/arm64")] = files[nodeURL("98.6.0", "linux/arm64")]
	if _, err := InstallDevcontainer(t.Context(), m.o, m.rep(), "9.8.7"); err == nil || !strings.Contains(err.Error(), "SHA-512") {
		t.Errorf("another file: %v", err)
	}
	if _, err := InstallNode(t.Context(), m.o, m.rep(), "98.7.0"); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Errorf("another file: %v", err)
	}
	for _, v := range []string{"1.2.3", "../x"} {
		if _, err := InstallDevcontainer(t.Context(), m.o, m.rep(), v); err == nil {
			t.Errorf("devcontainer CLI %s", v)
		}
		if _, err := InstallNode(t.Context(), m.o, m.rep(), v); err == nil {
			t.Errorf("Node.js %s", v)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(Dir(m.o.Home), "*", "*")); len(left) != 0 {
		t.Errorf("left %v", left)
	}
	if _, err := EnsureDevcontainer(t.Context(), m.o, m.rep()); err == nil {
		t.Error("nothing here, and nothing to be had")
	}
}
