// Command standin is test.ps1's coding agent: built under the name of a
// harness's program (store.yml says which), it notes in AppData that it runs, as
// a coding agent keeps files there, and goes on until it's stopped. Once there's
// a file named open beside that note, it opens a page of its own in agentyard's
// browser and writes what it reads there to page.
//
// Run with the argument browser, as the test does, it has the daemon install the
// browser, as the app's Install button does.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/wire"
)

func main() {
	if slices.Contains(os.Args[1:], "--version") {
		fmt.Println("99.0.0") // newer than any, so agentyard installs none
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "browser" {
		if err := install(); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		return
	}
	dir := filepath.Join(os.Getenv("APPDATA"), "agentyard-store-test")
	if err := os.MkdirAll(dir, 0o755); err == nil {
		err = os.WriteFile(filepath.Join(dir, "ran"), []byte("x"), 0o644)
		fmt.Println("noted it:", err)
	}
	for ; ; time.Sleep(time.Second) {
		if os.Remove(filepath.Join(dir, "open")) != nil {
			continue
		}
		said, err := page()
		if err != nil {
			said += "\n" + err.Error()
		}
		_ = os.WriteFile(filepath.Join(dir, "page.new"), []byte(said), 0o644)
		_ = os.Rename(filepath.Join(dir, "page.new"), filepath.Join(dir, "page"))
	}
}

func install() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	ctx, stop := context.WithTimeout(context.Background(), 8*time.Minute)
	defer stop()
	c, err := control.Dial(ctx, filepath.Join(home, ".agentyard"))
	if err != nil {
		return err
	}
	return c.InstallBrowser(ctx, func(e progress.Event) {
		if e.Bytes == nil {
			fmt.Println("      " + e.Msg)
		}
	})
}

// page opens a page that only a browser can finish, through the MCP server that
// agentyard gave this agent.
func page() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer l.Close()
	go http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<title>Store test</title><body style='background:#ff00aa'><p id=p></p><script>p.textContent = 'six times seven is ' + 6 * 7</script>")
	}))
	config := ""
	for _, a := range os.Args[1:] {
		if filepath.Base(a) == "mcp.json" {
			config = a
		}
	}
	b, err := os.ReadFile(config)
	if err != nil {
		return "", err
	}
	var has struct {
		Servers map[string]struct {
			Command string
			Args    []string
			Env     map[string]string
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(b, &has); err != nil {
		return "", err
	}
	s, ok := has.Servers["agentyard"]
	if !ok {
		return "", errors.New("its MCP servers have no agentyard")
	}
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Minute)
	defer stop()
	cmd := sys.CommandContext(ctx, s.Command, s.Args...)
	cmd.Env = os.Environ()
	for k, v := range s.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	defer cmd.Wait()
	defer in.Close()
	lines := bufio.NewReader(out)
	said, id := "", 0
	ask := func(method string, params any) error {
		id++
		b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		if err != nil {
			return err
		}
		if _, err := in.Write(append(b, '\n')); err != nil {
			return err
		}
		for {
			line, err := lines.ReadBytes('\n')
			if err != nil {
				return fmt.Errorf("%s: %w", method, err)
			}
			var got struct {
				ID            int
				Result, Error json.RawMessage
			}
			if json.Unmarshal(line, &got) == nil && got.ID == id {
				said = string(got.Result) + string(got.Error)
				return nil
			}
		}
	}
	if err := ask("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "standin", "version": "1"}}); err != nil {
		return said, err
	}
	if _, err := io.WriteString(in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n"); err != nil {
		return said, err
	}
	if err := ask("tools/call", map[string]any{"name": wire.MethodBrowserOpen, "arguments": wire.BrowseParams{URL: "http://" + l.Addr().String() + "/"}}); err != nil {
		return said, err
	}
	opened := said
	err = ask("tools/call", map[string]any{"name": wire.MethodBrowserRead, "arguments": wire.BrowseParams{As: "text"}})
	return opened + "\n" + said, err
}
