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

## Log

| Step | agy | claude | opencode | What changed |
|---|---|---|---|---|
| 1 | 8663 / 8788 | | | The first script, and the score |
| 2 | 8705 / 8788 | | | A file's own hidden values can go back in it along with what agentyard plans; `text.first` |
| 3 | 8641 / 8724 | 37221 / 37311 | | Claude's script. A sealed text can be put behind a text (`with_prefix`), and read as a whole number (`integer`). The score takes turns with the inputs of functions that come from many starts |

Tried and dropped:

- **Compiled scripts on disk.** Loading a script takes about 4 ms, nearly all of it compiling. golua can write compiled code, but the constants of one script hold each other in a circle, which its writer follows forever. Compiling once in each process is enough for the daemon.
