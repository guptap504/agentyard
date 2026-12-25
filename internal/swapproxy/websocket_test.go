package swapproxy

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// dialWS opens a WebSocket through the proxy, as a harness does.
func dialWS(t *testing.T, c *http.Client, url string, h http.Header) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ws, res, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPClient: c, HTTPHeader: h})
	if ws != nil {
		ws.SetReadLimit(4 << 20)
		t.Cleanup(func() { ws.CloseNow() })
	}
	return ws, res, err
}

func readWS(t *testing.T, ws *websocket.Conn) (websocket.MessageType, []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	typ, b, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return typ, b
}

// A WebSocket upgrade is swapped like any request; then the socket is
// relayed both ways, its messages as they are.
func TestWebSocket(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "token")
	const real = "real-ws-secret-7c1e"
	os.WriteFile(secret, []byte(real+"\n"), 0o600)
	up, roots := upstream(t)
	logs := &logBuf{}
	p := startLog(t, t.Context(), t.TempDir(), up, roots, logs)
	ph, err := p.Bind("ws-login", "", secret, []string{wsHost})
	if err != nil {
		t.Fatal(err)
	}
	c := client(t, p, roots)

	ws, res, err := dialWS(t, c, "wss://"+wsHost+"/ws", http.Header{"Authorization": {"Bearer " + ph}})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	// The upstream saw the secret in the upgrade; the 101's echo of it is
	// scrubbed back to the placeholder.
	if e := res.Header.Get("X-Echo"); strings.Contains(e, real) || !strings.Contains(e, "auth=Bearer "+ph) {
		t.Errorf("101 headers not scrubbed: %q", e)
	}
	if _, b := readWS(t, ws); reverse(strings.TrimPrefix(string(b), "auth:")) != wsHost+" auth=Bearer "+real+" key=" {
		t.Errorf("upgrade not swapped: %q", b)
	}
	// Messages aren't rewritten, either way: a placeholder in one reaches
	// the upstream as the placeholder (its echo proves it).
	msg := `{"type":"response.create","token":"` + ph + `"}`
	if err := ws.Write(t.Context(), websocket.MessageText, []byte(msg)); err != nil {
		t.Fatal(err)
	}
	if typ, b := readWS(t, ws); typ != websocket.MessageText || string(b) != "echo:"+msg {
		t.Errorf("text message: %v %q", typ, b)
	}
	// A large binary message, in frames, both ways.
	big := bytes.Repeat([]byte{0, 1, 2, 3, 0xff}, 300_000)
	if err := ws.Write(t.Context(), websocket.MessageBinary, big); err != nil {
		t.Fatal(err)
	}
	if typ, b := readWS(t, ws); typ != websocket.MessageBinary || !bytes.Equal(b, append([]byte("echo:"), big...)) {
		t.Errorf("binary message: %v, %d bytes", typ, len(b))
	}
	// Several in flight at once keep their order.
	for i := range 20 {
		ws.Write(t.Context(), websocket.MessageText, []byte{'a' + byte(i)})
	}
	for i := range 20 {
		if _, b := readWS(t, ws); string(b) != "echo:"+string(rune('a'+i)) {
			t.Fatalf("message %d: %q", i, b)
		}
	}
	if err := ws.Close(websocket.StatusNormalClosure, "bye"); err != nil {
		t.Errorf("close: %v", err)
	}

	// The secret rotates under a harness's next socket.
	os.WriteFile(secret, []byte("real-ws-secret-rotated"), 0o600)
	ws2, _, err := dialWS(t, c, "wss://"+wsHost+"/ws", http.Header{"Authorization": {"Bearer " + ph}})
	if err != nil {
		t.Fatal(err)
	}
	if _, b := readWS(t, ws2); !strings.Contains(reverse(string(b[5:])), "Bearer real-ws-secret-rotated") {
		t.Errorf("after rotation: %q", b)
	}
	ws2.Close(websocket.StatusNormalClosure, "")

	// No placeholder: through the swap host untouched.
	ws3, _, err := dialWS(t, c, "wss://"+wsHost+"/ws", http.Header{"Authorization": {"Bearer mine"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, b := readWS(t, ws3); !strings.Contains(reverse(string(b[5:])), "auth=Bearer mine") {
		t.Errorf("no placeholder: %q", b)
	}
	ws3.Close(websocket.StatusNormalClosure, "")

	// A host the proxy doesn't swap for is spliced, WebSocket and all.
	ws4, _, err := dialWS(t, c, "wss://"+other+"/ws", http.Header{"Authorization": {"Bearer " + ph}})
	if err != nil {
		t.Fatal(err)
	}
	if _, b := readWS(t, ws4); !strings.Contains(reverse(string(b[5:])), "auth=Bearer "+ph) {
		t.Errorf("spliced socket: %q", b)
	}
	ws4.Close(websocket.StatusNormalClosure, "")

	// Refused before any upgrade: the placeholder at a swap host its
	// binding doesn't name (another binding's), and a secret that isn't
	// there.
	if _, err := p.Bind("other-login", "", secret, []string{anthropic}); err != nil {
		t.Fatal(err)
	}
	if _, res, err := dialWS(t, c, "wss://"+anthropic+"/ws", http.Header{"Authorization": {"Bearer " + ph}}); err == nil || res == nil || res.StatusCode != 403 {
		t.Errorf("another host: %v %v", err, res)
	}
	os.Remove(secret)
	if _, res, err := dialWS(t, c, "wss://"+wsHost+"/ws", http.Header{"Authorization": {"Bearer " + ph}}); err == nil || res == nil || res.StatusCode != 502 {
		t.Errorf("no secret: %v %v", err, res)
	}
	if l := logs.String(); strings.Contains(l, "real-ws-secret") || !strings.Contains(l, "ws-login") {
		t.Errorf("log: %s", l)
	}
}

// A path-limited binding's WebSocket at another path is refused.
func TestWebSocketPathRefused(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "token")
	os.WriteFile(secret, []byte("real-ws-path"), 0o600)
	up, roots := upstream(t)
	p := start(t, t.Context(), t.TempDir(), up, roots)
	ph, err := p.BindRoutes("ws-limited", "", secret, []Route{{Host: wsHost, Paths: []string{"/v1/realtime"}}})
	if err != nil {
		t.Fatal(err)
	}
	_, res, err := dialWS(t, client(t, p, roots), "wss://"+wsHost+"/ws", http.Header{"Authorization": {"Bearer " + ph}})
	if err == nil || res == nil || res.StatusCode != 403 {
		t.Errorf("a path the binding doesn't cover: %v %v", err, res)
	}
}

// A socket that's open when its login is taken away is closed; one whose
// login only changed stays.
func TestWebSocketEndsWithItsLogin(t *testing.T) {
	defer func(d time.Duration) { lookEvery = d }(lookEvery)
	lookEvery = 20 * time.Millisecond
	secret := filepath.Join(t.TempDir(), "token")
	os.WriteFile(secret, []byte("real-ws-secret-1"), 0o600)
	up, roots := upstream(t)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	p := startLog(t, ctx, t.TempDir(), up, roots, &logBuf{})
	ph, err := p.Bind("ws-login", "", secret, []string{wsHost})
	if err != nil {
		t.Fatal(err)
	}
	ws, _, err := dialWS(t, client(t, p, roots), "wss://"+wsHost+"/ws", http.Header{"Authorization": {"Bearer " + ph}})
	if err != nil {
		t.Fatal(err)
	}
	readWS(t, ws)
	os.WriteFile(secret, []byte("real-ws-secret-2"), 0o600)
	time.Sleep(5 * lookEvery)
	if err := ws.Write(t.Context(), websocket.MessageText, []byte("a")); err != nil {
		t.Fatal(err)
	}
	if _, b := readWS(t, ws); string(b) != "echo:a" {
		t.Errorf("after a change: %q", b)
	}
	if err := os.Remove(secret); err != nil {
		t.Fatal(err)
	}
	rctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, _, err := ws.Read(rctx); err == nil || rctx.Err() != nil {
		t.Errorf("still open without its login: %v", err)
	}
}
