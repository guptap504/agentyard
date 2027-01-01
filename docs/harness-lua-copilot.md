# The Copilot CLI in Lua

Notes on `internal/harness/scripts/copilot/copilot.lua`, to go into [harness-lua.md](harness-lua.md).

## The score

9899 / 10003, every function with a case. The Go adapter's own tests pass against the script: 19, and the 4 live ones skip themselves, as with the adapter in Go. agy, Claude and OpenCode are where they were.

| Step | copilot | What changed |
|---|---|---|
| 1 | 9845 / 10003 | The script, after the functions it needs |
| 2 | 9898 / 10003 | One more host for the installs; a GitHub host that isn't an address is said as Go says it |
| 3 | 9899 / 10003 | Of two things wrong in Copilot's config, the token that's no token is told first |

It was also tried with 15 times the made-up inputs (112,100 cases). Six differed for no reason the score knows, and all six are random in Go or in the test's own Keychain: see "Found in the Go adapter".

With the scripts on (`all.Scripts=on`), harness, spec, creds, setup, config, broker, daemon and cli pass. One test of `internal/harness/copilot` can't: `TestGuestAnswers` puts its stand-in for GitHub in a variable of the Go package, which the script doesn't read, so it asks the real GitHub with its made-up token and gets a 401. Run that package's tests with `SCORE_TESTS=on`, where they all pass, and not with the switch.

## Functions added

All are in `luaharness/web.go` and `luaharness/more.go`, and any harness can use them.

| | | Why |
|---|---|---|
| `serve = function(request, login)` in `auth.answers` and `auth.guest_answers` | agentyard answers a request of the agent's own harness | No script could give it. `request` has `method`, `path`, `query` and `scheme` (the first word of its `Authorization`) |
| `lookup = function(login)` in `auth.host` | asks the service about the account | No script could give it |
| `http.get(address, { headers, query, most })`, `http.post` (also `json`) | `{ status, body }`, the body sealed | For `lookup`, `serve` and the rest of `auth.host`. Only there, so a hook or a start can't ask a service |
| `json.first(b, shape)` | the first JSON value, whatever comes after it | Go reads a service's answer and Copilot's own files this way |
| `json.uncommented(b)` | a text without its `//` lines | Copilot writes them in its JSON |
| `s:begins("gho_", "{")` `s:is_word()` `s:size()` | which of these a sealed text begins with, whether it's all letters, digits and `_`, and its length | To tell one kind of token from another, and to say what's wrong with one |
| `h.run(line)` with `reads.commands`, `h.program(path)` | a command line the script says it runs for a login, and a program one of the user's variables names | `gh auth token`, and `GITHUB_ASKPASS` |
| `"name"` in a shape | what its user is called | A GitHub name can be as long as a key, and was left out as if it were one |
| `install.in_use(version)` | the version agents use here | Where its package is unpacked |

A `serve` returns an answer of its own, `{ status = 405, text = "…" }` (with `type`, if it isn't a plain line), or has the request passed on:

```lua
return { pass = {
  url = "https://api.example.com" .. request.path,
  headers = { Authorization = login:with_prefix("Bearer ") },
  failed = "…",            -- said when the service can't be reached
} }
```

Go sends it, with the request's own method, headers and body, and passes the answer back as it comes. The script's interpreter isn't held meanwhile, so a long answer blocks nothing.

What keeps a login where it belongs:

- The script has it sealed, and it can go only in a header: not in an address, a query, a body, or an answer's text.
- A request goes only to `hosts`, by https, with no port and no user name in the address.
- A redirect is followed only to such a host, and what the script put in the headers goes along only to the same host.
- What a service answers is sealed, as it can be a login.
- What `begins` is asked has to stand in the script in one piece, be 16 characters or less and end in `_` or `-` (or be one mark, such as `{`), and counts as a question, so a login can't be had letter by letter.
- A command of `reads.commands` may not be another harness's program.

`TestNoFunctionGivesALoginAway` has all of them. `web_test.go` tries the ways out one by one.

**One hole closed.** A function about a login that was given by name (`parse = later("parse")`) got the login as text, because only its place in `auth.host` was looked at. It's sealed there too now. No script did this.

## Tried for real

Without isolation, with the scripts on and the login this computer has: agentyard found the GitHub CLI's login by the script, started Copilot 1.0.129 with a placeholder, and Copilot signed in through `serve`. It answered no message: GitHub said this account has no Copilot access (403 from the Copilot API, for the list of models too), so the test stopped there. Not tried for real, then: a prompt, the hooks that come with one, and agentyard's tools. The Go adapter wasn't run beside it, so that the account is the whole reason is what GitHub's answers say, not something compared. `lookup` is for a microVM, and has only been tried against a made-up GitHub.

## What still differs from Go

1. 89: an error that names a type of Go's. The rest of each error is the same.
2. 14: a redirect to a host the script doesn't name, or to one without https. Go follows it without the login; the script's answer is the redirect itself. Following it would take a request where the plugin doesn't say it goes. Whether GitHub ever sends one from these paths wasn't tried. The score knows this by the two cases that make it, not by what comes back.
3. 1: a plan's name that looks like a token is left out.

The score's own code changed in three ways, none of which makes more cases equal: a case can say why it differs, "names a struct of Go's" is now "names a type of Go's" (`copilot.tokens` isn't a struct), and each side gets a made-up service, so nothing it asks reaches the network.

## Found in the Go adapter

Left as they are; the adapter isn't changed.

- With tokens of several github.com accounts in `config.json` and none of them the last one used, Go takes whichever its map gives first, so it can be another one each time. The script takes the first by name.
- `ServeGitHub` puts the request's path right after `https://api.github.com`. A path that doesn't begin with `/` could make that another host. Nothing can send one: answers are chosen by paths that begin with `/copilot`. The script's request would be refused by its host.
