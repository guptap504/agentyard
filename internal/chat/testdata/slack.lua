-- Slack's chat with agents. Its tools are in the plugin itself
-- (agentyard-plugins, slack/slack.lua).
--
-- The chat is the app's own direct messages with the user, with a thread for
-- each agent. Slack keeps / to itself in threads, so commands begin with !.

connector {
  api = 5,
  name = "slack",
  title = "Slack",
  hosts = { "slack.com", "*.slack.com" },
  sign_in = key {},
}

local web = "https://slack.com/api/"
local bad_key = { invalid_auth = true, not_authed = true, account_inactive = true, token_revoked = true, token_expired = true }

-- ask gives the answer, and Slack's own time. how is what http takes.
local function ask(method, how, quiet)
  how.any = true
  local r, info = http.post(web .. method, how)
  if info.status == 429 then
    fail { kind = "later", text = "Slack says it's too much at once", wait = tonumber(info.headers["retry-after"] or "1") }
  elseif type(r) ~= "table" then
    fail { text = "Slack answered in other words than its own" }
  elseif r.ok or quiet then
    return r, info.headers.date
  end
  local why = tostring(r.error)
  if bad_key[why] then
    fail { kind = "key", text = "Slack doesn't know " .. (how.second and "the app-level token" or "the bot's token") .. " any more. Sign out, and paste the ones your app's pages give you now." }
  elseif why == "missing_scope" then
    fail { text = "The Slack app may not do that yet: add the scope " .. tostring(r.needed) .. " to it, and install it again." }
  elseif why == "channel_not_found" or why == "messages_tab_disabled" or why == "is_archived" then
    fail { kind = "left", text = "Slack says " .. why .. ". In your app's App Home, turn on the Messages tab and let users write there" }
  elseif why == "thread_not_found" then
    fail { kind = "thread", text = "that thread is gone" }
  elseif why == "msg_too_long" or why == "invalid_blocks" or why == "no_text" or why == "cant_update_message" or why == "message_not_found" or why == "edit_window_closed" then
    fail { kind = "unfit", text = "Slack says: " .. why }
  end
  fail { text = "Slack says: " .. why }
end

local function plain(text)
  local me = keep.get("me")
  text = text:gsub("<@([UW][A-Z0-9]+)[^>]*>", function(id)
    return id == me and "" or nil
  end)
  text = text:gsub("<(https?://[^|>]+)|?[^>]*>", "%1"):gsub("<mailto:[^|>]+|([^>]+)>", "%1")
  return (text:gsub("&lt;", "<"):gsub("&gt;", ">"):gsub("&amp;", "&"):match("^%s*(.-)%s*$"))
end

local kinds = { file_share = true, thread_broadcast = true }

local function called(at, id)
  if at.user == "" then -- it's asked for once, as they pair
    local u = ask("users.info", { form = { user = id } }, true).user
    if u and u.name then
      return (u.real_name or u.name) .. " (@" .. u.name .. ")"
    end
  end
  return id
end

local function said(at, m, channel)
  if not m.user or m.bot_id or m.subtype and not kinds[m.subtype] then
    return nil
  end
  local s = { who = m.user, name = called(at, m.user), chat = channel, message = m.ts, at = m.ts, text = plain(m.text or ""), other = #(m.files or {}) > 0 }
  if m.thread_ts and m.thread_ts ~= m.ts then
    s.thread, s.to = m.thread_ts, m.thread_ts -- a reply there is one in the message's thread
  end
  return s
end

local function body(at, m)
  local b = { channel = at.chat, text = m.text }
  if #m.buttons > 0 then
    b.blocks = { { type = "section", text = { type = "mrkdwn", text = m.text } } }
    for i, r in ipairs(m.buttons) do
      local row = {}
      for j, x in ipairs(r) do
        row[j] = { type = "button", action_id = "b" .. i .. "_" .. j, value = x.press, text = { type = "plain_text", text = x.text:sub(1, 75) } }
      end
      b.blocks[#b.blocks + 1] = { type = "actions", elements = row }
    end
  end
  return b
end

chat {
  second = { title = "App-level token", about = "Starts with xapp-, from your app's Basic Information page" },

  open = function()
    local r = ask("auth.test", { json = {} })
    if not r.bot_id then
      fail { kind = "key", text = "To chat with agents, sign in with the app's bot token, which starts with xoxb-. This is a person's." }
    end
    keep.set("me", r.user_id)
    return {
      id = r.team_id .. "-" .. r.user_id,
      name = "@" .. r.user,
      link = r.url .. "team/" .. r.user_id,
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
    return ask("apps.connections.open", { second = true }).url
  end,

  receive = function(at, text)
    if text == "" then
      return
    end
    local e = json.decode(text)
    if e.envelope_id then
      socket.send(json.encode { envelope_id = e.envelope_id })
    end
    local p = e.payload or {}
    if e.type == "hello" then
      socket.ready()
    elseif e.type == "disconnect" and e.reason == "link_disabled" then
      fail { kind = "key", text = "Socket Mode is off for your Slack app. Turn it on, on the app's Socket Mode page." }
    elseif e.type == "disconnect" then
      fail { text = "Slack asks for a new connection" }
    elseif e.type == "events_api" and p.event and p.event.type == "message" and p.event.channel_type == "im" then
      local s = said(at, p.event, p.event.channel)
      if s then
        hear(s)
      end
    elseif e.type == "interactive" and p.type == "block_actions" and p.actions and p.actions[1] and p.channel then
      local m = p.message or {}
      hear { who = p.user.id, name = p.user.id, chat = p.channel.id, message = m.ts, press = p.trigger_id or "x", text = p.actions[1].value,
        thread = m.thread_ts ~= m.ts and m.thread_ts or nil }
    end
  end,

  start = function()
    return string.format("%d.000000", time.unix())
  end,

  -- What was written meanwhile, up to a day back.
  past = function(at, from)
    if at.chat == "" then
      return {}
    end
    local oldest = tonumber(from) < time.unix() - 86400 and string.format("%d.000000", time.unix() - 86400) or from
    local out = {}
    for _, m in ipairs(ask("conversations.history", { form = { channel = at.chat, oldest = oldest, limit = 200 } }).messages or {}) do
      out[#out + 1] = said(at, m, at.chat)
    end
    for i, t in ipairs(at.threads) do
      if i > 30 then
        break
      end
      for _, m in ipairs(ask("conversations.replies", { form = { channel = at.chat, ts = t, oldest = oldest, limit = 200 } }, true).messages or {}) do
        if m.ts ~= t then
          out[#out + 1] = said(at, m, at.chat)
        end
      end
    end
    return out
  end,

  send = function(at, m)
    local b = body(at, m)
    b.thread_ts, b.unfurl_links, b.unfurl_media = m.thread, false, false
    return ask("chat.postMessage", { json = b }).ts
  end,

  edit = function(at, id, m)
    local b = body(at, m)
    b.ts = id
    ask("chat.update", { json = b })
  end,

  topic = function(at, name)
    return ask("chat.postMessage", { json = { channel = at.chat, text = "*" .. name .. "*: write to it in this thread." } }).ts
  end,

  pressed = function(at, press, text)
    if text ~= "" then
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
    if not m then
      fail { text = "that message is gone" }
    end
    return time.parse(now) - tonumber(m.edited and m.edited.ts or m.ts)
  end,
}

tool { name = "me", about = "Who the bot is", access = "read", posts = true, run = function() return http.post(web .. "auth.test") end }
