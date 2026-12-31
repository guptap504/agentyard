# Writing a connector

A connector lets agents use a service that isn't on your computer: mail, issues, a calendar, your company's own API. It's one Lua file. agentyard runs it, adds your sign-in to its requests, and gives agents its tools, the same in every coding agent.

agentyard comes with two, which are good to start from: [github.lua](../internal/connectors/builtin/github.lua) (a key) and [gmail.lua](../internal/connectors/builtin/gmail.lua) (a sign-in in the browser).

## A whole one

```lua
connector {
  name = "tracker",
  title = "Tracker",
  about = "The team's issue tracker",
  hosts = { "tracker.example.com" },
  sign_in = key { help = "Make a key at https://tracker.example.com/keys" },
}

tool {
  name = "list",
  access = "read",
  about = "List issues, the newest first",
  input = {
    { name = "state", about = "open or closed. Both if left out.", optional = true },
  },
  run = function(input)
    return http.get("https://tracker.example.com/api/issues", { query = { state = input.state } })
  end,
}

tool {
  name = "create",
  access = "write",
  about = "Create an issue",
  input = { { name = "title" }, { name = "text", optional = true } },
  run = function(input)
    local made = http.post("https://tracker.example.com/api/issues", { json = input })
    return "Created " .. made.url
  end,
}
```

Save it as `tracker.lua`, then **Settings › Connectors… › Add a script…**. You see what it declares before it's added. To change it, edit your file and add it again.

## connector { … }

It comes first, once.

| Field | |
|---|---|
| `name` | Lower case letters, digits and `_`, up to 31. Not the name of one of agentyard's own. |
| `title` | What people call it |
| `about` | A line for people and agents |
| `hosts` | Every host it calls: `"api.example.com"`, or `"*.example.com"` for all under that. No request goes anywhere else. They're https; `"localhost:8080"` and `"127.0.0.1:8080"` may be http. |
| `sign_in` | One of the below. Left out: the service needs none. |

| Sign-in | |
|---|---|
| `key { help, header, prefix }` | The user pastes a key. It's sent as `Authorization: Bearer …`, or in `header`, after `prefix`. |
| `oauth { authorize, token, scopes, params, help }` | The user signs in in the browser, with a client ID and secret of their own app at the service, whose redirect address is `http://127.0.0.1` with any port. PKCE is always used. `params` are added to the sign-in address. agentyard renews the sign-in. |
| `google { "scope", … }` | OAuth, set up for Google |

Put the link where the user gets a key in `help`: it shows as a button.

If a new version of a script changes its hosts or how it signs in, the user signs in again: a sign-in is only for what it was given to.

## tool { … }

| Field | |
|---|---|
| `name` | As above |
| `about` | What it does. It's all an agent knows of the tool, so say what's special: the search words, the formats, the limits. |
| `access` | `"read"` or `"write"`. Left out, it's `"write"`. |
| `posts` | `true` for a tool that only reads, but has to POST for that, such as a search with a body. The user is told. |
| `input` | A list of `{ name, type, about, optional }`. The type is `string` (if left out), `integer`, `number`, `boolean` or `list` (of strings). |
| `run` | A function that gets the input and returns a text or a table, which the agent reads as JSON |

Input is checked before `run`: what's required is there, each value has its type, and nothing else is in it.

`access` matters. An agent that may only read can't use a tool that writes, and a tool that says it reads can only GET. With **Read, and ask me to change**, the user sees the tool's name, `about` and all its input, and says yes or no: write `about` so that it's enough to decide by.

## What a script can call

| | |
|---|---|
| `http.get(address, options)`, `http.post`, `http.put`, `http.patch`, `http.delete` | Returns the answer (a table if it's JSON, else a text), and `{ status, headers }`. An answer that isn't 2xx is an error with the service's own words; `pcall` catches it. |
| `json.encode(value)`, `json.decode(text)`, `json.list(table)` | An empty table is `{}` in JSON; `json.list({})` is `[]`. |
| `base64.encode(text)`, `base64.url(text)`, `base64.decode(text)` | `url` is the kind for addresses. `decode` takes both. |
| `url.escape(text)` | For a part of a path |
| `html.text(html)` | What a page or mail says, without its markup |
| `time.now()` | Now, such as `2026-12-31T09:30:00+01:00` |

The options are `query`, `headers`, and one of `json`, `form` and `body`. Always give values in `query`, or through `url.escape`, never by joining them into an address: they're an agent's.

Lua's own `string`, `table`, `math` and `utf8` are there, and `error("…")`, whose text the agent reads. There are no files, no programs, no other modules, and no `load`. A script never sees the sign-in: a header for it is refused, and if the service repeats it, it's replaced.

## Limits

For one call: 2 minutes, 128 MB of memory, 60 requests of up to 40 seconds each, and 10 MB for an answer. What an agent gets is cut at 60,000 characters, so return the fields that matter, not all the service sends.
