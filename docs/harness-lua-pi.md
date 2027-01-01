# pi in Lua

The log and the findings of `internal/harness/scripts/pi`. [harness-lua.md](harness-lua.md) is how a script is written.

## Log

| Step | pi | What changed |
|---|---|---|
| 1 | 11173 / 11230 | The first script, the functions below, and the score's cases |
| 2 | 11185 / 11230 | A conversation in a folder with more than one `/` in its path is found (the bug of `gsub` below) |
| 3 | 11194 / 11243 | More cases: pi's folder on another drive, and under `~`. A login that's renewed while it's read keeps what the new one doesn't have, each field by itself |

With 5000 inputs of each kind in place of 400 (`SCORE_N=5000`) it's 89062 / 89441, and nothing differs for another reason.

agy, Claude and OpenCode are where they were: 8641 / 8724, 37220 / 37311 and 10389 / 10583.

Its own 16 tests pass against the script. 3 are live and skip themselves unless `AGENTYARD_IT_PI_BIN` names a pi: with the real pi 1.12.0 they pass too, against a model made up for tests and with made-up logins. In them pi starts, takes a prompt, calls agentyard's tools, waits 75 s for a peer, and sends a reused sign-in's and a reused key's placeholder.

The suites of `internal/broker`, `daemon`, `cli`, `spec`, `creds`, `setup` and `harness` pass with the scripts switched on.

A message to a real provider is still to be tried: the one pi sign-in there was had ended, and nobody signed in for this. Up to there it ran for real, without isolation: agentyard installed pi 1.12.0, read the login through the script and said when it had ended. The plan (`agentyard spec --json`) is the same, line for line, as that of a build with the adapter in Go.

`TestPiLoginRenewed` compares the two where the score can't: its hosts have the same login after a renewal as before.

## Functions added

In `luaharness/settings.go`, for any harness:

| | | Why |
|---|---|---|
| `h.value(s, plain)` | what a setting of the harness's stands for: what the command after a `!` prints, or the text with `$NAME` and `${NAME}` filled in. A `$` before a character of `plain` (`"$"`) is that character | pi's keys are written so. A script can't look at a key to see which of these it is, and doesn't learn it |
| `h.renew()` | runs `auth.host.renew`, and says whether that went well. What it prints is dropped | pi's sign-in is renewed just before it's read. `h.run` takes only a command line of the user's |
| `s:variable()` | `NAME`, when all of a sealed text is `${NAME}` in capitals | telling agentyard's own entry from a login. Asking for each of 20 names in each entry is more than the 64 questions a call has |
| `json.raw(s)` | a JSON text that's written as it is | an entry the script only keeps: its order and its numbers stay |

Changed, and only what was an error before:

- A file's sealed texts may also go in a file of the same home that's named after it: `auth.json` in `auth.json.agentyard-login-backup`, never the other way. So a login made in the pane can be moved aside.
- The score knows one reason more: a text that looks like a token is hidden in an error too. It still counts as unequal. It happens where an entry's `type` is such a text, which pi never writes.

## Found in the interpreter

golua's `gsub` takes a `^` to be true again after each match: `("/work/a"):gsub("^/", "")` is `worka`. `re.replace` and `re.match` are Go's, and right.

## What still differs from Go

49 of the score's cases: 48 name a struct of Go's in an error, and one is the hidden text above. Beside them:

- `auth.json` with more than 64 API keys that aren't agentyard's: each takes one of the 64 questions a call may ask about sealed texts, so the script fails where Go goes on. pi has about 35 providers.
- A `PI_CODING_AGENT_DIR` of 36 characters or more that isn't a path from `/`, `./` or `~` and has nothing but letters, digits and `+/=_.~-`: it looks like a token, so the script can't use it.

## Found in the adapter in Go

Left as it is:

- A backup of a login (`auth.json.agentyard-login-backup`) that holds `null` makes `Render` panic, in `backup`: the map is nil then. The script takes it as empty.
