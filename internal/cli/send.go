package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/guptap504/agentyard/internal/wire"
)

// agentyard send <agent> <message> and agentyard task <id>: a task from
// the user, as Messages sends it, and its reply. For scripts and for
// agents outside agentyard (the agentyard skill).

const sendUsage = `usage: agentyard send <agent> <message…> [--wait SECONDS] [--json]
       agentyard task <task-id> [--wait SECONDS] [--json]

send gives an agent a task from you, as the app's Messages does; it starts
the agent if it's stopped. It prints the task id, or with --wait waits up
to SECONDS for the reply. task prints a task's status and its reply.
`

// taskArgs splits args into words and the --wait/--json flags, which may
// come anywhere.
func taskArgs(args []string) (words []string, wait int, asJSON bool, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--json" || a == "-json":
			asJSON = true
		case a == "--wait" || a == "-wait":
			if i+1 >= len(args) {
				return nil, 0, false, errors.New("--wait needs a number of seconds")
			}
			i++
			if wait, err = strconv.Atoi(args[i]); err != nil || wait < 0 {
				return nil, 0, false, fmt.Errorf("--wait %q: give seconds, like --wait 300", args[i])
			}
		case strings.HasPrefix(a, "--wait="):
			if wait, err = strconv.Atoi(strings.TrimPrefix(a, "--wait=")); err != nil || wait < 0 {
				return nil, 0, false, fmt.Errorf("%s: give seconds, like --wait=300", a)
			}
		case a == "-h" || a == "--help":
			return nil, 0, false, errHelp
		default:
			words = append(words, a)
		}
	}
	return words, wait, asJSON, nil
}

var errHelp = errors.New("help")

func runSend(ctx context.Context, args []string, env Env) int {
	words, wait, asJSON, err := taskArgs(args)
	if err != nil || len(words) < 2 {
		return taskUsage(env, err)
	}
	b := newUIBackend(env)
	t, err := b.Send(ctx, words[0], strings.Join(words[1:], " "))
	if err != nil {
		fmt.Fprintf(env.Stderr, "agentyard send: %v\n", err)
		return exitFail
	}
	return printTask(ctx, env, b, t, wait, asJSON)
}

func runTask(ctx context.Context, args []string, env Env) int {
	words, wait, asJSON, err := taskArgs(args)
	if err != nil || len(words) != 1 {
		return taskUsage(env, err)
	}
	b := newUIBackend(env)
	t, err := b.Task(ctx, words[0])
	if err != nil {
		fmt.Fprintf(env.Stderr, "agentyard task: %v\n", err)
		return exitFail
	}
	return printTask(ctx, env, b, t, wait, asJSON)
}

func taskUsage(env Env, err error) int {
	if errors.Is(err, errHelp) {
		fmt.Fprint(env.Stdout, sendUsage)
		return exitOK
	}
	if err != nil {
		fmt.Fprintf(env.Stderr, "agentyard: %v\n", err)
	}
	fmt.Fprint(env.Stderr, sendUsage)
	return exitUsage
}

// printTask waits for t if asked, then prints it. A failed or cancelled
// task exits non-zero, as does one still open after a wait.
func printTask(ctx context.Context, env Env, b *uiBackend, t wire.Task, wait int, asJSON bool) int {
	t, err := waitTask(ctx, b, t, wait)
	if err != nil {
		fmt.Fprintf(env.Stderr, "agentyard: %v\n", err)
		return exitFail
	}
	if asJSON {
		j, _ := json.Marshal(t)
		fmt.Fprintln(env.Stdout, string(j))
	} else {
		fmt.Fprintf(env.Stdout, "%s to %s: %s\n", t.TaskID, t.To, t.Status)
		if t.Summary != "" {
			fmt.Fprintf(env.Stdout, "\n%s\n", t.Summary)
		}
		if a := t.Artifacts; a != nil {
			for _, kv := range [][2]string{{"commit", a.Commit}, {"branch", a.Branch}, {"tests", a.Tests}, {"deviations", a.Deviations}, {"breaking", a.Breaking}} {
				if kv[1] != "" {
					fmt.Fprintf(env.Stdout, "%s: %s\n", kv[0], kv[1])
				}
			}
			if len(a.Files) > 0 {
				fmt.Fprintf(env.Stdout, "files: %s\n", strings.Join(a.Files, ", "))
			}
		}
		if t.Error != "" {
			fmt.Fprintf(env.Stdout, "error: %s\n", t.Error)
		}
		if taskOpen(t.Status) && wait > 0 {
			fmt.Fprintf(env.Stdout, "still open after %ds: agentyard task %s --wait N\n", wait, t.TaskID)
		} else if taskOpen(t.Status) && t.Summary == "" {
			fmt.Fprintf(env.Stdout, "agentyard task %s --wait 300 reads the reply\n", t.TaskID)
		}
	}
	switch {
	case t.Status == wire.TaskFailed || t.Status == wire.TaskCanceled:
		return exitFail
	case taskOpen(t.Status) && wait > 0:
		return exitFail
	}
	return exitOK
}
