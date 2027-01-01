-- Discord's chat with agents. Its tools are in the plugin itself
-- (agentyard-plugins, discord/discord.lua).
--
-- The chat is on a server of the user's own: a channel for each agent, that
-- only the two see, and a role for each, so that @web is suggested as they
-- type. It's known as server/channel, the one they paired in, and a message as
-- channel/message.

connector {
  api = 5,
  name = "discord",
  title = "Discord",
  hosts = { "discord.com", "*.discord.gg" },
  sign_in = key { header = "Authorization", prefix = "Bot " },
}

local rest = "https://discord.com/api/v10"
local intent_help = "In Discord's Developer Portal, open the bot, then Bot, and turn on Message Content Intent."
local bad_key = "Discord doesn't know the bot's token any more. Sign out, and paste the one its Bot page gives you now."

-- ask gives the answer, and Discord's own time.
local function ask(method, path, body)
  local r, info = http[method](rest .. path, { json = body, any = true })
  if info.status < 300 then
    return r, info.headers.date
  end
  local e = type(r) == "table" and r or {}
  local said = "Discord says: " .. tostring(e.message or info.status)
  if info.status == 401 then
    fail { kind = "key", text = bad_key }
  elseif info.status == 429 then
    fail { kind = "later", text = said, wait = (e.retry_after or 1) + 0.1 }
  elseif e.code == 10003 then
    fail { kind = "thread", text = "that channel is gone" }
  elseif e.code == 50013 or e.code == 50001 or e.code == 10004 then
    fail { text = "The bot may not do that on your server. Disconnect and connect again, and leave all it asks for turned on." }
  elseif info.status == 400 then
    fail { kind = "unfit", text = said }
  end
  fail { text = said }
end

local function split(s)
  return (s or ""):match("^([^/]*)/?(.*)$")
end

-- flake is the least id of something made then: ids count up with time.
local function flake(seconds)
  return (seconds - 1420070400) * 1000 << 22
end

local function called(u)
  if u.global_name and u.global_name ~= "" and u.global_name ~= u.username then
    return u.global_name .. " (@" .. u.username .. ")"
  end
  return "@" .. u.username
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
  for _, r in ipairs(all) do
    names[r.id] = r.name
  end
  keep.set("roles", names)
  keep.set("roles_at", time.unix())
  return all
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
    given[o.name] = tostring(o.value)
    if o.focused then
      given.typed = tostring(o.value):lower()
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
    s.text = "/" .. d.name .. " " .. (given.agent or given.time or "")
    if d.name == "ask" then
      s.text = "@" .. given.agent .. " " .. given.message
    end
    -- What they said shows in the answer: the command itself doesn't stay.
    local r = answer(x, { type = 4, data = { content = ("**" .. called(u) .. ":** " .. s.text):sub(1, 1900), flags = 4, allowed_mentions = { parse = json.list {} } } })
    local m = type(r) == "table" and r.resource and r.resource.message
    s.message = x.channel_id .. "/" .. (m and m.id or x.id)
    hear(s)
  end
end

local function body(at, m)
  local b = { content = m.text, flags = m.quiet and 4100 or 4, allowed_mentions = { parse = json.list {} } } -- no previews: Discord would open what an agent wrote
  if m.calls and at.user ~= "" then
    b.content = "<@" .. at.user .. "> " .. b.content
    b.allowed_mentions.users = { at.user }
  end
  local rows = {}
  for i, r in ipairs(m.buttons) do
    local row = {}
    for j, x in ipairs(r) do
      row[j] = { type = 2, style = 2, label = x.text, custom_id = x.press }
    end
    rows[i] = { type = 1, components = row }
  end
  b.components = json.list(rows)
  return b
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
    return ask("get", "/gateway/bot").url .. "/?v=10&encoding=json"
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
    if e.op == 10 then
      keep.set("heard", true)
      socket.every(e.d.heartbeat_interval / 1000)
      socket.send(json.encode { op = 2, d = {
        token = "{key}", intents = 1 | 1 << 9 | 1 << 15,
        properties = { os = "agentyard", browser = "agentyard", device = "agentyard" },
      } }, true)
    elseif e.op == 11 then
      keep.set("heard", true)
    elseif e.op == 1 then
      socket.send(json.encode { op = 1, d = keep.get("seq") })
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
    socket.send(json.encode { op = 1, d = keep.get("seq") })
  end,

  start = function()
    return string.format("%d", flake(time.unix()))
  end,

  -- What was written meanwhile, up to a day back.
  past = function(at, from)
    local server, main = split(at.chat)
    if server == "" then
      return {}
    end
    local first = math.max(tonumber(from), flake(time.unix() - 86400))
    local mine, out = { [main] = true }, {}
    for _, t in ipairs(at.threads) do
      mine[t] = true
    end
    local all = ask("get", "/guilds/" .. server .. "/channels")
    for _, c in ipairs(ask("get", "/guilds/" .. server .. "/threads/active").threads or {}) do
      all[#all + 1] = c
    end
    for _, c in ipairs(all) do
      if (mine[c.id] or mine[c.parent_id or ""]) and (tonumber(c.last_message_id or "0") or 0) > first then
        local after = first
        for _ = 1, 3 do
          local got = ask("get", string.format("/channels/%s/messages?limit=100&after=%d", c.id, after))
          for _, m in ipairs(got) do
            after = math.max(after, tonumber(m.id))
            out[#out + 1] = said(at, m, server, c.id)
          end
          if #got < 100 then
            break
          end
        end
      end
    end
    return out
  end,

  send = function(at, m)
    local _, main = split(at.chat)
    local b, to = body(at, m), m.thread or main
    local channel, message = split(m.to)
    if channel == to and message ~= "" then
      b.message_reference = { message_id = message, fail_if_not_exists = false }
    end
    local r, info = http.post(rest .. "/channels/" .. to .. "/messages", { json = b, any = true })
    if info.status == 404 and not m.thread then
      fail { kind = "left", text = "the channel you connected it in is gone. Disconnect, and connect again in another" }
    elseif info.status >= 300 then
      r = ask("post", "/channels/" .. to .. "/messages", b)
    end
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
    for _, c in ipairs(ask("get", "/guilds/" .. server .. "/channels")) do
      if c.type == 0 and c.topic == about then -- from before it was disconnected
        return c.id
      end
    end
    local see = string.format("%d", 1 << 10 | 1 << 11 | 1 << 16 | 1 << 38)
    local called = name:lower():gsub("[^a-z0-9_-]+", "-"):sub(1, 90):match("^-*(.-)-*$")
    return ask("post", "/guilds/" .. server .. "/channels", {
      name = called ~= "" and called or "agent", type = 0, topic = about,
      permission_overwrites = {
        { id = server, type = 0, deny = "1024" },
        { id = at.user, type = 1, allow = see },
        { id = keep.get("me"), type = 1, allow = see },
      },
    }).id
  end,

  busy = function(at, thread)
    local _, main = split(at.chat)
    ask("post", "/channels/" .. (thread ~= "" and thread or main) .. "/typing")
  end,

  pressed = function(at, press, text)
    if text ~= "" then -- that it arrived, it was told at once
      ask("post", "/webhooks/" .. keep.get("app") .. "/" .. url.escape(press), { content = text:sub(1, 1900), flags = 64, allowed_mentions = { parse = json.list {} } })
    end
  end,

  offer = function(at, o)
    local server = split(at.chat)
    local names = {}
    for i, a in ipairs(o.agents) do
      names[i] = a.name
    end
    keep.set("agents", names)
    local all = { { name = "ask", description = "Write to an agent", options = {
      { type = 3, name = "agent", description = "Which one", autocomplete = true, required = true },
      { type = 3, name = "message", description = "What it should do", required = true },
    } } }
    for _, c in ipairs(o.commands) do
      local x = { name = c.name, description = c.about:sub(1, 100) }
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
        ask("post", "/guilds/" .. server .. "/roles", { name = n, permissions = "0", mentionable = true })
        asked = asked + 1
      end
    end
    for _, n in ipairs(o.gone) do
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
    return time.parse(now) - time.parse(m.edited_timestamp or m.timestamp)
  end,
}

tool { name = "servers", about = "The servers the bot is in", access = "read", run = function() return http.get(rest .. "/users/@me/guilds") end }
