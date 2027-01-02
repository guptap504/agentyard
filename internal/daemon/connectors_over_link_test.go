package daemon

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/control"
)

// testConnectorsOverTheLink: a's user connects a service on b from a, signing
// in with a's browser. It's b's alone, and b has no say on a's.
func testConnectorsOverTheLink(t *testing.T, ctx context.Context, a, b *Daemon) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.FormValue("code") != "the-code" || r.FormValue("code_verifier") == "" {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":"invalid_grant"}`)
			return
		}
		fmt.Fprint(w, `{"access_token":"made-up","refresh_token":"made-up-too","token_type":"Bearer","expires_in":3600}`)
	}))
	t.Cleanup(srv.Close)
	source := strings.ReplaceAll(`connector { name = "notes", title = "Notes", hosts = { "127.0.0.1" }, sign_in = oauth { authorize = "AT/auth", token = "AT/token", scopes = {} } }
tool { name = "all", about = "All the notes", run = function() return {} end }`, "AT", srv.URL)
	do := func(p control.ConnectorsParams) control.ConnectorsAnswer {
		t.Helper()
		r, err := a.Connectors(ctx, p)
		if err != nil {
			t.Fatalf("%s: %v", p.Action, err)
		}
		return r
	}
	on := func(host string) []connectors.Info {
		t.Helper()
		return do(control.ConnectorsParams{Action: control.ConnectorsList, Host: host}).Connectors
	}
	id := do(control.ConnectorsParams{Action: control.ConnectorsAdd, Host: "b", Source: source, Called: "Mine"}).ID
	if here, there := on(""), on("b"); len(here) != 0 || len(there) != 1 || there[0].ID != id || there[0].Signed {
		t.Fatalf("a has %+v, b %+v", here, there)
	}

	// The browser comes back to a.
	in := func(with string) string {
		t.Helper()
		to, err := url.Parse(do(control.ConnectorsParams{Action: control.ConnectorsSignIn, Host: "b", ID: id, ClientID: "app"}).URL)
		if err != nil {
			t.Fatal(err)
		}
		q := to.Query()
		get := func(query string) string {
			res, err := http.Get(q.Get("redirect_uri") + "/?" + query)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			b, _ := io.ReadAll(res.Body)
			return res.Status + string(b)
		}
		if got := get("code=the-code&state=wrong"); !strings.HasPrefix(got, "404") {
			t.Errorf("an answer that nobody asked for: %s", got)
		}
		return get(with + "&state=" + url.QueryEscape(q.Get("state")))
	}
	if got := in("error=access_denied"); !strings.Contains(got, "Not signed in") || !strings.Contains(got, "said no") {
		t.Errorf("a no: %s", got)
	}
	if got := in("code=the-code"); !strings.Contains(got, "Signed in") || !strings.Contains(got, "Mine") {
		t.Errorf("a yes: %s", got)
	}
	waitUntil(t, "it's signed in", 10*time.Second, func() bool { x := on("b")[0]; return x.Signed && !x.Signing })

	// b's agents are named as a names them.
	do(control.ConnectorsParams{Action: control.ConnectorsAccess, Host: "b", ID: id, Agent: "y@b", Access: connectors.Read})
	if x := on("b")[0]; len(x.Access) != 1 || x.Access["y@b"] != connectors.Read {
		t.Errorf("%+v", x.Access)
	}
	if l, err := b.Connectors(ctx, control.ConnectorsParams{Action: control.ConnectorsList}); err != nil || l.Connectors[0].Access["y"] != connectors.Read {
		t.Errorf("%+v %v", l.Connectors, err)
	}
	// So may a's, which b doesn't know.
	do(control.ConnectorsParams{Action: control.ConnectorsAccess, Host: "b", ID: id, Agent: "x", Access: connectors.Ask})
	if x := on("b")[0]; len(x.Access) != 2 || x.Access["x"] != connectors.Ask {
		t.Errorf("%+v", x.Access)
	}
	if l, err := b.Connectors(ctx, control.ConnectorsParams{Action: control.ConnectorsList}); err != nil || l.Connectors[0].Access["x@a"] != connectors.Ask {
		t.Errorf("%+v %v", l.Connectors, err)
	}
	if _, err := b.Connectors(ctx, control.ConnectorsParams{Action: control.ConnectorsAccess, ID: id, Agent: "nobody@a", Access: connectors.Read}); err == nil {
		t.Error("b's own user may let in an agent that b doesn't know")
	}

	do(control.ConnectorsParams{Action: control.ConnectorsEverywhere, Host: "b", Name: "notes"})
	if got := do(control.ConnectorsParams{Action: control.ConnectorsText, Name: "notes"}).Text; got == nil || got.Source != source {
		t.Errorf("a's is %+v", got)
	}
	if here := on(""); len(here) != 0 {
		t.Errorf("the account came along: %+v", here)
	}
	for _, p := range []control.ConnectorsParams{{Action: control.ConnectorsList, Host: "a"}, {Action: control.ConnectorsText, Host: "a", Name: "notes"}} {
		if _, err := b.Connectors(ctx, p); err == nil {
			t.Errorf("b may %s on a", p.Action)
		}
	}
	do(control.ConnectorsParams{Action: control.ConnectorsDrop, Host: "b", Name: "notes"})
	if there := on("b"); len(there) != 0 {
		t.Errorf("b still has %+v", there)
	}
	do(control.ConnectorsParams{Action: control.ConnectorsDrop, Name: "notes"})
}
