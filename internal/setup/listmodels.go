package setup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/sys"
)

// listTimeout bounds asking a harness for its models: a refresh from its
// provider included.
const listTimeout = 60 * time.Second

// ListModels asks the harness named name which models it can use here:
// its own binary (HostBinary) run as the user, with their config and
// login (harness.ModelLister). A harness that can't say answers with the
// models agentyard knows of it (Info.Models). The harness's own default
// isn't in either: the app offers that first.
func ListModels(ctx context.Context, o Options, name string) ([]harness.Model, error) {
	a, ok := harness.Get(name)
	if !ok {
		return nil, fmt.Errorf("no harness %s", name)
	}
	in := a.Info()
	if in.ListModels == nil {
		var ms []harness.Model
		for _, m := range in.Models {
			if m.ID != "" {
				ms = append(ms, m)
			}
		}
		if len(ms) == 0 {
			return nil, fmt.Errorf("%s has no command that lists its models: pick one in its own window once it runs, or type a model ID", in.Label)
		}
		return ms, nil
	}
	bin, err := HostBinary(o, name)
	if err != nil {
		return nil, err
	}
	o.fill()
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	cmd := sys.CommandContext(ctx, bin, in.ListModels.Args...)
	cmd.Dir, cmd.Env = o.tools(), homeEnv(o.atHome(ctx)) // in a space never the account's own settings or login
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%s didn't list its models within %s", in.Label, listTimeout)
		}
		if why := lastLine(errb.String(), out.String()); why != "" {
			return nil, fmt.Errorf("%s couldn't list its models: %s", in.Label, why)
		}
		return nil, fmt.Errorf("%s couldn't list its models: %w", in.Label, err)
	}
	ms, err := in.ListModels.Parse(out.Bytes())
	if err != nil {
		if why := lastLine(errb.String()); why != "" {
			err = errors.Join(err, errors.New(why))
		}
		return nil, err
	}
	return ms, nil
}

// lastLine is the last non-empty line of the first text that has one,
// cut to a sentence's length: what a harness said last, its error.
func lastLine(texts ...string) string {
	for _, t := range texts {
		lines := strings.Split(strings.TrimSpace(t), "\n")
		if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
			if len(l) > 300 {
				n := 300
				for n > 0 && !utf8.RuneStart(l[n]) {
					n-- // never part of a character
				}
				l = l[:n] + "…"
			}
			return l
		}
	}
	return ""
}
