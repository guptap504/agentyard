package checkpoint

import (
	"bytes"
	"context"
	"strings"

	"github.com/guptap504/agentyard/internal/gitenv"
	"github.com/guptap504/agentyard/internal/proc"
)

// An agent can write its project's .git (it commits there), so the repo's
// config is the agent's to set. Keys that name a command would then run
// that command on the host when agentyard runs git there: safeConfig
// turns them all off for agentyard's own git calls (command-line -c wins
// over every config file).
var fixedOverrides = []string{
	"core.fsmonitor=false",
	"core.hooksPath=/dev/null", // update-ref runs reference-transaction hooks
	"core.sshCommand=",
	"core.pager=cat",
	"core.editor=true",
	"core.askPass=",
	"core.alternateRefsCommand=",
	"credential.helper=",
	"diff.external=",
	"gpg.program=",
	"gpg.ssh.program=",
	"gpg.x509.program=",
	"uploadpack.packObjectsHook=",
	"sequence.editor=true",
}

// commandKeys are the per-driver keys that run a command: filter.<x>.clean
// and friends.
const commandKeys = `^(filter|diff|merge)\..+\.(clean|smudge|process|textconv|command|driver)$`

// safeConfig is the -c arguments for a git run in dir.
func safeConfig(ctx context.Context, dir string) []string {
	var args []string
	for _, kv := range fixedOverrides {
		args = append(args, "-c", kv)
	}
	// git config only reads files (includes too): it runs nothing.
	cmd := proc.CommandContext(ctx, "git", "-C", dir, "config", "--name-only", "--get-regexp", commandKeys)
	cmd.Env = gitenv.Environ()
	var out bytes.Buffer
	cmd.Stdout = &out
	_ = cmd.Run() // exit 1: no such keys
	seen := map[string]bool{}
	for k := range strings.FieldsSeq(out.String()) {
		if seen[k] {
			continue
		}
		seen[k] = true
		args = append(args, "-c", k+"=")
		if strings.HasPrefix(k, "filter.") {
			name := k[:strings.LastIndex(k, ".")]
			if !seen[name+".required"] {
				seen[name+".required"] = true
				args = append(args, "-c", name+".required=false")
			}
		}
	}
	return args
}
