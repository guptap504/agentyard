package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"
)

func die(f string, a ...any) {
	fmt.Fprintf(os.Stderr, "p12: "+f+"\n", a...)
	os.Exit(1)
}

func main() {
	if len(os.Args) < 2 {
		die("usage: p12 view|dump|attach -sock S -s SESSION [-b BLOCK]")
	}
	cmd := os.Args[1]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	sock := fs.String("sock", os.Getenv("P12_SOCK"), "Rex server socket")
	sess := fs.String("s", "", "session label or id")
	block := fs.String("b", "", "block id (default: the session's focused block)")
	out := fs.String("o", "stream.bin", "dump: file for the raw stream")
	secs := fs.Int("t", 3, "dump: seconds to record")
	detach := fs.String("detach", "ctrl-\\", "attach: detach key")
	fs.Parse(os.Args[2:])
	if *sock == "" || *sess == "" {
		die("-sock and -s are required")
	}
	ctx := context.Background()
	ct, err := DialControl(ctx, *sock)
	if err != nil {
		die("%v", err)
	}
	defer ct.Close()
	sid, bid, view, err := resolve(ctx, ct, *sess, *block)
	if err != nil {
		die("%v", err)
	}
	switch cmd {
	case "view":
		fmt.Println(string(view))
		fmt.Println("session", sid, "block", bid)
	case "dump":
		st, err := OpenStream(ctx, *sock, ct, sid, bid)
		if err != nil {
			die("%v", err)
		}
		f, _ := os.Create(*out)
		rctx, cancel := context.WithTimeout(ctx, time.Duration(*secs)*time.Second)
		for {
			b, err := st.Read(rctx)
			if err != nil {
				break
			}
			f.Write(b)
		}
		cancel()
		f.Close()
		st.Close()
		fmt.Printf("nonce %d keep %dms bytes %d -> %s\n", st.Nonce, st.Keep, st.Recv, *out)
	case "bench":
		if err := bench(ctx, *sock, ct, sid, bid, *secs*100); err != nil {
			die("%v", err)
		}
	case "attach":
		if err := attach(ctx, *sock, ct, sid, bid, *detach); err != nil {
			die("%v", err)
		}
	default:
		die("unknown command %q", cmd)
	}
}

// resolve finds the session by label or id, attaches to it, and picks the block.
func resolve(ctx context.Context, ct *Control, sess, block string) (sid, bid string, view json.RawMessage, err error) {
	var list struct {
		Sessions []struct {
			ID    string `json:"session_id"`
			Label string `json:"label"`
		} `json:"sessions"`
	}
	if err = ct.Call(ctx, "session.list", map[string]any{}, &list); err != nil {
		return
	}
	for _, s := range list.Sessions {
		if s.ID == sess || s.Label == sess {
			sid = s.ID
		}
	}
	if sid == "" {
		return "", "", nil, fmt.Errorf("no session %q", sess)
	}
	if err = ct.Call(ctx, "session.attach", map[string]any{"session_id": sid}, &view); err != nil {
		return
	}
	if block != "" {
		return sid, block, view, nil
	}
	bid, err = focusedBlock(view)
	return sid, bid, view, err
}

// focusedBlock reads the active window's focused block from a session view
// (session.view's shape, either at the top level or under "view").
func focusedBlock(view json.RawMessage) (string, error) {
	type win struct {
		ID             string `json:"window_id"`
		FocusedBlockID string `json:"focused_block_id"`
	}
	type sv struct {
		ActiveWindowID string `json:"active_window_id"`
		Windows        []win  `json:"windows"`
	}
	var top struct {
		sv
		View *sv `json:"view"`
	}
	if err := json.Unmarshal(view, &top); err != nil {
		return "", err
	}
	v := top.sv
	if top.View != nil {
		v = *top.View
	}
	for _, w := range v.Windows {
		if w.ID == v.ActiveWindowID && w.FocusedBlockID != "" {
			return w.FocusedBlockID, nil
		}
	}
	return "", fmt.Errorf("no focused block in the session view (pass -b)")
}
