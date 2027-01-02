# Coding harnesses in Lua

A coding harness is a plugin: a folder with a script, `<name>.lua`, and the files it brings. Everything agentyard knows of a harness is in there, so what a harness changes is put right by publishing a script, with no new agentyard.

They're made in [agentyard-harnesses](https://github.com/guptap504/agentyard-harnesses), with their tests. [HARNESSES.md](https://github.com/guptap504/agentyard-harnesses/blob/main/HARNESSES.md) there says how one is written and which functions there are, and its README how to fix one. This is about how agentyard runs them.

## Where they are

- `internal/harness/scripts` is the copy agentyard comes with. Nobody edits it: `make harnesses` gets the published ones, and `make harnesses FROM=<a clone>` those of a clone.
- `internal/harness/luaharness` runs them: it makes a `harness.Adapter` of a script. What a script can't do yet becomes a function or a field there that any harness could use.
- `internal/harness/all` puts them in the registry, which all other code asks.

To run agentyard with the plugins of a clone, add the folder in the app (the machine's page, **Coding agents › Repositories…**), or start it with `AGENTYARD_HARNESSES=<the clone's whole path>`, which then is the only place they come from.

## The ones a user has

There can be many more harnesses than anyone wants, so agentyard only looks after those on the user's list (`internal/versions/list.go`, `<home>/harness-list.json`). Nothing of another one is read, looked up, tried or offered: its logins aren't either. A first start puts the ones on it that agents use and those found on the computer, or all that agentyard comes with if there are none. A harness that an agent's settings name is added by itself.

**Being on the list is having the plugin.** Its program is downloaded when an agent first needs it.

**Each machine has its own.** The list, which version of a program to stay on, the user's own scripts and the repositories belong to one machine. The app on the user's computer shows and changes another machine's over the link (`control.HarnessesParams.Host`), and that machine does it itself: it gets, tries and keeps its own. **Use on all machines** copies one choice to the others once (`Choice`, `Take`); each is on its own again from then on. To lend another machine a login, this computer needs the coding agent too, since its script says where the login is.

**A script of the user's own** (made in the app, or from a file) is used in place of the shared one until they go back to that. Updates of the shared one don't reach it.

Only the user adds, edits and removes them: no agent has a tool for it. An orchestrator may ask for a version, which waits for the user's approval. In the app it's **Coding agents** on a machine's page (`desktop/ui/harnesses`), made of the same parts as the connectors' (`desktop/ui/shelf`).

## How a machine gets them

The public repository `agentyard-harnesses` has a folder for each harness. Its CI checks them and publishes `index.json` and the files by their SHA-256 to the branch `published`, in the same format as the connectors' (`internal/pluginindex`), with `kind = "harness"` and the script's `version`. agentyard comes with a copy (`internal/harness/scripts`), so a first start needs no network.

```
go run ./internal/harness/publish <clone> <folder>   # what the CI runs: checks them all and writes what's published
make harnesses                                       # the published ones into agentyard's own copy
make harnesses FROM=<clone>                          # or those of a folder
AGENTYARD_HARNESSES=<clone, or an address>           # a daemon that gets its plugins from there alone, to work on one
```

`publish` refuses a plugin whose files changed while its version didn't, one whose version went down, and one that disappeared. With a folder, each change counts as a newer one, so the version can wait until it's published.

**Repositories of the user's own** (`internal/pluginindex/repos.go`, `<home>/repos.json`; connectors have theirs in the same file) come before agentyard's, in the order they were added, and agentyard's can be turned off. They're on GitHub, which has its list on the branch `published`, an https address of an `index.json`, a folder, or an ssh address (`git@github.com:acme/harnesses.git`, on any git server). With that one the machine gets the branch `published` by git, with its own ssh key, so the repository can be private (`internal/pluginindex/ssh.go`). Its job has to make that branch, as the public repository's does (`go run ./internal/harness/publish <clone> <out>`).

- A harness is the first one's that has it. One from another repository than the one in use counts as newer, whatever its number, and is tried like any other. So adding a repository moves a harness to it, and removing it moves it back.
- If the repository that the plugin in use came from can't be asked, it isn't replaced by another's.
- They're that machine's alone, and it asks them itself.

**One is checked before it's anything else**: the API it needs, the hash of each file, that it loads and has every function of a harness, that it names nothing of another harness's (its program, its files, its hosts), and that a new harness doesn't put itself before the one new agents have by default.

**On a machine** they're in `<home>/harnesses/<name>/<version>-<hash>/`, written whole or not at all. The hash is part of the name, and is compared each time one is read, so a damaged one isn't used. Which one is in use stands in `harnesses.json`, beside the programs' versions, as `<name>-plugin`. What can't be used gives way to the last that worked, and that to agentyard's own copy. An agentyard whose own copy is newer uses that at once, unless the user keeps another.

**A newer one is tried first**, as a newer program is (`internal/versions`, `internal/selfcheck`): daily, in a home of its own, with a stand-in for the model. A plugin is tried with the program in use, and a program with the plugin in use. If that fails and the other has a newer version too, both are tried together, and used together. What failed is tried again when the other one has changed. Before an agent here ever ran the harness there's no program to try with, so the plugin is only checked.

**Agents that run go on with the plugin they were started with**, through a restart or an update of agentyard. That's true of their hooks and their MCP server too, which are programs of their own, in a sandbox as well: the agent's state folder has a file `agentyard-plugin` that says which one, and sandboxes see it in `/opt/agentyard/harnesses`. An agent takes the newer one at its next start. What agentyard does for all agents (finding logins, answering for a service, the hosts of the swap proxy, installs) uses the newer one from the moment it's chosen. Nothing has to be restarted.

**A harness this agentyard doesn't come with** is under **Available** once its plugin is in the published list, with the sites it talks to, where its login is looked for and the isolations it runs in, to be seen before it's added. An agentyard that has no such plugin says that there's no such coding agent.

A try starts the program, sends it messages, uses agentyard's tools, and goes on with a conversation. It notices a plugin that starts the program wrongly, or whose hooks don't arrive. It may not notice a single hook that's read wrongly, when the harness also shows its state in its window's title: the repository's tests are for that.

Measured on an M-series Mac, the whole hook of Claude: 19.4 ms with agentyard's own copy, 19.9 ms with one from the store (the median of 60).

## No harness by name

The Go code names no harness, and `TestHarnessNamesStayInScripts` holds it to that: in texts, comments, the names of things and of files. What's only so for one harness is said in its script.

What goes between two agentyards, or is on a disk already, keeps the names it has there: `claude_login` in what a machine says of itself, for an older app, and the default harness's entry in a manifest from before all were in `host_harnesses`, which is read and no longer written.

## The tests

Tests here are about agentyard, and ask the registry for a harness. What one harness does is tested in the other repository, which imports these packages: a change of `luaharness`, or of the types in `internal/harness`, is tried there too, with a `go.work` that names both folders.

```
go test ./...    # in agentyard-harnesses
```

`TestNoFunctionGivesALoginAway` gives a login to every function there is, as each of its arguments, and looks for it in all that comes back. A new function is added to it.

`TestChains` puts the functions together in any order, and looks for the login in all that the script sees, in what goes out and in what runs. `TestBrokenLogins` has the real scripts look for a login in files that are wrong in any way, and `TestBrokenScripts` loads damaged scripts. Each is quick, with the same numbers each time; `AGENTYARD_FUZZ=1m` lets it go on for that long, with others:

```
AGENTYARD_FUZZ=1m go test -v -run 'TestChains|TestBroken' ./internal/harness/...
```

To see whether a change of `TestChains` still finds what it's there for, break the seal on purpose (have `lower` give plain text, let a query take a sealed one) and run it.

## Logins

A login, and every file that may hold one, comes to a script sealed. The script can pass it on and ask a few things of it, and never sees its text. What a service or a command answered comes sealed too, and can be a login, but is never run as a command or read as a setting: only what the user's own files and variables say is.

**What this doesn't cover.** A script writes the command that installs its harness and the one that starts it, and both run as the user. So it has to come from someone the user trusts as much as agentyard. Sealing keeps a mistake in a script from showing a login, and makes one that means harm easy to see in a review; it isn't a wall against its author. And a field that holds a login, under a name and with a look that don't say so, comes as text if the script reads it as `"string"` instead of `"secret"`.

## The guard

- A login, an agent's traffic and a page a script gets go only to its `hosts`.
- A script reads the folders it's given, and what its `reads` says. Nothing in it may be another harness's: not its login file, its Keychain item, or a folder one is in.
- `Declared()` gives all of this before anything in the script runs for a user, to show them.
- A call is stopped after 100 million steps, 128 MB or 20 seconds (3 minutes where the system may ask the user for a login).

A script's function that can't return an error, such as a status, gives nothing when it fails; the daemon's log says why ("the plugin of … failed").

## Speed

What a harness is (`info`, `auth`, `events`, `status`, `context`, `ui`) is read once, so it costs nothing later: `Status()` takes 8 ns on an M4. Reading one hook takes 4 µs.

A hook is a program of its own each time, and that has to compile its harness's script: 15 to 20 ms for all of it, where code in Go took 10. It compiles no other: harnesses are sorted by the `rank` that stands in a script's text, and nothing at the start of the program asks every harness something. A variable such as `var x = harness.All()…` would bring that back.

Tried and dropped:

- **Compiled scripts on disk.** Loading a script takes about 4 ms, nearly all of it compiling. golua can write compiled code, but the constants of one script hold each other in a circle, which its writer follows forever. Compiling once in each process is enough for the daemon.
- **Checking a script against the other harnesses when it's loaded.** Each hook would then compile every script. It's checked once, before a script first reads something of the user's.
- **Less garbage collection while a script compiles.** It saves about 1 ms of 7 in a hook.
