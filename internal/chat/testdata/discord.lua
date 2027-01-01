-- Discord: chat with agents, plus servers, channels, messages, replies and
-- reactions via a bot token.
--
-- The chat is on a server of the user's own: a channel for each agent, that
-- only the two see, and a role for each, so that @web is suggested as they
-- type. It's known as server/channel, the one they paired in, and a message as
-- channel/message.

connector {
  api = 5,
  name = "discord",
  title = "Discord",
  about = "Servers, channels and messages in Discord: read, post, reply, react and delete",
  hosts = { "discord.com", "*.discord.gg" },
  sign_in = key { header = "Authorization", prefix = "Bot " },
  setup = [[
1. Open the [Discord Developer Portal](https://discord.com/developers/applications), choose **New Application**, give it a name (such as `agentyard`), and choose **Create**.
2. Open **Bot** in the sidebar:
   - Under **Privileged Gateway Intents**, turn on **Message Content Intent** and choose **Save Changes**.
   - Under **Token**, choose **Reset Token**, confirm, and copy the token (Discord shows it only once).
3. Paste the token below.
4. To chat with your agents, make a Discord server just for this — **Chat with your agents** will give you a link that adds the bot to it with the permissions it needs.

To use Discord tools on another server, open **OAuth2 › URL Generator** in the Developer Portal, tick **bot**, pick **View Channels**, **Read Message History**, **Send Messages**, and **Add Reactions** (plus **Manage Messages** if agents may delete others' messages), and open the generated URL to add the bot there.

You can reset the token or remove the bot from any server at any time.
]],
}

local api = "https://discord.com/api/v10"
local intent_help = "In Discord's Developer Portal, open the bot, then Bot, and turn on Message Content Intent."
local bad_key = "Discord doesn't know the bot's token any more. Sign out, and paste the one its Bot page gives you now."

-- ---- chat helpers

local function clip(s, n)
  if #s <= n then
    return s
  end
  while n > 0 and s:byte(n + 1) >= 0x80 and s:byte(n + 1) < 0xC0 do
    n = n - 1
  end
  return s:sub(1, n)
end

-- check fails with a ChatError if a Discord HTTP answer wasn't 2xx.
local function check(r, info)
  if info.status < 300 then
    return r, info.headers.date
  end
  local e = type(r) == "table" and r or {}
  local said = "Discord says: " .. tostring(e.message or info.status)
  if info.status == 401 then
    fail { kind = "key", text = bad_key }
  elseif info.status == 429 then
    local wait = tonumber(e.retry_after) or tonumber(info.headers["retry-after"]) or 1
    fail { kind = "later", text = said, wait = wait + 0.1 }
  elseif e.code == 10003 then
    fail { kind = "thread", text = "that channel is gone" }
  elseif e.code == 50013 or e.code == 50001 or e.code == 10004 then
    fail { text = "The bot may not do that on your server. Disconnect and connect again, and leave all it asks for turned on." }
  elseif info.status == 400 then
    fail { kind = "unfit", text = said }
  end
  fail { text = said }
end

-- ask gives the answer, and Discord's own time.
local function ask(method, path, body)
  return check(http[method](api .. path, { json = body, any = true }))
end

local function split(s)
  return (s or ""):match("^([^/]*)/?(.*)$")
end

-- flake is the least id of something made then: ids count up with time.
local function flake(seconds)
  return (seconds - 1420070400) * 1000 << 22
end

local function called(u)
  local un = u.username or ""
  if u.global_name and u.global_name ~= "" and u.global_name ~= un then
    return u.global_name .. " (@" .. un .. ")"
  end
  return "@" .. un
end

-- place is where a channel is: in the user's chat, a thread of it unless it's
-- the one they paired in, or a chat of its own.
local function place(at, server, channel)
  local mine, main = split(at.chat)
  if server ~= mine then
    return server .. "/" .. channel, nil
  end
  return at.chat, channel ~= main and channel or nil
end

local function all_roles(server)
  local all, names = ask("get", "/guilds/" .. server .. "/roles"), {}
  for _, r in ipairs(all or {}) do
    names[r.id] = r.name
  end
  keep.set("roles", names)
  keep.set("roles_at", time.unix())
  return all or {}
end

local function role(at, id)
  local names = keep.get("roles") or {}
  if not names[id] and at.chat ~= "" and time.unix() - (keep.get("roles_at") or 0) > 10 then
    all_roles((split(at.chat)))
    names = keep.get("roles") or {}
  end
  return names[id]
end

local function said(at, m, server, channel)
  local a = m.author or {}
  if a.bot or m.webhook_id or not server or (m.type ~= 0 and m.type ~= 19) then
    return nil
  end
  local s = { who = a.id, name = called(a), message = channel .. "/" .. m.id, at = m.id, other = #(m.attachments or {}) > 0 }
  s.chat, s.thread = place(at, server, channel)
  local r = m.message_reference
  if r and m.type == 19 and r.message_id then
    s.to = (r.channel_id or channel) .. "/" .. r.message_id
  end
  local me = keep.get("me")
  s.text = (m.content or ""):gsub("<@&(%d+)>", function(id)
    local n = role(at, id)
    return n and "@" .. n or nil
  end):gsub("<@!?(%d+)>", function(id)
    return id == me and "" or nil
  end):match("^%s*(.-)%s*$")
  return s
end

-- within 3 seconds
local function answer(x, v)
  return ask("post", "/interactions/" .. x.id .. "/" .. url.escape(x.token) .. "/callback?with_response=true", v)
end

local function act(at, x)
  local u = (x.member or {}).user or x.user or {}
  local server = split(at.chat)
  if at.user == "" or u.id ~= at.user or x.guild_id ~= server then
    if x.type == 4 then
      answer(x, { type = 8, data = { choices = json.list {} } })
    else
      answer(x, { type = 4, data = { content = "This bot listens to somebody else.", flags = 64 } })
    end
    return
  end
  local s = { who = u.id, name = called(u) }
  s.chat, s.thread = place(at, x.guild_id, x.channel_id)
  local d, given = x.data or {}, {}
  for _, o in ipairs(d.options or {}) do
    local v = o.value ~= nil and tostring(o.value) or ""
    given[o.name] = v
    if o.focused then
      given.typed = v:lower()
    end
  end
  if x.type == 3 and x.message then
    answer(x, { type = 6 })
    s.message, s.press, s.text = x.channel_id .. "/" .. x.message.id, x.token, d.custom_id
    hear(s)
  elseif x.type == 4 then
    local found = {}
    for _, n in ipairs(keep.get("agents") or {}) do
      if #found < 25 and #n <= 100 and n:lower():find(given.typed or "", 1, true) then
        found[#found + 1] = { name = n, value = n }
      end
    end
    answer(x, { type = 8, data = { choices = json.list(found) } })
  elseif x.type == 2 then
    local arg = given.agent or given.time or ""
    s.text = "/" .. (d.name or "") .. (arg ~= "" and (" " .. arg) or "")
    if d.name == "ask" then
      s.text = "@" .. (given.agent or "") .. " " .. (given.message or "")
    end
    -- What they said shows in the answer: the command itself doesn't stay.
    local r = answer(x, { type = 4, data = { content = clip("**" .. called(u) .. ":** " .. s.text, 1900), flags = 4, allowed_mentions = { parse = json.list {} } } })
    local m = type(r) == "table" and r.resource and r.resource.message
    s.message = x.channel_id .. "/" .. (m and m.id or x.id)
    hear(s)
  end
end

local function body(at, m)
  local b = { content = m.text or "", flags = m.quiet and 4100 or 4, allowed_mentions = { parse = json.list {} } } -- no previews: Discord would open what an agent wrote
  if m.calls and at.user ~= "" then
    b.content = "<@" .. at.user .. "> " .. b.content
    b.allowed_mentions.users = { at.user }
  end
  local rows = {}
  for _, r in ipairs(m.buttons or {}) do
    local row = {}
    for j, x in ipairs(r) do
      row[j] = { type = 2, style = 2, label = x.text, custom_id = x.press }
    end
    if #row > 0 then
      rows[#rows + 1] = { type = 1, components = row }
    end
  end
  b.components = json.list(rows)
  return b
end

local function heartbeat()
  local seq = keep.get("seq")
  socket.send(seq and json.encode { op = 1, d = seq } or '{"op":1,"d":null}')
end

chat {
  open = function()
    local u, app = ask("get", "/users/@me"), ask("get", "/applications/@me")
    if (app.flags or 0) & (1 << 18 | 1 << 19) == 0 then
      fail { text = "The bot can't read what you write yet. " .. intent_help }
    end
    keep.set("me", u.id)
    keep.set("app", app.id)
    -- See and write in channels and threads, read what was written, and make
    -- the agents' channels and roles.
    local may = 1 << 10 | 1 << 11 | 1 << 16 | 1 << 38 | 1 << 4 | 1 << 28
    return {
      id = u.id,
      name = "@" .. u.username,
      link = string.format("https://discord.com/oauth2/authorize?client_id=%s&scope=bot+applications.commands&permissions=%d", app.id, may),
      how = "Add the bot to a server of your own, best one made just for this: it makes a channel there for each agent. Then write this in any channel of it",
      topics = true,
      shared = true,
      text = 1800,
      rows = 5,
      wide = 5,
    }
  end,

  connect = function()
    return ask("get", "/gateway/bot").url:gsub("/+$", "") .. "/?v=10&encoding=json"
  end,

  receive = function(at, text, code)
    if code == 4004 then
      fail { kind = "key", text = bad_key }
    elseif code == 4013 or code == 4014 then
      fail { kind = "key", text = "The bot can't read what you write. " .. intent_help }
    elseif code then
      return
    end
    local e = json.decode(text)
    if e.s then
      keep.set("seq", e.s)
    end
    if e.op == 10 and e.d and e.d.heartbeat_interval then
      keep.set("seq", nil)
      keep.set("heard", true)
      socket.every(e.d.heartbeat_interval / 1000)
      socket.send(json.encode { op = 2, d = {
        token = "{key}", intents = 1 | 1 << 9 | 1 << 15,
        properties = { os = "agentyard", browser = "agentyard", device = "agentyard" },
      } }, true)
    elseif e.op == 11 then
      keep.set("heard", true)
    elseif e.op == 1 then
      heartbeat()
    elseif e.op == 7 or e.op == 9 then
      fail { text = "Discord asks for a new connection" }
    elseif e.t == "READY" then
      socket.ready()
    elseif e.t == "MESSAGE_CREATE" then
      local s = said(at, e.d, e.d.guild_id, e.d.channel_id)
      if s then
        hear(s)
      end
    elseif e.t == "INTERACTION_CREATE" then
      act(at, e.d)
    end
  end,

  beat = function()
    if not keep.get("heard") then -- the other side is gone, or this computer slept
      fail { text = "the connection to Discord broke" }
    end
    keep.set("heard", false)
    heartbeat()
  end,

  start = function()
    return string.format("%d", flake(time.unix()))
  end,

  -- What was written meanwhile, up to a day back.
  past = function(at, from)
    local server, main = split(at.chat)
    if server == "" then
      return json.list {}
    end
    local first = math.max(tonumber(from) or 0, flake(time.unix() - 86400))
    local mine, out = { [main] = true }, {}
    for _, t in ipairs(at.threads or {}) do
      mine[t] = true
    end
    local all = ask("get", "/guilds/" .. server .. "/channels")
    local active = ask("get", "/guilds/" .. server .. "/threads/active")
    for _, c in ipairs(type(active) == "table" and active.threads or {}) do
      all[#all + 1] = c
    end
    local seen = {}
    for _, c in ipairs(all or {}) do
      if c.id and not seen[c.id] and (mine[c.id] or mine[c.parent_id or ""]) and (tonumber(c.last_message_id or "0") or 0) > first then
        seen[c.id] = true
        local after = first
        for _ = 1, 3 do
          local got = ask("get", string.format("/channels/%s/messages?limit=100&after=%d", c.id, after))
          for _, m in ipairs(got or {}) do
            after = math.max(after, tonumber(m.id) or 0)
            local s = said(at, m, server, c.id)
            if s then
              out[#out + 1] = s
            end
          end
          if type(got) ~= "table" or #got < 100 then
            break
          end
        end
      end
    end
    return json.list(out)
  end,

  send = function(at, m)
    local _, main = split(at.chat)
    local thread = m.thread and m.thread ~= "" and m.thread or nil
    local b, to = body(at, m), thread or main
    local channel, message = split(m.to)
    if channel == to and message ~= "" then
      b.message_reference = { message_id = message, fail_if_not_exists = false }
    end
    local r, info = http.post(api .. "/channels/" .. to .. "/messages", { json = b, any = true })
    if info.status == 404 and not thread then
      fail { kind = "left", text = "the channel you connected it in is gone. Disconnect, and connect again in another" }
    end
    r = check(r, info)
    return to .. "/" .. r.id
  end,

  edit = function(at, id, m)
    local channel, message = split(id)
    local b = body(at, m)
    b.flags = nil
    ask("patch", "/channels/" .. channel .. "/messages/" .. message, b)
  end,

  -- A channel that only the user and the bot see.
  topic = function(at, name)
    local server = split(at.chat)
    local about = "What you write here goes to " .. name .. " in agentyard."
    for _, c in ipairs(ask("get", "/guilds/" .. server .. "/channels") or {}) do
      if c.type == 0 and c.topic == about then -- from before it was disconnected
        return c.id
      end
    end
    local see = string.format("%d", 1 << 10 | 1 << 11 | 1 << 16 | 1 << 38)
    local slug = name:lower():gsub("[^a-z0-9_-]+", "-"):sub(1, 90):match("^-*(.-)-*$")
    return ask("post", "/guilds/" .. server .. "/channels", {
      name = slug ~= "" and slug or "agent", type = 0, topic = about,
      permission_overwrites = {
        { id = server, type = 0, deny = "1024" },
        { id = at.user, type = 1, allow = see },
        { id = keep.get("me"), type = 1, allow = see },
      },
    }).id
  end,

  busy = function(at, thread)
    local _, main = split(at.chat)
    ask("post", "/channels/" .. (thread and thread ~= "" and thread or main) .. "/typing")
  end,

  pressed = function(at, press, text)
    if text and text ~= "" then -- that it arrived, it was told at once
      ask("post", "/webhooks/" .. keep.get("app") .. "/" .. url.escape(press), { content = clip(text, 1900), flags = 64, allowed_mentions = { parse = json.list {} } })
    end
  end,

  offer = function(at, o)
    local server = split(at.chat)
    local names = {}
    for i, a in ipairs(o.agents or {}) do
      names[i] = a.name
    end
    keep.set("agents", json.list(names))
    local all = { { name = "ask", description = "Write to an agent", options = {
      { type = 3, name = "agent", description = "Which one", autocomplete = true, required = true },
      { type = 3, name = "message", description = "What it should do", required = true },
    } } }
    for _, c in ipairs(o.commands or {}) do
      local desc = clip(c.about or "", 100)
      local x = { name = c.name, description = desc ~= "" and desc or c.name }
      if c.takes == "agent" then
        x.options = { { type = 3, name = "agent", description = "Which one. Leave it out in its own channel.", autocomplete = true } }
      elseif c.takes == "time" then
        x.options = { { type = 3, name = "time", description = "Such as 30m, 2h, 1d, or off" } }
      end
      all[#all + 1] = x
    end
    ask("put", "/applications/" .. keep.get("app") .. "/guilds/" .. server .. "/commands", all)
    -- A server has at most 250 roles, and a call here at most 60 requests.
    local roles, have, asked = all_roles(server), {}, 0
    for _, r in ipairs(roles) do
      have[r.name] = r
    end
    for _, n in ipairs(names) do
      if asked < 40 and #roles + asked < 200 and not (have[n] and have[n].mentionable) then
        keep.set("roles_at", 0) -- so that one who's tagged at once is looked up
        ask("post", "/guilds/" .. server .. "/roles", { name = n, permissions = "0", mentionable = true })
        have[n] = { name = n, mentionable = true }
        asked = asked + 1
      end
    end
    for _, n in ipairs(o.gone or {}) do
      local r = have[n]
      if r and asked < 50 and r.permissions == "0" and r.mentionable and not r.managed then
        ask("delete", "/guilds/" .. server .. "/roles/" .. r.id)
        asked = asked + 1
      end
    end
    if asked > 0 then
      all_roles(server)
    end
  end,

  marked = function(at, id)
    local channel, message = split(id)
    local m, now = ask("get", "/channels/" .. channel .. "/messages/" .. message)
    local t = now and time.parse(now) or time.unix()
    local ts = m.edited_timestamp and m.edited_timestamp ~= "" and m.edited_timestamp or m.timestamp
    return t - time.parse(ts)
  end,
}

-- ---- agent tools

local function snowflake(v, label)
  if not v:find("^%d+$") then
    error((label or "id") .. " is a Discord numeric id, such as 123456789012345678", 0)
  end
  return v
end

local channel_kinds = {
  [0] = "text",
  [2] = "voice",
  [4] = "category",
  [5] = "announcement",
  [10] = "announcement_thread",
  [11] = "public_thread",
  [12] = "private_thread",
  [13] = "stage",
  [15] = "forum",
}

local function channel_label(c)
  return c.name and c.name ~= "" and c.name or (c.id or "")
end

-- known_channel checks the channel's name before posting, replying, reacting
-- or deleting: the user sees it when they're asked.
local function known_channel(a)
  local c = http.get(api .. "/channels/" .. snowflake(a.channel, "channel"))
  local is = channel_label(c)
  if is ~= a.channel_name then
    error("that channel is named " .. json.encode(is) .. ", not " .. json.encode(a.channel_name) .. ": give it as it is", 0)
  end
  return c
end

local function author(u)
  if not u then
    return nil
  end
  if u.global_name and u.global_name ~= "" then
    return u.global_name .. " (@" .. (u.username or "") .. ")"
  end
  return u.username
end

local function show_message(m)
  local attached = {}
  for _, f in ipairs(m.attachments or {}) do
    if f.filename and f.filename ~= "" then
      attached[#attached + 1] = f.filename
    end
  end
  local text = m.content or ""
  if text == "" and m.embeds and #m.embeds > 0 then
    local parts = {}
    for _, e in ipairs(m.embeds) do
      if e.title and e.title ~= "" then
        parts[#parts + 1] = e.title
      end
      if e.description and e.description ~= "" then
        parts[#parts + 1] = e.description
      end
    end
    text = table.concat(parts, "\n")
  end
  return {
    id = m.id,
    by = author(m.author),
    at = m.timestamp,
    text = text,
    reply_to = m.message_reference and m.message_reference.message_id or nil,
    attached = #attached > 0 and attached or nil,
  }
end

local channel_in = { name = "channel", about = "Its id from channels" }
local channel_name_in = { name = "channel_name", about = "The channel's name from channels, exactly: the user sees it when they're asked" }

tool {
  name = "servers",
  access = "read",
  about = "List Discord servers the bot is in, with their ids",
  run = function()
    local found = http.get(api .. "/users/@me/guilds", { query = { limit = 200 } })
    local out = {}
    for _, g in ipairs(found or {}) do
      out[#out + 1] = { id = g.id, name = g.name, owner = g.owner or nil }
    end
    return json.list(out)
  end,
}

tool {
  name = "channels",
  access = "read",
  about = "List channels in a Discord server, with their ids and names",
  input = { { name = "server", about = "Its id, from servers" } },
  run = function(a)
    local found = http.get(api .. "/guilds/" .. snowflake(a.server, "server") .. "/channels")
    local out = {}
    for _, c in ipairs(found or {}) do
      out[#out + 1] = {
        id = c.id,
        name = channel_label(c),
        kind = channel_kinds[c.type] or tostring(c.type),
        topic = c.topic and c.topic ~= "" and c.topic or nil,
        parent = c.parent_id,
      }
    end
    return json.list(out)
  end,
}

tool {
  name = "messages",
  access = "read",
  about = "Read recent messages in a Discord channel, newest first",
  input = {
    channel_in,
    { name = "limit", type = "integer", about = "How many, up to 100. 20 if left out.", optional = true },
    { name = "before", about = "Message id to read older messages before", optional = true },
  },
  run = function(a)
    local q = { limit = math.min(math.max(a.limit or 20, 1), 100) }
    if a.before and a.before ~= "" then
      q.before = snowflake(a.before, "before")
    end
    local found = http.get(api .. "/channels/" .. snowflake(a.channel, "channel") .. "/messages", { query = q })
    local out = {}
    for _, m in ipairs(found or {}) do
      out[#out + 1] = show_message(m)
    end
    return json.list(out)
  end,
}

tool {
  name = "post",
  access = "write",
  about = "Post a message to a Discord channel. Everyone in the channel can see it.",
  input = {
    channel_in, channel_name_in,
    { name = "text", about = "Markdown or plain text, up to 2000 characters" },
  },
  run = function(a)
    if not a.text:find("%S") then
      error("text is empty", 0)
    end
    if utf8.len(a.text) and utf8.len(a.text) > 2000 then
      error("Discord messages are at most 2000 characters", 0)
    end
    known_channel(a)
    local m = http.post(api .. "/channels/" .. a.channel .. "/messages", { json = { content = a.text } })
    return { id = m.id, channel = m.channel_id }
  end,
}

tool {
  name = "reply",
  access = "write",
  about = "Reply to a message in a Discord channel",
  input = {
    channel_in, channel_name_in,
    { name = "message", about = "The message id to reply to, from messages" },
    { name = "text", about = "Markdown or plain text, up to 2000 characters" },
  },
  run = function(a)
    if not a.text:find("%S") then
      error("text is empty", 0)
    end
    if utf8.len(a.text) and utf8.len(a.text) > 2000 then
      error("Discord messages are at most 2000 characters", 0)
    end
    local mid = snowflake(a.message, "message")
    known_channel(a)
    local m = http.post(api .. "/channels/" .. a.channel .. "/messages", {
      json = { content = a.text, message_reference = { message_id = mid, fail_if_not_exists = true } },
    })
    return { id = m.id, channel = m.channel_id, reply_to = mid }
  end,
}

tool {
  name = "react",
  access = "write",
  about = "Add an emoji reaction to a Discord message",
  input = {
    channel_in, channel_name_in,
    { name = "message", about = "The message id, from messages" },
    { name = "emoji", about = "Unicode emoji such as 👍, or custom name:id" },
  },
  run = function(a)
    if not a.emoji:find("%S") then
      error("emoji is empty", 0)
    end
    local mid = snowflake(a.message, "message")
    known_channel(a)
    http.put(api .. "/channels/" .. a.channel .. "/messages/" .. mid .. "/reactions/" .. url.escape(a.emoji) .. "/@me")
    return { added = a.emoji }
  end,
}

tool {
  name = "delete_message",
  access = "write",
  about = "Delete a message in a Discord channel",
  input = {
    channel_in, channel_name_in,
    { name = "message", about = "The message id, from messages" },
    { name = "text", about = "The message's exact text now: the user sees it when they're asked" },
  },
  run = function(a)
    local mid = snowflake(a.message, "message")
    known_channel(a)
    local m = http.get(api .. "/channels/" .. a.channel .. "/messages/" .. mid)
    local is = m.content or ""
    if is ~= a.text then
      error("that message's text is " .. json.encode(is) .. ", not " .. json.encode(a.text) .. ": give it as it is", 0)
    end
    http.delete(api .. "/channels/" .. a.channel .. "/messages/" .. mid)
    return "Deleted message " .. mid
  end,
}
