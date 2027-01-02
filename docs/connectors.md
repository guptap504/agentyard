# Writing a connector

A connector lets agents use a service that isn't on your computer: mail, issues, a calendar, your company's own API. It's made of a plugin: one Lua file, and that's what you write. The user makes connectors of it, one for each login they have there, and names them. Your script doesn't know which one it runs for, nor on which machine the agent is that uses it, so it needs nothing for that: it always runs on the machine that the login is on. agentyard runs it, adds your sign-in to its requests, and gives agents its tools, the same in every coding agent.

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

In the app, the script is called a connector, and each login in it an account. **Connectors › Write a connector…** asks for a name and opens a small one that works, with an account to try it. **Edit its script**, in the **⋯** menu of any other, opens that. Saving a change to a shared one makes it your version, and you can go back.

- **As you type** it's checked. A mistake is underlined, with what's wrong under the text.
- **Try it** runs a tool with what you give it. It runs the text as it is in the editor, saved or not, with your sign-in (you choose whose, if it has several accounts), so a tool that changes something changes it for real. You see what an agent would get, what the script printed, and every request with its answer.
- **Setup** shows your `setup` as the user will read it.
- **Saving** (⌘S, or Ctrl+S) gives it to agents at once. Nothing has to restart.

It's a file, `~/.agentyard/connectors/tracker.lua`. Write it in another editor if you like, or have an agent do it: the page follows the file as it's saved, and so do agents. A file you put there yourself is a connector too: **Add account** lets agents use it.

To give it to somebody else, send them the file: **From a file…**, under **Available**, shows them what it declares before it's added. To give it to everybody, open a pull request in [agentyard-plugins](https://github.com/guptap504/agentyard-plugins), with the file as `tracker/tracker.lua`, or in a folder of several for one company: `google/gmail/gmail.lua`. It's then in everybody's list, under **Available**. For your own company or group, publish a repository of your own, such as a fork of that one, which they add under **Available › Repositories…**. It can be private: give its ssh address (`git@github.com:acme/plugins.git`, on any git server). The machine then gets the branch `published` with its own ssh key, which agentyard never sees.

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
- **`plugin_try`** runs a tool of the script as agentyard would, with answers the agent makes up in place of the service. It gets what an agent would, what the script printed, and each request with its body. Where no answer fits, the run stops and shows the request. It runs the functions of a [`chat`](#chat---) the same way, one at a time: `chat` is the function's name, `args` what it gets after `at`, and `kept` what `keep.get` finds. What the function gave comes back, its `fail`, what it kept, and for `receive` and `beat` what went to the socket and what was heard.

Neither calls the service nor uses a sign-in, so nothing real changes, and the made-up answers are only as right as whoever wrote them. Before you share a plugin, add it with **From a file…** and use **Try it** on the real service.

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
| `api` | What it needs of agentyard. `2` for `mcp` and `register`, `3` for `path` in `key`, `5` for a [chat](#chat---) and what it brings; all else on this page is `1`, which is what it is if left out. What comes later says its number, and an older agentyard then says that it's too old for the script. |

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

## chat { … }

With this, the user can write to their agents through the service, and hear from them. agentyard knows no service itself: the script says how to listen, write and edit there. Whom a message is for, who may write, approvals, notices, commands and the machine that stands in are agentyard's, and the same for all.

It comes after `connector`, needs `api = 5`, and a bot that signs in with `key { … }`. [Telegram](https://github.com/guptap504/agentyard-plugins/blob/main/telegram/telegram.lua) is the shortest whole one, and Discord and Slack are there too.

```lua
chat {
  open = function(at)
    local me = http.get("https://chat.example.com/me")
    return { id = me.id, name = "@" .. me.name, link = "https://chat.example.com/" .. me.name .. "?start={code}", topics = true, text = 4000 }
  end,
  poll = function(at, from, wait)
    local r = http.get("https://chat.example.com/updates", { query = { after = from, wait = wait } })
    return { messages = r.messages, next = r.last }
  end,
  send = function(at, m) … end,
  edit = function(at, id, m) … end,
}
```

Each call is a run of its own, so a variable doesn't last from one to the next: `keep.set(name, value)` and `keep.get(name)` do, up to 1 MB, until agentyard restarts. `at` is where the chat is: `at.chat`, `at.user` (both `""` until the user connected), and `at.threads`, those it has to do with. What you call a chat, a thread, a message and a user is yours to choose: agentyard only gives it back.

| Function | |
|---|---|
| `open(at)` | Signs in, and says [who the bot is](#who-the-bot-is). Runs first, and after trouble. |
| `send(at, m)` | Sends [a message](#a-message-to-send), and gives its id |
| `edit(at, id, m)` | Changes it |
| `topic(at, name)` | Makes a thread, channel or topic for an agent, and gives its id |
| `busy(at, thread)` | Shows that somebody's typing. `thread` may be `""`. |
| `got(at, id)` | Shows that a message arrived, where there's no typing |
| `pressed(at, press, text)` | Answers the press of a button. `text` may be `""`. |
| `offer(at, o)` | Tells the service what the user can say, so that it suggests it: `o.commands` (each `name`, `about`, and `takes`: `"agent"`, `"time"` or nothing), `o.agents` (each `name`, and `command`: the name as a command), and `o.gone`, the names that aren't agents any more |
| `marked(at, id)` | How many seconds ago a message was sent or last changed, by the service's clock. Needed where several programs can listen with one key: so a computer and the machine that stands in for it see who listens. |

`open`, `send` and `edit` have to be there. To listen, it has either `poll`, or `connect` with `receive`, `start` and `past`.

**`poll(at, from, wait)`** waits up to `wait` seconds (30 at most) for what came after `from`, and gives `{ messages = { … }, next = … }`. `next` is the `from` of the next call, and `""` is the first one.

**A connection** is for a service that sends by itself:

| | |
|---|---|
| `connect(at)` | Gives the address, `wss://…`. Its host is in `hosts`. |
| `receive(at, text, code)` | Gets each message of the connection. When the service closes it, `text` is `""` and `code` says why. |
| `beat(at)` | Runs as often as `socket.every` said |
| `start(at)` | The place in time that is now, as `past` takes it |
| `past(at, from)` | Gives a list of what was written after `from`. Asked after each gap, so nothing is lost. What it has in common with `receive` is told apart by `message`. |

In `receive` and `beat`, `socket.ready()` says that it's signed in, `socket.send(text)` sends, `socket.every(seconds)` sets the beat, and `hear(message)` passes on what somebody wrote. `socket.send(text, true)` puts the key in for `{key}`, which the script never sees. agentyard connects again by itself.

### What somebody wrote

`poll` and `past` give these, and `hear` takes one:

| | |
|---|---|
| `who`, `name` | The user's id, and what to call them |
| `chat` | Left out if the bot isn't to listen there, such as in a group |
| `thread` | The thread, if it's in one |
| `message`, `to` | Its id, and that of the message it replies to |
| `text` | What they wrote, with names as `@web` |
| `other` | `true` if there's something besides text, such as a picture |
| `press` | For a button: what `pressed` needs to answer it. `text` is then the button's `press`, and `message` the one it's under. |
| `at` | For a connection: its place in time, as `from` in `past` |

Leave out what bots wrote, this one too. agentyard listens only to the account that was connected: give it everyone's messages, and never answer them yourself.

### A message to send

| | |
|---|---|
| `m.text` | The text, in the `style` that `open` gave |
| `m.plain` | The same without any style, if the service can't read it |
| `m.buttons` | Rows of `{ text, press }`. `press` is up to 64 characters. |
| `m.thread`, `m.to` | The thread, and the message it replies to, or nothing |
| `m.quiet`, `m.calls` | It makes no sound; the user is to be called by name |
| `m.answer` | The user is to answer it: who that's for |

Turn previews of links off: they'd have the service open an address that an agent wrote.

### Who the bot is

`open` gives:

| | |
|---|---|
| `id`, `name` | The bot's id, which ties the chat to it, and its name |
| `link`, `how` | Where the user opens the chat. With `{code}` in it, opening it connects them, if the service then sends `/start <code>`. Otherwise agentyard shows a code to write, and `how` says where. |
| `topics`, `note` | `true` if it can make threads, and what the user could change there for that |
| `shared` | `true` if others can write in the chat too |
| `toasts` | `true` if what `pressed` says goes away by itself |
| `slash` | `"!"`, if the service keeps `/` to itself |
| `text`, `rows`, `wide` | How long a message may be, and how many rows of buttons, and buttons in a row |
| `looks` | `true` if a connection can lose messages, so that `past` is asked now and then |
| `style` | `{ html = true, bold = { "<b>", "</b>" }, code = { … }, pre = { … } }`. Left out, it's Markdown with `**`. `html`: `&`, `<` and `>` are written `&amp;`, `&lt;` and `&gt;`. |

### When it goes wrong

`fail { kind = "…", text = "…" }` ends the run, and the user reads the text, so say what they can do. Kinds: `"key"`, the service doesn't know the key; `"left"`, the bot can't write to the user any more; `"thread"`, that thread is gone; `"unfit"`, the service won't have this message; `"later"`, after `wait` seconds; `"taken"`, another program listens with this key. Without one, agentyard tries again after a while.

### A second key

Some services want another key to listen. `second = { title = "App-level token", about = "Starts with xapp-" }` in `chat` asks the user for it, next to the first. A request with `second = true` is signed in with that one, as `Authorization: Bearer …`.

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
| `time.unix()`, `time.parse(text)` | Seconds since 1970: now, or of a date such as the one above or an answer's `date` header. They need `api = 5`. |

The options are `query`, `headers`, and one of `json`, `form` and `body`. With `any = true` (`api = 5`), an answer that isn't 2xx is no error. Always give values in `query`, or through `url.escape`, never by joining them into an address: they're an agent's.

Lua's own `string`, `table`, `math` and `utf8` are there, and `error("…")`, whose text the agent reads. There are no files, no programs, no other modules, and no `load`. A script never sees the sign-in: a header for it is refused, and if the service repeats it, it's replaced by `[hidden]`.

## Limits

For one call: 2 minutes, 128 MB of memory, 60 requests of up to 40 seconds each, and 10 MB for an answer. What an agent gets is cut at 60,000 characters, so return the fields that matter, not all the service sends.
