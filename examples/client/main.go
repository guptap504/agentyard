// A sample client of agentyard, with nothing but Go's standard library and
// docs/client-protocol.md. What follows -- is the command that connects:
//
//	go run ./examples/client list -- ssh me@server '~/.agentyard/bin/agentyard client --stdio'
//	go run ./examples/client watch -- ssh …
//	go run ./examples/client show api -- ssh …        an agent's terminal, to look at
//	go run ./examples/client type api 'hello' -- ssh …  types a line into it
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"slices"
	"time"
)

type message struct {
	Version string          `json:"jsonrpc"`
	ID      int             `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type client struct {
	in     io.WriteCloser
	out    *bufio.Scanner
	last   int
	before []message // notifications that came while waiting for an answer
}

func connect(command []string) (*client, error) {
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &client{in: in, out: bufio.NewScanner(out)}
	c.out.Buffer(nil, 64<<20)
	var hello struct{ Computer, Agentyard string }
	if err := c.call("hello", map[string]any{"min": 1, "max": 1, "name": "sample"}, &hello); err != nil {
		return nil, err
	}
	fmt.Fprintf(os.Stderr, "connected to %s, agentyard %s\n", hello.Computer, hello.Agentyard)
	return c, nil
}

// read is the next message. What isn't one, a login script printed.
func (c *client) read() (message, error) {
	for c.out.Scan() {
		var m message
		if json.Unmarshal(c.out.Bytes(), &m) == nil && m.Version == "2.0" {
			return m, nil
		}
	}
	return message{}, errors.Join(errors.New("the connection ended"), c.out.Err())
}

func (c *client) call(method string, params, result any) error {
	c.last++
	p, err := json.Marshal(params)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(message{Version: "2.0", ID: c.last, Method: method, Params: p})
	if _, err := c.in.Write(append(b, '\n')); err != nil {
		return err
	}
	for {
		m, err := c.read()
		switch {
		case err != nil:
			return err
		case m.Method != "":
			c.before = append(c.before, m)
		case m.ID != c.last:
		case m.Error != nil:
			return errors.New(m.Error.Message)
		case result != nil:
			return json.Unmarshal(m.Result, result)
		default:
			return nil
		}
	}
}

func (c *client) next() (message, error) {
	if len(c.before) > 0 {
		m := c.before[0]
		c.before = c.before[1:]
		return m, nil
	}
	return c.read()
}

type state struct {
	Agents []struct {
		Address, State, Harness, Path string
		NeedsYou                      bool `json:"needs_you"`
	}
}

func (s state) print() {
	for _, a := range s.Agents {
		you := ""
		if a.NeedsYou {
			you = "  needs you"
		}
		fmt.Printf("%-24s %-9s %-9s %s%s\n", a.Address, a.State, a.Harness, a.Path, you)
	}
}

func main() {
	log.SetFlags(0)
	at := slices.Index(os.Args, "--")
	if at < 2 || at == len(os.Args)-1 {
		log.Fatal("usage: client list | watch | show <agent> | type <agent> <text>  -- <command that connects>")
	}
	if err := run(os.Args[1:at], os.Args[at+1:]); err != nil {
		log.Fatal(err)
	}
}

func run(args, command []string) error {
	c, err := connect(command)
	if err != nil {
		return err
	}
	defer c.in.Close()
	switch {
	case args[0] == "list":
		var s state
		if err := c.call("state.get", nil, &s); err != nil {
			return err
		}
		s.print()
		return nil
	case args[0] == "watch":
		var s state
		if err := c.call("state.watch", nil, &s); err != nil {
			return err
		}
		for {
			fmt.Println("---", time.Now().Format(time.TimeOnly))
			s.print()
			m, err := c.next()
			for err == nil && m.Method != "state" {
				m, err = c.next()
			}
			if err != nil {
				return err
			}
			s = state{}
			if err := json.Unmarshal(m.Params, &s); err != nil {
				return err
			}
		}
	case args[0] == "show" && len(args) == 2:
		return c.show(args[1], "", true)
	case args[0] == "type" && len(args) == 3:
		return c.show(args[1], args[2]+"\r", false)
	}
	return fmt.Errorf("what is %q?", args)
}

// show writes the terminal here until it ends; having typed something, for
// three seconds.
func (c *client) show(agent, typed string, watch bool) error {
	var t struct{ Terminal string }
	if err := c.call("terminal.attach", map[string]any{"agent": agent, "cols": 100, "rows": 30, "read_only": watch}, &t); err != nil {
		return err
	}
	if typed != "" {
		if err := c.call("terminal.input", map[string]any{"terminal": t.Terminal, "data": []byte(typed)}, nil); err != nil {
			return err
		}
		time.AfterFunc(3*time.Second, func() { c.in.Close() })
	}
	for {
		m, err := c.next()
		if err != nil {
			if typed != "" {
				return nil
			}
			return err
		}
		var p struct {
			Data   []byte
			Reason string
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return err
		}
		switch m.Method {
		case "terminal.output":
			os.Stdout.Write(p.Data)
		case "terminal.ended":
			fmt.Fprintln(os.Stderr, "\r\n"+p.Reason)
			return nil
		}
	}
}
