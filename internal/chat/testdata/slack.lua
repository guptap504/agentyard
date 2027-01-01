-- Slack: channels, messages, threads, search, and chatting with agents.
--
-- The chat is the app's own direct messages with the user, with a thread for
-- each agent. Slack keeps / to itself in threads, so commands begin with !.

connector {
  api = 5,
  name = "slack",
  title = "Slack",
  about = "Channels, messages, threads, search, and chatting with agents in Slack",
  hosts = { "slack.com", "*.slack.com" },
  sign_in = key {},
  setup = [[
1. Open [Create a Slack app](https://api.slack.com/apps?new_app=1&manifest_json=%7B%22display_information%22%3A%7B%22name%22%3A%22agentyard%22%7D%2C%22features%22%3A%7B%22app_home%22%3A%7B%22home_tab_enabled%22%3Afalse%2C%22messages_tab_enabled%22%3Atrue%2C%22messages_tab_read_only_enabled%22%3Afalse%7D%2C%22bot_user%22%3A%7B%22display_name%22%3A%22agentyard%22%2C%22always_online%22%3Atrue%7D%7D%2C%22oauth_config%22%3A%7B%22scopes%22%3A%7B%22bot%22%3A%5B%22channels%3Ahistory%22%2C%22channels%3Aread%22%2C%22chat%3Awrite%22%2C%22groups%3Ahistory%22%2C%22groups%3Aread%22%2C%22im%3Ahistory%22%2C%22im%3Aread%22%2C%22mpim%3Ahistory%22%2C%22mpim%3Aread%22%2C%22reactions%3Awrite%22%2C%22users%3Aread%22%5D%7D%7D%2C%22settings%22%3A%7B%22event_subscriptions%22%3A%7B%22bot_events%22%3A%5B%22message.im%22%5D%7D%2C%22interactivity%22%3A%7B%22is_enabled%22%3Atrue%7D%2C%22org_deploy_enabled%22%3Afalse%2C%22socket_mode_enabled%22%3Atrue%2C%22token_rotation_enabled%22%3Afalse%7D%7D), pick your workspace, and choose **Create**. Everything the bot needs is already filled in.
2. Open **OAuth & Permissions**, choose **Install to Workspace**, allow it, and copy the **Bot User OAuth Token** (`xoxb-…`). Paste it below.
3. For **Chat with your agents**, open **Basic Information › App-Level Tokens**, choose **Generate Token and Scopes**, add the `connections:write` scope, and copy the token (`xapp-…`). Paste it as the **App-level token** below.

To use channel tools in a channel, invite the bot to it (`/invite @agentyard`). Chatting with agents requires a Bot token (`xoxb-…`); `search` requires a User token (`xoxp-…` with `search:read`). You can remove the app or revoke its tokens any time in [Your Apps on Slack](https://api.slack.com/apps).
]],
}

local api = "https://slack.com/api/"

-- ---- chat helpers

local bad_key = { invalid_auth = true, not_authed = true, account_inactive = true, token_revoked = true, token_expired = true }

-- ask calls a Slack Web API method for chat { … }, returning the decoded
-- response and Slack's Date header.
local function ask(method, how, quiet)
  local opts = { any = true }
  if how then
    for k, v in pairs(how) do
      opts[k] = v
    end
  end
  local r, info = http.post(api .. method, opts)
  if info.status == 429 then
    fail { kind = "later", text = "Slack says it's too much at once", wait = tonumber(info.headers["retry-after"]) or 1 }
  elseif type(r) ~= "table" then
    fail { text = "Slack answered in other words than its own" }
  elseif r.ok or quiet then
    return r, info.headers.date
  end
  local why = tostring(r.error)
  if bad_key[why] then
    fail { kind = "key", text = "Slack doesn't know " .. (opts.second and "the app-level token" or "the bot's token") .. " any more. Sign out, and paste the ones your app's pages give you now." }
  elseif why == "not_allowed_token_type" then
    if opts.second then
      fail { kind = "key", text = "The app-level token must start with xapp- (from Basic Information › App-Level Tokens, with connections:write)." }
    end
    fail { kind = "key", text = "To chat with agents, sign in with the app's bot token, which starts with xoxb-." }
  elseif why == "missing_scope" then
    local need = r.needed and ("add the scope " .. tostring(r.needed) .. " to it") or "check its scopes"
    fail { text = "The Slack app may not do that yet: " .. need .. ", and install it again." }
  elseif why == "channel_not_found" or why == "messages_tab_disabled" or why == "is_archived" then
    fail { kind = "left", text = "Slack says " .. why .. ". In your app's App Home, turn on the Messages tab and let users write there." }
  elseif why == "thread_not_found" then
    fail { kind = "thread", text = "that thread is gone" }
  elseif why == "msg_too_long" or why == "invalid_blocks" or why == "no_text" or why == "cant_update_message" or why == "message_not_found" or why == "edit_window_closed" then
    fail { kind = "unfit", text = "Slack says: " .. why }
  end
  fail { text = "Slack says: " .. why }
end

local function clip_chars(s, n)
  local ok, i = pcall(utf8.offset, s, n + 1)
  if ok then
    return i and s:sub(1, i - 1) or s
  end
  return s:sub(1, n)
end

local function plain(text)
  local me = keep.get("me")
  text = text:gsub("<@([UW][A-Z0-9]+)[^>]*>", function(id)
    return id == me and "" or nil
  end)
  text = text:gsub("<(https?://[^|>]+)|?[^>]*>", "%1"):gsub("<mailto:([^|>]+)|?[^>]*>", "%1")
  return (text:gsub("&lt;", "<"):gsub("&gt;", ">"):gsub("&amp;", "&"):match("^%s*(.-)%s*$"))
end

local kinds = { file_share = true, thread_broadcast = true }

local function called(at, id)
  if at.user == "" then -- it's asked for once, as they pair
    local u = ask("users.info", { form = { user = id } }, true).user
    if u and u.name then
      local label = (u.real_name and u.real_name ~= "") and u.real_name or u.name
      return label .. " (@" .. u.name .. ")"
    end
  end
  return id
end

local function said(at, m, channel)
  local me = keep.get("me")
  if not m.user or m.user == "" or m.bot_id or m.bot_profile or (me and m.user == me) or (m.subtype and not kinds[m.subtype]) then
    return nil
  end
  local s = { who = m.user, name = called(at, m.user), chat = channel, message = m.ts, at = m.ts, text = plain(m.text or ""), other = #(m.files or {}) > 0 }
  if m.thread_ts and m.thread_ts ~= m.ts then
    s.thread, s.to = m.thread_ts, m.thread_ts -- a reply there is one in the message's thread
  end
  return s
end

local function body(at, m)
  local text = m.text or ""
  local b = { channel = at.chat, text = text }
  if m.buttons and #m.buttons > 0 then
    local blocks = { { type = "section", text = { type = "mrkdwn", text = text ~= "" and text or " " } } }
    for i, r in ipairs(m.buttons) do
      local row = {}
      for j, x in ipairs(r) do
        row[j] = { type = "button", action_id = "b" .. i .. "_" .. j, value = x.press, text = { type = "plain_text", text = clip_chars(x.text, 75) } }
      end
      if #row > 0 then
        blocks[#blocks + 1] = { type = "actions", elements = row }
      end
    end
    b.blocks = blocks
  end
  return b
end

chat {
  second = { title = "App-level token", about = "Starts with xapp-, from your app's Basic Information page" },

  open = function()
    local r = ask("auth.test", { json = {} })
    if not r.bot_id or r.bot_id == "" then
      fail { kind = "key", text = "To chat with agents, sign in with the app's bot token, which starts with xoxb-. This is a person's." }
    end
    keep.set("me", r.user_id)
    local base = (r.url or ""):gsub("/?$", "/")
    return {
      id = r.team_id .. "-" .. r.user_id,
      name = "@" .. r.user,
      link = base .. "team/" .. r.user_id,
      how = "Open your app in Slack, under Apps, and write this in its Messages tab",
      topics = true,
      slash = "!",
      text = 2900,
      wide = 5,
      looks = true, -- a message goes to one of the app's connections, which may be a dead one
      style = { html = true, bold = { "*", "*" } },
    }
  end,

  connect = function()
    local u = ask("apps.connections.open", { second = true }).url
    if not u or u == "" then
      fail { text = "Slack gave no Socket Mode address" }
    end
    return u
  end,

  receive = function(at, text)
    if text == "" then
      return
    end
    local ok, e = pcall(json.decode, text)
    if not ok or type(e) ~= "table" then
      return
    end
    if e.envelope_id then
      socket.send(json.encode { envelope_id = e.envelope_id })
    end
    local p = type(e.payload) == "table" and e.payload or {}
    if e.type == "hello" then
      socket.ready()
    elseif e.type == "disconnect" and e.reason == "link_disabled" then
      fail { kind = "key", text = "Socket Mode is off for your Slack app. Turn it on, on the app's Socket Mode page." }
    elseif e.type == "disconnect" then
      fail { text = "Slack asks for a new connection" }
    elseif e.type == "events_api" and type(p.event) == "table" and p.event.type == "message" and p.event.channel_type == "im" then
      local s = said(at, p.event, p.event.channel)
      if s then
        hear(s)
      end
    elseif e.type == "interactive" and p.type == "block_actions" and type(p.actions) == "table" and type(p.actions[1]) == "table"
        and p.actions[1].value ~= nil and type(p.user) == "table" and p.user.id and type(p.channel) == "table" and p.channel.id then
      local m = type(p.message) == "table" and p.message or {}
      hear {
        who = p.user.id,
        name = p.user.id,
        chat = p.channel.id,
        message = m.ts,
        press = p.trigger_id or "x",
        text = p.actions[1].value,
        thread = m.thread_ts and m.thread_ts ~= m.ts and m.thread_ts or nil,
      }
    end
  end,

  start = function()
    return string.format("%d.000000", time.unix())
  end,

  -- What was written meanwhile, up to a day back.
  past = function(at, from)
    if at.chat == "" then
      return json.list {}
    end
    local floor = time.unix() - 86400
    local n = tonumber(from)
    local oldest = (not n or n < floor) and string.format("%d.000000", floor) or from
    local out = {}
    for _, m in ipairs(ask("conversations.history", { form = { channel = at.chat, oldest = oldest, limit = 200 } }).messages or {}) do
      out[#out + 1] = said(at, m, at.chat)
    end
    for i, t in ipairs(at.threads or {}) do
      if i > 30 then
        break
      end
      for _, m in ipairs(ask("conversations.replies", { form = { channel = at.chat, ts = t, oldest = oldest, limit = 200 } }, true).messages or {}) do
        if m.ts ~= t then
          out[#out + 1] = said(at, m, at.chat)
        end
      end
    end
    return json.list(out)
  end,

  send = function(at, m)
    local b = body(at, m)
    if m.thread and m.thread ~= "" then
      b.thread_ts = m.thread
    end
    b.unfurl_links, b.unfurl_media = false, false
    return ask("chat.postMessage", { json = b }).ts
  end,

  edit = function(at, id, m)
    local b = body(at, m)
    b.ts = id
    if not b.blocks then
      b.blocks = json.list {}
    end
    ask("chat.update", { json = b })
  end,

  topic = function(at, name)
    return ask("chat.postMessage", {
      json = {
        channel = at.chat,
        text = "*" .. name .. "*: write to it in this thread.",
        unfurl_links = false,
        unfurl_media = false,
      },
    }).ts
  end,

  pressed = function(at, press, text)
    if text and text ~= "" and at.chat ~= "" and at.user ~= "" then
      ask("chat.postEphemeral", { json = { channel = at.chat, user = at.user, text = text } })
    end
  end,

  -- Slack shows no "is typing" of a bot, so a message that arrived is marked.
  got = function(at, id)
    ask("reactions.add", { json = { channel = at.chat, timestamp = id, name = "eyes" } }, true)
  end,

  marked = function(at, id)
    local r, now = ask("conversations.history", { form = { channel = at.chat, latest = id, oldest = id, inclusive = "true", limit = 1 } })
    local m = (r.messages or {})[1]
    if not m or m.ts ~= id then
      fail { text = "that message is gone" }
    end
    local ts = tonumber(m.edited and m.edited.ts or m.ts)
    if not ts then
      fail { text = "that message has no timestamp" }
    end
    local clock = now and time.parse(now) or time.unix()
    return clock - ts
  end,
}

-- ---- tool helpers

local function check_ok(r)
  if type(r) ~= "table" or not r.ok then
    local why = type(r) == "table" and (r.error or r.warning) or "unexpected response"
    if why == "not_allowed_token_type" then
      error("Slack requires a User token (xoxp-) for this action, not a Bot token (xoxb-)", 0)
    end
    error("Slack answered: " .. tostring(why), 0)
  end
  return r
end

local function slack_get(method, query)
  return check_ok(http.get(api .. method, { query = query }))
end

local function slack_post(method, body)
  return check_ok(http.post(api .. method, { json = body }))
end

local function check_channel(id)
  if not id:find("^[CGD][A-Z0-9]+$") then
    error("channel is a Slack channel id, such as C01234567", 0)
  end
  return id
end

local function check_ts(ts)
  if not ts:find("^%d+%.%d+$") then
    error("ts is a Slack message timestamp, such as 1700000000.000100", 0)
  end
  return ts
end

local function channel_label(c)
  if c.name and c.name ~= "" then
    return c.name
  end
  if c.is_im and c.user then
    return "dm:" .. c.user
  end
  return c.id or ""
end

-- known_channel checks the channel's name before posting or reacting: the user
-- sees it when they're asked.
local function known_channel(a)
  local r = slack_get("conversations.info", { channel = check_channel(a.channel) })
  local c = r.channel or {}
  local is = channel_label(c)
  if is ~= a.channel_name then
    error("that channel is named " .. json.encode(is) .. ", not " .. json.encode(a.channel_name) .. ": give it as it is", 0)
  end
  return c
end

-- resolve_users maps user ids to display names, capped per call so we stay well
-- within request limits.
local function make_namer()
  local cache, lookups = {}, 0
  return function(uid)
    if not uid or uid == "" then
      return nil
    end
    if cache[uid] ~= nil then
      return cache[uid]
    end
    if lookups >= 15 then
      return uid
    end
    lookups = lookups + 1
    local ok, r = pcall(slack_get, "users.info", { user = uid })
    local name = uid
    if ok and r.user then
      local p = r.user.profile or {}
      name = (p.display_name and p.display_name ~= "" and p.display_name)
          or (p.real_name and p.real_name ~= "" and p.real_name)
          or r.user.name or uid
    end
    cache[uid] = name
    return name
  end
end

local function show_message(m, namer)
  local files = {}
  for _, f in ipairs(m.files or {}) do
    if f.name and f.name ~= "" then
      files[#files + 1] = f.name
    end
  end
  return {
    ts = m.ts,
    by = m.user and namer(m.user) or m.username or m.bot_id,
    text = m.text or "",
    replies = m.reply_count and m.reply_count > 0 and m.reply_count or nil,
    thread = m.thread_ts and m.thread_ts ~= m.ts and m.thread_ts or nil,
    files = #files > 0 and files or nil,
  }
end

local channel_in = { name = "channel", about = "Its id from channels, such as C01234567" }
local channel_name_in = { name = "channel_name", about = "The channel's name from channels, exactly: the user sees it when they're asked" }

tool {
  name = "channels",
  access = "read",
  about = "List Slack channels or direct messages, with their ids and names",
  input = {
    { name = "types", about = "Comma-separated: public_channel, private_channel, mpim, im. public_channel,private_channel if left out.", optional = true },
    { name = "limit", type = "integer", about = "How many, up to 200. 50 if left out.", optional = true },
  },
  run = function(a)
    local limit = math.min(math.max(a.limit or 50, 1), 200)
    local r = slack_get("conversations.list", {
      types = a.types or "public_channel,private_channel",
      exclude_archived = "true",
      limit = limit,
    })
    local out = {}
    for _, c in ipairs(r.channels or {}) do
      out[#out + 1] = {
        id = c.id,
        name = channel_label(c),
        private = c.is_private or nil,
        dm = c.is_im or c.is_mpim or nil,
        member = c.is_member,
        members = c.num_members,
        topic = c.topic and c.topic.value ~= "" and c.topic.value or nil,
        purpose = c.purpose and c.purpose.value ~= "" and c.purpose.value or nil,
      }
    end
    local more = r.response_metadata and r.response_metadata.next_cursor and r.response_metadata.next_cursor ~= "" or false
    return { channels = json.list(out), more = more }
  end,
}

tool {
  name = "messages",
  access = "read",
  about = "Read recent messages in a channel, newest first. Use thread to read a message's replies.",
  input = {
    channel_in,
    { name = "limit", type = "integer", about = "How many, up to 100. 20 if left out.", optional = true },
  },
  run = function(a)
    local limit = math.min(math.max(a.limit or 20, 1), 100)
    local r = slack_get("conversations.history", { channel = check_channel(a.channel), limit = limit })
    local namer, out = make_namer(), {}
    for _, m in ipairs(r.messages or {}) do
      out[#out + 1] = show_message(m, namer)
    end
    return { messages = json.list(out), more = r.has_more == true }
  end,
}

tool {
  name = "thread",
  access = "read",
  about = "Read a message and all replies in its thread",
  input = {
    channel_in,
    { name = "ts", about = "The parent message's ts, from messages" },
    { name = "limit", type = "integer", about = "How many, up to 100. 50 if left out.", optional = true },
  },
  run = function(a)
    local limit = math.min(math.max(a.limit or 50, 1), 100)
    local r = slack_get("conversations.replies", {
      channel = check_channel(a.channel),
      ts = check_ts(a.ts),
      limit = limit,
    })
    local namer, out = make_namer(), {}
    for _, m in ipairs(r.messages or {}) do
      out[#out + 1] = show_message(m, namer)
    end
    return { messages = json.list(out), more = r.has_more == true }
  end,
}

tool {
  name = "search",
  access = "read",
  about = "Search Slack messages, such as: in:#general invoice from:@ann. Requires a User token (xoxp-) with search:read.",
  input = {
    { name = "query" },
    { name = "limit", type = "integer", about = "How many, up to 50. 20 if left out.", optional = true },
  },
  run = function(a)
    local limit = math.min(math.max(a.limit or 20, 1), 50)
    local r = slack_get("search.messages", { query = a.query, count = limit, sort = "timestamp", sort_dir = "desc" })
    local msgs = r.messages or {}
    local out = {}
    for _, m in ipairs(msgs.matches or {}) do
      out[#out + 1] = {
        channel_id = m.channel and m.channel.id or nil,
        channel = m.channel and m.channel.name or nil,
        ts = m.ts,
        by = m.username,
        text = m.text,
        url = m.permalink,
      }
    end
    return { total = msgs.total or #out, matches = json.list(out) }
  end,
}

tool {
  name = "post",
  access = "write",
  about = "Post a message to a Slack channel. Everyone in the channel can see it.",
  input = {
    channel_in, channel_name_in,
    { name = "text", about = "Slack mrkdwn or plain text" },
  },
  run = function(a)
    if not a.text:find("%S") then
      error("text is empty", 0)
    end
    known_channel(a)
    local r = slack_post("chat.postMessage", { channel = a.channel, text = a.text })
    return { ts = r.ts, channel = r.channel }
  end,
}

tool {
  name = "reply",
  access = "write",
  about = "Reply in a Slack thread",
  input = {
    channel_in, channel_name_in,
    { name = "ts", about = "The parent message's ts, from messages" },
    { name = "text", about = "Slack mrkdwn or plain text" },
    { name = "broadcast", type = "boolean", about = "Also show the reply in the channel", optional = true },
  },
  run = function(a)
    if not a.text:find("%S") then
      error("text is empty", 0)
    end
    known_channel(a)
    local r = slack_post("chat.postMessage", {
      channel = a.channel,
      thread_ts = check_ts(a.ts),
      text = a.text,
      reply_broadcast = a.broadcast or nil,
    })
    return { ts = r.ts, channel = r.channel, thread = a.ts }
  end,
}

tool {
  name = "react",
  access = "write",
  about = "Add an emoji reaction to a Slack message",
  input = {
    channel_in, channel_name_in,
    { name = "ts", about = "The message's ts, from messages" },
    { name = "emoji", about = "Emoji name without colons, such as thumbsup" },
  },
  run = function(a)
    local emoji = a.emoji:gsub("^:+", ""):gsub(":+$", "")
    if emoji == "" then
      error("emoji is empty", 0)
    end
    known_channel(a)
    slack_post("reactions.add", { channel = a.channel, timestamp = check_ts(a.ts), name = emoji })
    return { added = emoji }
  end,
}
