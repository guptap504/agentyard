# Writing a connector

A connector lets agents use a service that isn't on your computer: mail, issues, a calendar, your company's own API. It's made of a plugin: one Lua file, and that's what you write. The user makes connectors of it, one for each login they have there, and names them. Your script doesn't know which one it runs for, so it needs nothing for that. agentyard runs it, adds your sign-in to its requests, and gives agents its tools, the same in every coding agent.

Those people share are in [agentyard-plugins](https://github.com/guptap504/agentyard-plugins), a folder for each, those of one company in a folder together. Two are good to start from: [slack.lua](https://github.com/guptap504/agentyard-plugins/blob/main/slack/slack.lua) (a key) and [gmail.lua](https://github.com/guptap504/agentyard-plugins/blob/main/google/gmail/gmail.lua) (a sign-in in the browser).

## A whole one

```lua
connector {
  name = "tracker",
  title = "Tracker",
  about = "The team's issue tracker",
  hosts = { "tracker.example.com" },
  sign_in = key {},
  setup = [[
1. Open [your keys](https://tracker.example.com/keys) and make one that may read and write issues.
2. Paste it below.
]],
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

## Writing it in agentyard

**Connectors › Write a plugin…** asks for a name and opens a small one that works, with a connector to try it. **Edit** opens any other. Saving a change to one that came from the plugins makes it your version, and you can go back.

- **As you type** it's checked. A mistake is underlined, with what's wrong under the text.
- **Try it** runs a tool with what you give it. It runs the text as it is in the editor, saved or not, with your sign-in (you choose whose, if several connectors use it), so a tool that changes something changes it for real. You see what an agent would get, what the script printed, and every request with its answer.
- **Setup** shows your `setup` as the user will read it.
- **Saving** (⌘S, or Ctrl+S) gives it to agents at once. Nothing has to restart.

It's a file, `~/.agentyard/connectors/tracker.lua`. Write it in another editor if you like, or have an agent do it: the page follows the file as it's saved, and so do agents. A file you put there yourself is a plugin too: **Add** makes a connector of it.

To give it to somebody else, send them the file: **Add a script…** shows them what it declares before it's added. To give it to everybody, open a pull request in [agentyard-plugins](https://github.com/guptap504/agentyard-plugins), with the file as `tracker/tracker.lua`, or in a folder of several for one company: `google/gmail/gmail.lua`. It's then in everybody's list, under **Plugins**.

## An MCP server instead

If the service has an MCP server on the web, there's nothing to write: **Connectors › Add an MCP server…** takes its address, finds out how you sign in, and makes the plugin. That plugin says `mcp` instead of having tools:

```lua
connector {
  api = 2,
  name = "linear",
  title = "Linear",
  mcp = "https://mcp.linear.app/mcp",
  sign_in = oauth {
    authorize = "https://mcp.linear.app/authorize",
    token = "https://mcp.linear.app/token",
    register = "https://mcp.linear.app/register",
    scopes = { "read", "write" },
    params = { resource = "https://mcp.linear.app/mcp" },
  },
}
```

- Its tools are what the server says it has, for whoever is signed in. agentyard asks for them as you sign in, when you choose **Look again**, and once they're an hour old as an agent looks.
- A tool that the server marks as read only is one that reads. All others change something, so an agent that may only read can't use them.
- `hosts` and `tool { … }` are left out: it calls that server, and nothing else.
- An agent gets the tools in short, and asks for all that one takes before it uses it.
- It has to speak Streamable HTTP. Questions a server asks in the middle of a call, and pictures in its answers, aren't passed on.

Share it as any plugin, with an `about` and a `setup`.

## With an agent

An agent in agentyard can write a plugin and test it by itself, whichever coding agent it is. Clone [agentyard-plugins](https://github.com/guptap504/agentyard-plugins), or use any folder, add an agent there, and ask. There's nothing to install. It has two tools for it:

- **`plugin_check`** checks a script, or every plugin in a folder, by the rules below and those of agentyard-plugins. It gives the line of a mistake.
- **`plugin_try`** runs a tool of the script as agentyard would, with answers the agent makes up in place of the service. It gets what an agent would, what the script printed, and each request with its body. Where no answer fits, the run stops and shows the request.

Neither calls the service nor uses a sign-in, so nothing real changes, and the made-up answers are only as right as whoever wrote them. Before you share a plugin, add it with **Add a script…** and use **Try it** on the real service.

## connector { … }

It comes first, once.

| Field | |
|---|---|
| `name` | Lower case letters, digits and `_`, up to 31. It stays the same: connectors know their plugin by it. |
| `title` | What people call the service. The first connector gets this name unless the user gives another. |
| `about` | A line for people and agents |
| `hosts` | Every host it calls: `"api.example.com"`, or `"*.example.com"` for all under that. No request goes anywhere else. They're https; `"localhost:8080"` and `"127.0.0.1:8080"` may be http. |
| `setup` | What the user does before it works, in Markdown, such as where a key is made. They see it when they open the connector. `[[ … ]]` holds a text of several lines. Pictures aren't loaded. |
| `sign_in` | One of the below. Left out: the service needs none. |
| `mcp` | The address of an MCP server, whose tools it then has ([above](#an-mcp-server-instead)). It needs `api = 2`. |
| `chat` | `"telegram"`, for a bot at Telegram: the user can then write to their agents with it, and hear from them. agentyard does that itself, with the key; your script has no part in it. It needs `api = 4`. |
| `api` | What it needs of agentyard. `2` for `mcp` and `register`, `3` for `path` in `key`, `4` for `chat`; all else on this page is `1`, which is what it is if left out. What comes later says its number, and an older agentyard then says that it's too old for the script. |

| Sign-in | |
|---|---|
| `key { header, prefix }` | The user pastes a key. It's sent as `Authorization: Bearer …`, or in `header`, after `prefix`. |
| `key { path }` | For a service that wants the key in the address, such as Telegram: `key { path = "/bot{key}" }`. agentyard puts it before the path of each request, so the script calls `https://api.telegram.org/sendMessage`, without the key. It needs `api = 3`. |
| `oauth { authorize, token, scopes, params, register }` | The user signs in in the browser, with a client ID and secret of their own app at the service, whose redirect address is `http://127.0.0.1` with any port. PKCE is always used. `params` are added to the sign-in address. agentyard renews the sign-in. With `register`, an address where apps register themselves (RFC 7591), the user needs no app of their own. |
| `google { "scope", … }` | OAuth, set up for Google |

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

`access` matters. An agent that may only read can't use a tool that writes, and a tool that says it reads can only GET. With **Read, and ask me to change**, the user sees the tool's name, `about` and all its input, and says yes or no: write `about` so that it's enough to decide by. A tool that changes something by its id should take its name too, and check it: nobody can tell from an id what they're saying yes to.

## What a script can call

| | |
|---|---|
| `http.get(address, options)`, `http.post`, `http.put`, `http.patch`, `http.delete` | Returns the answer (a table if it's JSON, else a text), and `{ status, headers }`. An answer that isn't 2xx is an error with the service's own words; `pcall` catches it. |
| `json.encode(value)`, `json.decode(text)`, `json.list(table)` | An empty table is `{}` in JSON; `json.list({})` is `[]`. |
| `base64.encode(text)`, `base64.url(text)`, `base64.decode(text)` | `url` is the kind for addresses. `decode` takes both. |
| `url.escape(text)` | For a part of a path |
| `html.text(html)` | What a page or mail says, without its markup |
| `print(…)` | Shows in **Try it**. Agents don't get it. |
| `time.now()` | Now, such as `2026-12-31T09:30:00+01:00` |

The options are `query`, `headers`, and one of `json`, `form` and `body`. Always give values in `query`, or through `url.escape`, never by joining them into an address: they're an agent's.

Lua's own `string`, `table`, `math` and `utf8` are there, and `error("…")`, whose text the agent reads. There are no files, no programs, no other modules, and no `load`. A script never sees the sign-in: a header for it is refused, and if the service repeats it, it's replaced by `[hidden]`.

## Limits

For one call: 2 minutes, 128 MB of memory, 60 requests of up to 40 seconds each, and 10 MB for an answer. What an agent gets is cut at 60,000 characters, so return the fields that matter, not all the service sends.
