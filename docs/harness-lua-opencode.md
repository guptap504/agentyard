# OpenCode in Lua

OpenCode's part of [Coding harnesses in Lua](harness-lua.md), which says how the score works and how to switch to the scripts. The script is `internal/harness/scripts/opencode/opencode.lua`; `plugin.js` beside it is the plugin agents' OpenCode runs, the same file as the Go adapter's.

## Log

| Step | Equal | OpenCode's own tests | What changed |
|---|---|---|---|
| 1 | 9416 / 10583 | | The first script, and the score's cases |
| 2 | 10389 / 10583 | | Configure works for agents in a sandbox (see golua below); a null in a login's metadata stays there |
| 3 | 10389 / 10583 | 26 pass, 0 fail | The tests' shim. The 7 live ones skip themselves, as with the adapter in Go |
| 4 | 10389 / 10583 | 26 pass, 0 fail | With the guard's newer rules (what's asked of a sealed text stands in the script) |

No function is without a case. The 194 that differ do so in one way: reading a project's `opencode.json` that has a wrong type in it, Go's error names a struct of Go's, which a script has none of. Both refuse the file.

The suites of `internal/broker`, `daemon`, `cli`, `spec`, `creds`, `setup` and `harness` pass with the three scripts switched on.

It has also run for real, without isolation and with the login this computer has: agentyard started OpenCode 2.6.7 with a free model, and it answered one message with agentyard's own tool. Its login file had a placeholder, and the key was put in on the way out. The plan (`agentyard spec`) was the same, line for line, as that of a build with the adapter in Go.

## Speed

| | Go | Lua |
|---|---|---|
| `Status()` | 18 ns | 8 ns |
| `Events()` | 11 ns | 4 ns |
| One hook read | 0.37 µs | 3.6 µs |
| First load, once in each process | | 6 to 7 ms |

## Changed in what scripts share

No new function was needed. Two that exist changed:

- `install.github` gives the release along with what's wrong with it, as Go does. It raised the error before, and the release was lost. Only OpenCode's script uses it.
- A nil in a list or a map that a script is given is JSON's null there. It was left out before, so a login's metadata came back without it, and its revision differed from Go's.

## Found

- **golua 0.4.3 has a bug.** `local x = a and b or c`, where a function made later uses `x`, fails with "register does not hold a box" when `a` is false. `local x; x = a and b or c` works, and so does an `if`. Scripts have to be written around it until golua is put right; a script's author can't guess it from the error. No other line in the three scripts is one it fails on.

## Tried and dropped

- A function that gives the time in milliseconds, for which of two logins has run out. `time.unix()` is off by less than a second there, which changes nothing.
