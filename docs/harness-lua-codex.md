# The Codex harness in Lua

The log and findings of `internal/harness/scripts/codex/codex.lua`. How a script is written is in [harness-lua.md](harness-lua.md).

It answers the whole of `harness.Adapter`. The Go adapter is as it was, and still what runs.

## The score

| | |
|---|---|
| The same as the Go adapter | 9243 of 9428 |
| With five times the inputs (`SCORE_N=2000`) | 35901 of 36628 |
| No input for it | 0 |
| Different for a reason the score doesn't know | 0 |
| The adapter's own tests, against the script | 19 pass, 1 skips itself (the live one) |

agy, claude and opencode are as before: 8641 / 8724, 37220 / 37311, 10389 / 10583.

With the scripts on, the tests of harness, spec, creds, setup, broker, daemon and cli pass.

To see whether the score would notice a mistake, 18 were made in the script one at a time (a hook's time, a host too many, a refresh token, a backup's name…). It caught 17; the last, a login file of exactly the size limit, has a case of its own now.

It has also run for real, once, without isolation and with the login this computer has. Agentyard installed Codex 0.180.0 and started it; no question came up, and it answered one message with agentyard's own tool. It first answered only in its window, and did it the right way when agentyard reminded it. The plan for that agent was the same as the Go adapter's. Not tried for real: a sandbox, an API key, a login in the Keychain, Linux and Windows.

## Log

| Step | codex | What changed |
|---|---|---|
| 1 | | Shared: TOML, a token's claims, and agentyard's placeholder |
| 2 | 1216 cases of `Configure` all failed | The first script. Most of it was the interpreter's bug with `a and b or c`, and one of its `gsub` (below) |
| 3 | 9224 / 9408, 48 with no known reason | Both written around; an account's id that looks like a token is no longer replaced by the one in the `id_token` |
| 4 | 9224 / 9408 | The 48 were read one by one: each is TOML's error that names a struct of Go's, or a word the script hid. The score now knows both; they still count as different |
| 5 | 9243 / 9428 | One more login file, of exactly the size limit |

## What still differs from Go

185 cases, all of them texts of errors or a field that's shown:

1. **105: an error that names a struct of Go's** says "an object", as in the other scripts. TOML's errors do that too.
2. **44: an error that shows what may be a login.**
   - `openai_base_url` with a key in the address: Go's error shows all of it. The script shows its scheme and host, then `[hidden]`.
   - A project's `.codex/config.toml` with something that isn't TOML under `env`: Go's error quotes it. The script's says `[hidden]`, and still gives the line and the key.
   - `model_provider` with a name that looks like a token.
3. **36: an account's id or an e-mail address that looks like a token** is left out.

## Functions added

In `toml.go` and `tokens.go` of `luaharness`; any harness can use them.

| | | Why |
|---|---|---|
| `toml.object(text)` | the whole file, to change some keys and write it back | Codex writes its own keys into `config.toml` too |
| `toml.read(text, shape)` | the fields that are expected, and what's wrong | as `json.read`: what has a secret's name or look, and all under `env` and `headers`, comes sealed |
| `toml.encode(table)` | TOML, in Go's order | sealed if something in it is |
| `jwt.read(token, shape)` | a token's claims: when it ends, the account | never the token, and its signature isn't checked |
| `base64.url(text)` | base64 as tokens have it | the `id_token` with no secret in it that Codex is shown |
| `path.abs(path)` | the whole path | Codex names its Keychain item by its home's |
| `s:placeholder()` | whether a sealed text is agentyard's own placeholder | to tell a login made in the window from one agentyard wrote |

A shape's fields now work for TOML as well as JSON. `TestNoFunctionGivesALoginAway` covers all of them, and `TestTOMLGivesNoLoginAway` the errors.

## Found in the interpreter (golua 0.4.3)

- `local x = a and b or c`, with `x` used by a later function, fails when `a` is false. This was known.
- **`gsub` with `^` goes on after the first match**: `("aaa"):gsub("^a", "x")` gives `xxx`, where Lua gives `xaa`. Use `re.replace`, or give `1` as the last argument.

## Found in the Go adapter

Kept as it is, and the script does the same:

- `openai_base_url` is OpenAI's if it has `api.openai.com` or `chatgpt.com` anywhere in it, so `https://chatgpt.com.example.net` counts too. Agentyard sends the login only to the real hosts all the same; what's wrong is that it doesn't say that such a login can't be reused.
- The error for another `openai_base_url` shows the whole address, with a key if there's one in it.
- With two fields of a wrong type in a TOML file, which one the error names is random: the decoder goes through a Go map. The score's inputs have only one each.
