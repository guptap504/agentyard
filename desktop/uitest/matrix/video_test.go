package matrix

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/uitest/auto"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/mockmodel"
)

// TestVideo records the site's video (site/media/demo.mp4): the real app, its
// daemon, Rex and OpenCode, with three projects whose agents give each other
// tasks. Only what their model says is written here, as no login is used. It
// runs when AGENTYARD_VIDEO is a folder for the pictures, one for each frame,
// and frames.txt, which ffmpeg's concat reads:
//
//	ffmpeg -f concat -safe 0 -i frames.txt -vf "fps=15,scale=1600:-2:flags=lanczos,format=yuv420p" \
//	  -c:v libx264 -preset veryslow -crf 21 -tune animation -movflags +faststart -map_metadata -1 -an demo.mp4
//
// The app is an end-to-end build; for a picture of 1600×1020 its fake screen
// (third_party/mygo/internal/fake, Surface.Scale) was built at 1.25, and with
// no room for Windows' buttons in the title bar (TitleBarRoom, Right: 0), as
// the picture has none.
// AGENTYARD_VIDEO_TOOLS has the rex and opencode to use: nothing is downloaded.
func TestVideo(t *testing.T) {
	out, tools := os.Getenv("AGENTYARD_VIDEO"), os.Getenv("AGENTYARD_VIDEO_TOOLS")
	if out == "" || tools == "" {
		t.Skip("AGENTYARD_VIDEO and AGENTYARD_VIDEO_TOOLS aren't set")
	}
	w := newWorld(t, nil)
	for _, f := range [][2]string{{"rex", w.in("m", "runtime", "bin", "rex")}, {"opencode", w.in("h", ".local", "bin", "opencode")}, {"opencode", w.in("b", "opencode")}} {
		if err := os.MkdirAll(filepath.Dir(f[1]), 0o700); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(f[1])
		if err := os.Link(filepath.Join(tools, f[0]), f[1]); err != nil {
			t.Fatal(err)
		}
	}
	mm, err := mockmodel.Listen("127.0.0.1:0", videoScript())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mm.Close)
	t.Cleanup(func() { // what was asked, to put a take right
		for i, q := range mm.Requests() {
			t.Logf("%d turn=%d called=%s %s: %.300q results=%.600v", i, q.Turn, q.ToolCalled, q.Model, q.UserText, q.ToolResults)
			if q.Turn >= 0 {
				_ = os.WriteFile(filepath.Join(out, "last-request.json"), q.Body, 0o600)
			}
		}
	})
	w.logins("opencode")
	conf, _ := json.Marshal(map[string]any{"provider": map[string]any{"anthropic": map[string]any{
		"name":    "for this video",
		"options": map[string]any{"baseURL": mm.URL() + "/v1"},
		"models":  map[string]any{"claude-sonnet-5-5": map[string]any{"name": "Scripted model"}},
	}}})

	if err := removeAll(w.in("h", "code")); err != nil { // an earlier take's
		t.Fatal(err)
	}
	for name, files := range videoProjects {
		dir := w.in("h", "code", name)
		for f, text := range files {
			w.put(filepath.Join(dir, f), text)
		}
		w.put(filepath.Join(dir, "opencode.json"), string(conf)) // with a config folder of its own it reads no other
		for _, a := range [][]string{{"init", "-q"}, {"add", "."}, {"commit", "-q", "-m", "first"}} {
			g := exec.Command("git", a...)
			g.Dir, g.Env = dir, w.env()
			if b, err := g.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v: %s", a, err, b)
			}
		}
	}
	w.put(w.in("m", "mesh.yaml"), `version: 1
defaults: { harness: opencode, model: anthropic/claude-sonnet-5-5, isolation: none, permissions: skip }
projects:
  web:
    path: ~/code/web
    subagents:
      review: { description: Reads each change before it's done }
  api: { path: ~/code/api }
  trainer: { path: ~/code/trainer }
peers:
  web: [api, trainer]
  api: [web]
  trainer: [web]
`)
	w.put(w.in("a", "prefs.json"), `{"theme": "dark", "terminal-size": 16}`)
	w.put(w.in("a", "window-state.json"), `{"main": {"x": 0, "y": 0, "width": 1280, "height": 816}}`)
	w.keepOpenCode(tools)
	w.open()
	w.pass.Store(false)
	// review too: one that starts for a task may ask OpenCode's own free model,
	// if the task is there before its login is.
	for _, a := range []string{"web", "api", "trainer", "web/review"} {
		if b, err := w.ay("up", a); err != nil {
			w.picture("failed")
			t.Fatal(err, b)
		}
	}
	for _, a := range []string{"web/review", "api", "trainer", "web"} {
		if _, err := w.ready(cell{Name: a, Harness: "opencode"}, 2*time.Minute); err != nil {
			w.picture("failed")
			t.Fatal(err)
		}
		if a == "web/review" {
			continue // the video doesn't open it
		}
		if err := w.show(a); err != nil { // its terminal is drawn once
			w.picture("failed")
			t.Fatal(err)
		}
		time.Sleep(2 * time.Second)
	}
	if err := w.click(want{Role: "textField", Label: "Terminal"}); err != nil {
		w.picture("failed")
		t.Fatal(err)
	}
	time.Sleep(time.Second)

	stop := w.film(out)
	err = w.videoStory()
	stop()
	if err != nil {
		t.Error(err)
	}
	if n := mm.Remaining(); n > 0 { // somebody failed, and the picture shows it
		t.Errorf("%d of the script's turns weren't said: not a take to use", n)
	}
}

// keepOpenCode has agentyard stay with the OpenCode that's there, as a person
// who keeps a version does: else each page says that a newer one is ready.
func (w *world) keepOpenCode(tools string) {
	b, err := exec.Command(filepath.Join(tools, "opencode"), "--version").Output()
	if err != nil {
		w.t.Fatal(err)
	}
	version := strings.TrimPrefix(strings.TrimSpace(strings.TrimPrefix(string(b), "opencode")), " v")
	version = strings.TrimPrefix(version, "v")
	a, _ := harness.Get("opencode")
	sums := map[string]string{}
	for _, all := range a.Info().Artifacts {
		for platform := range all {
			sums[platform] = strings.Repeat("0", 64) // it's never downloaded
		}
	}
	kept, _ := json.Marshal(map[string]any{"opencode": map[string]any{"kept": true, "kept_at": time.Now(), "looked": time.Now(), "next": time.Now().Add(24 * time.Hour),
		"in_use": harness.Release{Version: version, Sums: sums}, "worked": []string{version}}})
	w.put(w.in("m", "harnesses.json"), string(kept))
}

// videoStory is what the person does while it's filmed.
func (w *world) videoStory() error {
	time.Sleep(900 * time.Millisecond)
	for _, r := range videoAsk {
		if err := w.c.Input(map[string]any{"type": "text", "text": string(r)}); err != nil {
			return err
		}
		time.Sleep(24 * time.Millisecond)
	}
	time.Sleep(400 * time.Millisecond)
	if err := w.c.Key("Enter"); err != nil {
		return err
	}
	for _, s := range []struct {
		after time.Duration
		to    string
	}{{3200 * time.Millisecond, "api"}, {3200 * time.Millisecond, "trainer"}, {3200 * time.Millisecond, "web"}} {
		time.Sleep(s.after)
		if err := w.show(s.to); err != nil {
			return err
		}
	}
	err := w.until(40*time.Second, "the last words", func() (bool, string) {
		s, err := w.screenOf(cell{Name: "web"})
		return err == nil && strings.Contains(s, "Nothing changes for"), tail(s, 900)
	})
	time.Sleep(4500 * time.Millisecond)
	return err
}

// film takes pictures of the window, as fast as they come, until it's stopped.
func (w *world) film(out string) (stop func()) {
	c, err := auto.Dial(w.in("a.sock"))
	if err != nil {
		w.t.Fatal(err)
	}
	end, done := make(chan bool), make(chan bool)
	go func() {
		defer close(done)
		defer c.Close()
		var list strings.Builder
		var last time.Time
		for n := 0; ; n++ {
			at, file := time.Now(), fmt.Sprintf("f%04d.png", n)
			if err := c.Picture(filepath.Join(out, file)); err != nil {
				w.t.Error(err)
				return
			}
			if n > 0 {
				fmt.Fprintf(&list, "duration %.3f\n", at.Sub(last).Seconds())
			}
			last = at
			fmt.Fprintf(&list, "file '%s'\n", file)
			select {
			case <-end:
				if err := os.WriteFile(filepath.Join(out, "frames.txt"), []byte(list.String()), 0o600); err != nil {
					w.t.Error(err)
				}
				return
			default:
				time.Sleep(time.Until(at.Add(66 * time.Millisecond)))
			}
		}
	}()
	return func() { close(end); <-done }
}

const videoAsk = "Show each customer's plan on the profile page. Ask api for the field, and trainer whether it uses it."

var videoProjects = map[string]map[string]string{
	"web": {
		"README.md":      "# web\n\nThe shop's pages.\n",
		"src/profile.js": "export function profile(user) {\n  return `\n    <h1>${user.name}</h1>\n    <p>${user.email}</p>\n  `;\n}\n",
	},
	"api": {
		"README.md":       "# api\n\nThe shop's API.\n",
		"routes/users.js": "// GET /users/:id\nexport const user = (row) => ({\n  name: row.name,\n  email: row.email,\n  plan: row.plan, // \"free\", \"team\" or \"pro\"\n});\n",
	},
	"trainer": {
		"README.md": "# trainer\n\nTrains the model that suggests products.\n",
		"train.py":  "FEATURES = [\"country\", \"orders\", \"plan\"]\n\n\ndef row(user):\n    return [user[f] for f in FEATURES]\n",
	},
}

// videoScript is what the model of all four says. The tasks are t-1, t-2 and
// t-3, as they're the first ones here.
func videoScript() mockmodel.Script {
	on := func(match string, turns ...mockmodel.Turn) (out []mockmodel.Turn) {
		for _, t := range turns {
			out = append(out, t.On(match))
		}
		return out
	}
	task := func(to, text string, wait bool) mockmodel.Turn {
		return mockmodel.Call("a2a_send_task", map[string]any{"peer": to, "message": text, "wait": wait})
	}
	reply := func(id, text string) mockmodel.Turn {
		return mockmodel.Call("a2a_reply", map[string]any{"task_id": id, "summary": text})
	}
	read := func(file string) mockmodel.Turn { return mockmodel.Call("read", map[string]any{"path": file}) }
	var t []mockmodel.Turn
	add := func(more []mockmodel.Turn) { t = append(t, more...) }
	add(on("from api · task t-1]", mockmodel.Say("api has it already: `plan`. Waiting for trainer.").After(400*time.Millisecond)))
	add(on("from trainer · task t-2]",
		read("src/profile.js").After(500*time.Millisecond),
		mockmodel.Call("edit", map[string]any{"path": "src/profile.js", "oldString": "    <p>${user.email}</p>\n", "newString": "    <p>${user.email}</p>\n    <p>Plan: ${user.plan}</p>\n"}).After(700*time.Millisecond),
		task("web/review", "Check my change in src/profile.js: it shows the plan.", true).After(500*time.Millisecond),
		mockmodel.Say("Done. The profile page shows each customer's plan, and review has read the change.\n\nNothing changes for api or trainer.").After(600*time.Millisecond)))
	add(on("from web · task t-1]", read("routes/users.js").After(1500*time.Millisecond), reply("t-1", "It's `plan` in GET /users/:id: free, team or pro.").After(1300*time.Millisecond), mockmodel.Say("Told web: it's `plan`, and it's there already.").After(300*time.Millisecond)))
	add(on("from web · task t-2]", read("train.py").After(3200*time.Millisecond), reply("t-2", "Yes, I train on `plan`. Showing it changes nothing for me.").After(1800*time.Millisecond), mockmodel.Say("Told web: I use `plan`, and showing it is fine.").After(300*time.Millisecond)))
	add(on("from web · task t-3]", read("src/profile.js").After(900*time.Millisecond), reply("t-3", "Looks right: one line, and the field is always there.").After(900*time.Millisecond), mockmodel.Say("Told web: it looks right.").After(200*time.Millisecond)))
	add(on("on the profile page",
		task("api", "Which field has a customer's plan, and what can it be?", false).After(900*time.Millisecond),
		task("trainer", "Do you use a customer's plan? I'm about to show it.", false).After(500*time.Millisecond),
		mockmodel.Say("I've asked api and trainer. I'll go on when they answer.").After(400*time.Millisecond)))
	return mockmodel.Script{Turns: t, Default: mockmodel.Say("Ready."), Side: mockmodel.Say("The customer's plan"), Models: []string{"claude-sonnet-5-5"}}
}
