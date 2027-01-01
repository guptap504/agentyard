# Coding harnesses in Lua

A coding harness is a plugin: a folder with a script, `<name>.lua`, and the files it brings. Everything agentyard knows of a harness is in there, so what a harness changes is put right by publishing a script, with no new agentyard.

They're made in [agentyard-harnesses](https://github.com/guptap504/agentyard-harnesses), with their tests. [HARNESSES.md](https://github.com/guptap504/agentyard-harnesses/blob/main/HARNESSES.md) there says how one is written and which functions there are, and its README how to fix one. This is about how agentyard runs them.

## Where they are

- `internal/harness/scripts` is the copy agentyard comes with. Nobody edits it: `make harnesses` gets the published ones, and `make harnesses FROM=<a clone>` those of a clone.
- `internal/harness/luaharness` runs them: it makes a `harness.Adapter` of a script. What a script can't do yet becomes a function or a field there that any harness could use.
- `internal/harness/all` puts them in the registry, which all other code asks.

To run agentyard with the plugins of a clone, start it with `AGENTYARD_HARNESSES=<the clone's whole path>`.

## No harness by name

The Go code names no harness, and `TestHarnessNamesStayInScripts` holds it to that: in texts, comments, the names of things and of files. What's only so for one harness is said in its script.

What goes between two agentyards, or is on a disk already, keeps the names it has there: `claude_login` in what a machine says of itself, for an older app, and the default harness's entry in a manifest from before all were in `host_harnesses`, which is read and no longer written.

## The tests

Tests here are about agentyard, and ask the registry for a harness. What one harness does is tested in the other repository, which imports these packages: a change of `luaharness`, or of the types in `internal/harness`, is tried there too, with a `go.work` that names both folders.

```
go test ./...    # in agentyard-harnesses
```

`TestNoFunctionGivesALoginAway` gives a login to every function there is, as each of its arguments, and looks for it in all that comes back. A new function is added to it.

## Logins

A login, and every file that may hold one, comes to a script sealed. The script can pass it on and ask a few things of it, and never sees its text.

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
