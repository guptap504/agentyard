# Coding harnesses in Lua

How a coding harness is written as a plugin, and how far that is. A harness is a folder: its script `<name>.lua`, and the files it brings. Everything it does is in the script, so what a harness changes is put right by publishing a script, with no new agentyard.

For now the scripts come with agentyard (`internal/harness/scripts`), the adapters in Go are still what runs, and one switch swaps them:

```
go test  -ldflags "-X github.com/guptap504/agentyard/internal/harness/all.Scripts=on" ./internal/spec
go build -ldflags "-X github.com/guptap504/agentyard/internal/harness/all.Scripts=on" ./cmd/agentyard
```

## The score

```
go test ./internal/harness/score -run TestScore -v
```

It runs the adapter in Go and the script side by side, on the same inputs, for every method of `harness.Adapter` and every function that can be reached from one, and compares the results exactly. A function with no input yet is listed. It fails when something differs for a reason that isn't known.

The adapters' own tests can be run with the script in the adapter's place. They aren't changed: the package's other files are swapped for one that asks the script (`internal/harness/score/shims`), for that one build.

```
SCORE_TESTS=on go test ./internal/harness/score -run TestAdapterTests -v
```

All pass: agy's 15, Claude's 19, Codex's 19, Copilot's 19, OpenCode's 26 and pi's 16. The live ones skip themselves, as with the adapters in Go; pi's were run too, with the real pi 1.12.0 and a model made up for tests. The suites of harness, spec, creds, setup, config, broker, daemon and cli pass with the scripts switched on, but for one: `TestGuestAnswers` of `internal/harness/copilot` has its stand-in for GitHub in a variable of the Go package, so with the switch it would ask the real one. Run that package with `SCORE_TESTS=on`.

Tried for real, without isolation and with the login this computer has:

| | |
|---|---|
| agy 1.6.7, Claude Code 2.1.358, Codex 0.180.0, OpenCode 2.6.7 | Started, and answered one message with agentyard's own tool. Claude's question about auto mode was turned off by hand for that; agentyard leaves that one to the user |
| Copilot 1.0.129 | Started and signed in through the script's `serve`. No answer: GitHub says this account has no Copilot access |
| pi 1.12.0 | Installed, and its login was found and said to have ended, which was right |

Not tried for real: a sandbox, a login in the Keychain, Linux and Windows.

## Where the scripts come from

The public repository `agentyard-harnesses` has a folder for each harness. Its CI checks them and publishes `index.json` and the files by their SHA-256 to the branch `published`, in the same format as the connectors' (`internal/pluginindex`), with `kind = "harness"` and the script's `version`. agentyard comes with a copy (`internal/harness/scripts`), so a first start needs no network.

```
go run ./internal/harness/publish <clone> <folder>   # what the CI runs: checks them all and writes what's published
make harnesses                                       # the published ones into agentyard's own copy
make harnesses FROM=<clone>                          # or those of a folder
AGENTYARD_HARNESSES=<clone, or an address>           # a daemon that gets its plugins from there, to work on one
```

`publish` refuses a plugin whose files changed while its version didn't, one whose version went down, and one that disappeared. With a folder in `AGENTYARD_HARNESSES`, each change counts as a newer one, so the version can wait until it's published.

**One is checked before it's anything else**: the API it needs, the hash of each file, that it loads and has every function of a harness, that it names nothing of another harness's (its program, its files, its hosts), and that a new harness doesn't put itself before the one new agents have by default.

**On a machine** they're in `<home>/harnesses/<name>/<version>-<hash>/`, written whole or not at all. The hash is part of the name, and is compared each time one is read, so a damaged one isn't used. Which one is in use stands in `harnesses.json`, beside the programs' versions, as `<name>-plugin`. What can't be used gives way to the last that worked, and that to agentyard's own copy. An agentyard whose own copy is newer uses that at once, unless the user keeps another.

**A newer one is tried first**, as a newer program is (`internal/versions`, `internal/selfcheck`): daily, in a home of its own, with a stand-in for the model. A plugin is tried with the program in use, and a program with the plugin in use. If that fails and the other has a newer version too, both are tried together, and used together. What failed is tried again when the other one has changed. Before an agent here ever ran the harness there's no program to try with, so the plugin is only checked.

**Agents that run go on with the plugin they were started with**, through a restart or an update of agentyard. That's true of their hooks and their MCP server too, which are programs of their own, in a sandbox as well: the agent's state folder has a file `agentyard-plugin` that says which one, and sandboxes see it in `/opt/agentyard/harnesses`. An agent takes the newer one at its next start. What agentyard does for all agents (finding logins, answering for a service, the hosts of the swap proxy, installs) uses the newer one from the moment it's chosen. Nothing has to be restarted.

**A harness this agentyard doesn't come with** is offered like the others once its plugin is in the list. Its program is got and tried when an agent first uses it. An agentyard that has no such plugin says that there's no such coding agent.

Each machine looks after its own.

A try starts the program, sends it messages, uses agentyard's tools, and goes on with a conversation. It notices a plugin that starts the program wrongly, or whose hooks don't arrive. It may not notice a single hook that's read wrongly, when the harness also shows its state in its window's title: the repository's tests are for that.

Measured on an M-series Mac, the whole hook of Claude: 19.4 ms with agentyard's own copy, 19.9 ms with one from the store (the median of 60).

## Log

| Step | agy | claude | opencode | What changed |
|---|---|---|---|---|
| 1 | 8663 / 8788 | | | The first script, and the score |
| 2 | 8705 / 8788 | | | A file's own hidden values can go back in it along with what agentyard plans; `text.first` |
| 3 | 8641 / 8724 | 37221 / 37311 | | Claude's script. A sealed text can be put behind a text (`with_prefix`), and read as a whole number (`integer`). The score takes turns with the inputs of functions that come from many starts |
| 4 | 8641 / 8724 | 37220 / 37311 | | Tests that a script can't give a login away, and the ways out they found closed. One case less: an error no longer shows the text that stands where a number belongs |
| 5 | 8641 / 8724 | 37220 / 37311 | | A hook compiles one script, not all |
| 6 | | | 9416 / 10583 | OpenCode's script, beside Claude's. No new function was needed |
| 7 | 8641 / 8724 | 37220 / 37311 | 10389 / 10583 | `install.github` gives the release along with what's wrong with it, as Go does, and raises nothing. A nil in a list or a map that a script is given is JSON's null there: a login's metadata came back without it |

Codex, Copilot and pi were then written beside each other, each on its own branch; the first three stayed where they were.

| | At first | Now | What it took |
|---|---|---|---|
| codex | 9224 / 9408 | 9243 / 9428 | TOML, a token's claims, and both of the interpreter's faults below. 18 mistakes made in the script on purpose are all noticed |
| copilot | 9845 / 10003 | 9899 / 10003 | `serve`, `lookup` and asking a service. With 15 times the inputs six more differ, all random in Go or in the test's Keychain |
| pi | 11173 / 11230 | 11209 / 11251 | `h.value`, `h.renew`, and a file's sealed texts going in its own backup |

Tried and dropped:

- **Compiled scripts on disk.** Loading a script takes about 4 ms, nearly all of it compiling. golua can write compiled code, but the constants of one script hold each other in a circle, which its writer follows forever. Compiling once in each process is enough for the daemon.
- **Checking a script against the other harnesses when it's loaded.** Each hook would then compile every script. It's checked once, before a script first reads something of the user's.
- **Less garbage collection while a script compiles.** It saves about 1 ms of 7 in a hook.

## Found in the interpreter

**golua 0.4.3 has a bug.** `local x = a and b or c`, where a function made later uses `x`, fails with "register does not hold a box" when `a` is false. `local x; x = a and b or c` works, and so does an `if`. Scripts are written around it: the error doesn't say why.

**And `gsub` with `^` goes on after the first match**: `("aaa"):gsub("^a", "x")` gives `xxx`, where Lua gives `xaa`. `re.replace` is Go's and right; or give `1` as the last argument.

## What still differs from Go

1. An error that names a type of Go's ("of type struct { AccessToken string …") says "an object". Nobody can act on the Go name. All of OpenCode's 194 are this, for a project's `opencode.json` with a wrong type in it.
2. A file with a login that has text where a number belongs: the error says so, and doesn't show the text.
3. A text that looks like a token is left out of a field that's shown, such as an e-mail address, an account's id or a plan's name, and of an error. So is a key in an address (`openai_base_url`), which Go's error shows whole.
4. Copilot: a redirect to a host the script doesn't name, or to one without https, is passed back. Go follows it, without the login. That would take a request where the plugin doesn't say it goes.

Not in the score: a `PI_CODING_AGENT_DIR` of 36 characters or more that isn't a path from `/`, `./` or `~` and looks like a token can't be used.

They count as unequal in the score, each with its reason. A difference for any other reason makes it fail.

A script's function that can't return an error, such as a status, gives nothing when it fails; the daemon's log says why ("the plugin of … failed").

## Found in the adapters in Go

Left as they are; they go away once the scripts run.

- Codex: `openai_base_url` counts as OpenAI's if it has `api.openai.com` or `chatgpt.com` anywhere in it, so `https://chatgpt.com.example.net` does too. The login still goes only to the real hosts; what's missing is the word that it can't be reused. The script does the same.
- Codex: the error for another `openai_base_url` shows a key that's in it. The script hides it.
- Copilot: with several github.com accounts in `config.json` and none the last used, which one is taken is random. The script takes the first by name.
- pi: a backup of a login that holds `null` makes `Render` panic. The script takes it as empty.

## Speed

On an M4, in Go and in Lua:

| | Go | Lua |
|---|---|---|
| `Status()` | 11 ns | 8 ns |
| `Events()` | 10 ns | 4 ns |
| reading one hook, agy | 0.40 µs | 3.7 µs |
| reading one hook, Claude | 0.68 µs | 4.5 µs |
| a hook, the whole program | 10 ms | 15 ms for agy, 20 ms for Claude |

What a harness is (`info`, `auth`, `events`, `status`, `context`, `ui`) is read once, so it costs nothing later. A hook is a program of its own each time, and that has to compile its harness's script. It compiles no other: harnesses are sorted by the `rank` that stands in a script's text, and nothing at the start of the program asks every harness something. A variable such as `var x = harness.All()…` would bring that back.

## How a script is written

```lua
connector {
  api = 6, kind = "harness", name = "example", title = "Example", about = "…",
  hosts = { "api.example.com" },            -- all that a login, an agent's traffic and the installs go to
  reads = {                                 -- all of the user's it reads
    files = { "~/.example" }, items = { "Example Login" },
    env = { "EXAMPLE_HOME" },               -- variables it gets as they are
    keys = { "EXAMPLE_API_KEY" },           -- and those that hold a login, which it gets sealed
  },
}

harness {
  info = { … }, auth = { … }, events = { … }, status = { … }, context = { … }, ui = { … },
  install = function(input) … end, configure = function(input) … end,
  render = function(home, files, input) … end, has_conversation = function(state, workdir) … end,
  functions = { … },                        -- what later("name", …) calls
}
```

The fields are those of `internal/harness` with small letters and underscores: `HasConversation` is `has_conversation`, `OSCApp` is `osc_app`. A name that isn't one is an error, and says which there are. A duration is in seconds, a time in milliseconds since 1970. An error is the last thing a function returns, or is raised with `error(err.new("…"))`. A function that agentyard calls later, such as `launch.reopen`, is given as `later("reopen", exe, folder)`: by name, and with what it gets first, as another interpreter may be the one that runs it.

The six in `scripts` are examples of all of it. OpenCode's and pi's also bring a file (`plugin.js`, `extension.ts`), which is the same as the Go adapter's while both are there.

### What only this harness does

agentyard's own code names no harness, and `TestHarnessNamesStayInScripts` holds it to that: in texts, comments, the names of things and of files, for every name and every one of `info.tokens`. So what's only so for one harness is said in its script:

| | |
|---|---|
| `info.skills` | the folders the user's own copy reads skills from, for `agentyard skills`. Harnesses that read the same one give it the same `id` and `dir` |
| `info.add_mcp` | the command that gives the user's own copy agentyard's MCP server |
| `info.tokens` | what only this script may name: its variables, its hosts, its files |
| `context.tools`, `context.mcp_instructions` | agentyard's tools in the harness's words. The texts a script is given hold for any harness, so it adds what its own does, such as moving a long call to the background, and has nothing of another's to take out |
| `context.own_task_id` | what it calls the id of a background task of its own, which a model may take for agentyard's |
| `context.own_prompts` | what stands in a prompt that the harness put in by itself, which so isn't taken for the user's |
| `info.check.hosts` `models` `args` `answer` | for agentyard's own check of a version: what else the harness asks besides `auth.swap_hosts`, and what its service says there. `answer` gets a request with no login in it, and gives `{ status, body, headers }`, or nil for what a model answers |

What goes between two agentyards, or is on a disk already, keeps the names it has there: `claude_login` in what a machine says of itself, for an older app, and the default harness's entry in a manifest from before all were in `host_harnesses`, which is read and no longer written.

### Logins

A login, and every file that may hold one, comes sealed. A script can pass it on, as a login's `access_token` or back into the file it's from, and do this with it:

| | |
|---|---|
| `s:trim()` `s:lower()` `s:with_prefix(text)` | another sealed text |
| `s:blank()` `s:is("0", "off")` `s:starts(w)` `s:ends(w)` `s:contains(w)` `s:cut(w)` | a question. `w` has 8 characters or more and stands in the script in one piece, and a call has 64 different ones, each for as many texts as it likes |
| `s:begins("gho_", "{")` `s:is_word()` `s:size()` | which of these it begins with (up to a `_` or `-`, or one mark), whether it's all letters, digits and `_`, and its length |
| `s:placeholder()` `s:variable()` | whether it's agentyard's own placeholder; `NAME`, when all of it is `${NAME}` |
| `s:integer()` | the whole number it is, such as when a login ends |
| `json.read(s, shape)` | its fields; those with a secret's name or look, and all under `env` and `headers`, come sealed |
| `url.parts(s)` | the host of an address, for telling a gateway |
| `jwt.read(s, shape)` | a token's claims: when it ends, the account. Never the token, and its signature isn't checked |
| `h.run(s)` | what the harness's own settings run to get a key, sealed too |
| `h.value(s, plain)` | what a setting stands for: what the command after a `!` prints, or the text with `$NAME` and `${NAME}` filled in |
| a header of `http.get`, or of what `serve` passes on | to the script's `hosts` only |

Printing one gives `[hidden]`. Joining, measuring, comparing with a text, sending, or putting one in a field that's shown is an error. One that the script put together itself (`with_prefix`, `json.encode`) can only be passed on.

`TestNoFunctionGivesALoginAway` gives a login to every function there is, as each of its arguments, and looks for it in all that comes back.

**What this doesn't cover.** A script writes the command that installs its harness and the one that starts it, and both run as the user. So it has to come from someone the user trusts as much as agentyard. Sealing keeps a mistake in a script from showing a login, and makes one that means harm easy to see in a review; it isn't a wall against its author. And a field that holds a login, under a name and with a look that don't say so, comes as text if the script reads it as `"string"` instead of `"secret"`.

### Asking the service

A function about a login (`auth.host`, `lookup`, `serve`) can ask the service. Nothing else can, so a hook or a start never does.

- `http.get(address, { headers, query, most })` and `http.post` (also `json`) give `{ status, body }`, the body sealed.
- `lookup = function(login)` in `auth.host` asks about the account.
- `serve = function(request, login)` in `auth.answers` and `auth.guest_answers` answers a request of the agent's own harness. It gives an answer, `{ status = 405, text = "…" }`, or passes the request on:

```lua
return { pass = {
  url = "https://api.example.com" .. request.path,
  headers = { Authorization = login:with_prefix("Bearer ") },
  failed = "…",            -- said when the service can't be reached
} }
```

Go sends it and passes the answer back as it comes, and the interpreter isn't held meanwhile. A request goes only to `hosts`, by https. The login goes only in a header, and after a redirect only to the same host.

`renew` in `auth.host` is the command that renews a sign-in, and `h.renew()` runs it now. `reads.commands` are the command lines a script may run for a login, such as `gh auth token`; `h.program(path)` runs a program one of the user's variables names.

### The guard

- A login, an agent's traffic and a page a script gets go only to `hosts`.
- A script reads the folders it's given, and what `reads` says. Nothing in it may be another harness's: not its login file, its Keychain item, or a folder one is in.
- `Declared()` gives all of this before anything in the script runs for a user, to show them.
- A call is stopped after 100 million steps, 128 MB or 20 seconds (3 minutes where the system may ask the user for a login).

### Functions

All are for any harness; none knows one by name.

| | | Why |
|---|---|---|
| `must` `try` `each` `has` `join` `from` `keys` `set` `first` `plain` `null_or` `is_text` `is_object` `is_list` `is_sealed` | small helpers | what each script wrote for itself |
| `later(name, …)` `asset(file)` `env(name)` `system.os` `system.arch` | a function for later, a file the plugin brings, a variable, this computer | functions outlive a call |
| `text.trim lower upper cut starts ends contains any_of replace replace_span fields split lines first label quote fill shell_quote shell_words` | texts as Go has them | Lua's patterns count bytes and differ from Go; golua's `%.200s` fails |
| `re.match find replace` | Go's regular expressions | the same screens and versions are read |
| `json.encode file object shape read list null` | JSON, with Go's order, numbers and errors; `shape` is what's expected | `null`, an empty list and big numbers survive |
| `path.join slash base dir last parent abs to_slash from_slash` | paths of this computer, and with `/` | Windows |
| `files.stat look list glob read real` | files it may read | conversations, logins |
| `sqlite.rows(path, lookup)` | columns of one table, never changed | logins kept in a database |
| `toml.object read encode` | TOML, as `json` is | Codex's config |
| `json.raw first uncommented` | an entry written as it's found, the first value of a text, one without its `//` lines | entries a script only keeps, and how Go and Copilot read theirs |
| `base64.strict url` `hash.sha256` `time.rfc3339` `url.parts` `mcp.servers` | | how logins and configs are kept |
| `err.new no_login not_reusable nowhere join wrap text missing places is` | errors agentyard tells apart | "no login yet" leads to a sign-in, others don't |
| `place.file command item env` `store_name` `env_place` | where a login was looked for, in the words the app shows | |
| `h.os home env read item run value renew program` | the user's account, in `auth.host` | a login of the host's |
| `home.read json write write_json remove folder rename` | the agent's home, in `render` | never follows a link out of it |
| `install.sum commit build folder linux sh powershell github check check_version in_use` | builds: checked, installed, and the newest | one way for all harnesses |
