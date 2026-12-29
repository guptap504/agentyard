package smolvm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
)

// smolvm itself waits forever in places. On Windows a machine that's new gets
// stuck in some of its starts, and so does the helper machine that packs a
// template, with 1.45.1, 1.46.0 and 1.46.2 alike (GitHub's machines, where a
// start takes 5 to 12 seconds and a pack 9 to 13). The next try works as a
// rule. So there it's noticed sooner, and tried again.

// tries are how long each try may take: the last is for a slow computer, whose
// first start unpacks a large image.
type tries []time.Duration

func triesOn(goos string, soon, last time.Duration) tries {
	if goos == "windows" {
		return tries{soon, soon, last}
	}
	return tries{last}
}

var (
	startTries = triesOn(runtime.GOOS, 2*time.Minute, 5*time.Minute)
	packTries  = triesOn(runtime.GOOS, 5*time.Minute, 30*time.Minute)
)

// tries are ts, each as short as c.Try says, where there's more than one.
func (c *CLI) tries(ts tries) tries {
	if c.Try == 0 || len(ts) == 1 {
		return ts
	}
	return slices.Repeat(tries{c.Try}, len(ts))
}

// stuck is a try that took too long; it is driver.ErrStuck.
type stuck struct {
	what  string
	limit time.Duration
	last  string // what smolvm said last
}

func (s *stuck) Error() string {
	why := "smolvm timed out " + s.what + ": it didn't finish in " + s.limit.String()
	if s.last != "" {
		why += "; the last it said: " + s.last
	}
	return why
}

func (s *stuck) Is(err error) bool { return err == driver.ErrStuck }

// again runs smolvm with args until it isn't stuck, or was in every try. free,
// if any, makes room for the next one: when it fails there's none.
func (c *CLI) again(ctx context.Context, ts tries, what string, args []string, free func() error) ([]byte, error) {
	for i, limit := range ts {
		tctx, cancel := context.WithTimeout(ctx, limit)
		out, errOut, code, err := c.invoke(tctx, 2, args, nil)
		late := tctx.Err() != nil && ctx.Err() == nil
		cancel()
		switch {
		case err == nil && code != 0:
			return out, parseError(args, errOut, code)
		case err == nil:
			return out, nil
		case !late:
			return nil, err
		}
		err = &stuck{what: what, limit: limit, last: lastSaid(errOut, out)}
		if free != nil {
			if ferr := free(); ferr != nil {
				return nil, fmt.Errorf("%w (and stopping it: %v)", err, ferr)
			}
		}
		if i == len(ts)-1 {
			return nil, err
		}
		note := fmt.Sprintf("smolvm got stuck %s: trying again (%d of %d)", what, i+2, len(ts))
		if fn := linesFrom(ctx); fn != nil {
			fn(note)
		} else {
			progress.From(ctx).Info(progress.StepVM, note, nil)
		}
	}
	return nil, errors.New("smolvm: no tries")
}

// preparing is what smolvm says every 30 seconds while a machine whose init is
// done doesn't begin its work.
var preparing = regexp.MustCompile(`preparing the workload.*\.\.\. (\d+)s$`)

// prepareTime is when that means that it's stuck.
var prepareTime = 90 * time.Second

// startTemplate starts a template's build machine, whose init may take many
// minutes, so only what comes after it is timed. It isn't tried again here:
// a machine that has to be killed may lose what init just wrote, so the
// builder makes a new one (driver.ErrStuck).
func (c *CLI) startTemplate(ctx context.Context, args []string, name string) ([]byte, error) {
	if len(startTries) == 1 {
		return c.run(ctx, 2, args, nil)
	}
	sctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	fn := linesFrom(ctx)
	look := func(line string) {
		if m := preparing.FindStringSubmatch(line); m != nil {
			if s, _ := strconv.Atoi(m[1]); time.Duration(s)*time.Second >= prepareTime {
				cancel(&stuck{what: "starting the microVM " + name, limit: prepareTime, last: strings.TrimSpace(line)})
			}
		}
		if fn != nil {
			fn(line)
		}
	}
	out, err := c.run(context.WithValue(sctx, linesKey{}, look), 2, args, nil)
	if s, ok := errors.AsType[*stuck](context.Cause(sctx)); ok && err != nil {
		return nil, s
	}
	return out, err
}

// scratch is the file by which smolvm marks the folder of a helper machine,
// with its name: pack-fromvm-<pid of the smolvm that packs>-<time>.
const scratch = ".export-scratch"

// dropScratch deletes what a killed pack left of its helper machine, whose
// disks are as large as what it packed. On Windows smolvm itself never does.
func dropScratch(cache string, pid int) {
	marks, _ := filepath.Glob(filepath.Join(cache, "vms", "*", scratch))
	for _, m := range marks {
		b, err := os.ReadFile(m)
		if err != nil || !strings.HasPrefix(string(b), fmt.Sprintf("pack-fromvm-%d-", pid)) {
			continue
		}
		for range 20 { // its files are free a moment after it ended
			if err := os.RemoveAll(filepath.Dir(m)); err == nil || errors.Is(err, fs.ErrNotExist) {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
}

// packEnv has a pack's helper machine take 1 GB on Windows, where smolvm
// doesn't see how much is free and takes 4, all of it at once.
func packEnv(goos string, env []string) []string {
	const helper = "SMOLVM_EXPORT_HELPER_MEMORY_MIB="
	if goos != "windows" || slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, helper) }) {
		return env
	}
	return append(env, helper+"1024")
}

// cache is smolvm's cache folder with the environment that c runs it in.
func (c *CLI) cache() string {
	for _, kv := range c.Env {
		if d, ok := strings.CutPrefix(kv, "SMOLVM_DATA_DIR="); ok {
			return dataDirCache(d, runtime.GOOS)
		}
	}
	return CacheDir()
}
