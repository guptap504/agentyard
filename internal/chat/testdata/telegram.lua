-- Telegram: send, reply, edit and delete messages, send photos, and look up bot and chat info.

connector {
  api = 5,
  name = "telegram",
  title = "Telegram",
  about = "Bots and chats in Telegram: send, reply, edit and delete messages, send photos, look up bot and chat info",
  hosts = { "api.telegram.org" },
  sign_in = key { path = "/bot{key}" },
  setup = [[
1. Open [@BotFather](https://t.me/BotFather) in Telegram and send `/newbot`.
2. Choose a display name and a username ending in `bot`. BotFather gives you an HTTP API token (looks like `123456:ABC-DEF…`).
3. Paste the token below.
4. For the bot to message you, open your new bot in Telegram and tap **Start**. To post to a group or channel, add the bot to it (as an admin for channels).

This connector's tools only send messages and look up chat info—they do not read chat history or poll updates. Use a numeric chat id (such as `123456789` or `-1001234567890`) or a public `@channelusername`.

The same bot can also be used to write to your agents from Telegram: once the key is saved, set it up in agentyard under **Chat with your agents**. For a topic per agent, press **Open** in [@BotFather](https://t.me/BotFather), choose the bot, then **Bot Settings**, and under **Threads Settings** turn on **Threaded Mode** and **Disallow users to create new threads**. Each computer needs a bot of its own.

To restrict which Telegram profiles, groups or channels tools may access, open **Edit** and add their ids or `@usernames` to `allowed_chats` at the top of the script (when empty, any chat is allowed).

You can revoke or regenerate the token any time with `/revoke` in [@BotFather](https://t.me/BotFather).
]],
}

-- Optional whitelist of allowed Telegram profile / chat ids or @usernames,
-- such as { "123456789", "-1001234567890", "@mychannel" }.
-- When empty, any chat is allowed.
local allowed_chats = {}

local api = "https://api.telegram.org"

-- Chat with agents (api = 5). Does not use allowed_chats: agentyard enforces who may chat.
local threads_help = "open @BotFather in Telegram, choose the bot, then Bot Settings, and turn on "

local function num(v)
  return math.tointeger(tonumber(v))
end

local function id(n)
  return n and string.format("%d", n) or nil
end

local function clip(s, n)
  s = s or ""
  if #s <= n then
    return s
  end
  if utf8.len(s) then
    local at = utf8.offset(s, n + 1)
    return at and s:sub(1, at - 1) or s
  end
  return s:sub(1, n)
end

local function called(u)
  local n = ((u.first_name or "") .. " " .. (u.last_name or "")):match("^%s*(.-)%s*$")
  if type(u.username) == "string" and u.username ~= "" then
    n = (n .. " (@" .. u.username .. ")"):match("^%s*(.-)$")
  end
  return n
end

local function ask(method, body)
  local r, meta = http.post(api .. "/" .. method, { json = body or {}, any = true })
  if type(r) ~= "table" then
    fail { text = "Telegram answered in other words than its own" }
  end
  if r.ok then
    return r.result
  end
  local code = r.error_code or (type(meta) == "table" and meta.status) or 0
  local said = tostring(r.description or "no")
  local low = said:lower()
  if code == 403 then
    fail { kind = "left", text = "you stopped it in Telegram. Open it there and press Start again" }
  elseif code == 401 or code == 404 then
    fail { kind = "key", text = "Telegram doesn't know the bot's key any more. Sign out, and paste the one BotFather gives you now." }
  elseif code == 429 then
    local wait = type(r.parameters) == "table" and r.parameters.retry_after or nil
    if wait == nil then
      wait = 1
    end
    fail { kind = "later", text = "Telegram says: " .. said, wait = wait }
  elseif code == 409 and low:find("webhook", 1, true) then
    fail { text = "Another program gets this bot's messages (by a webhook). Make a bot of its own for agentyard." }
  elseif code == 409 then
    fail { kind = "taken", text = "Another program or computer listens to this bot too. Each needs a bot of its own." }
  elseif code == 400 and (low:find("thread not found", 1, true) or low:find("topic_", 1, true) or low:find("topic not found", 1, true)) then
    fail { kind = "thread", text = "that topic is gone" }
  elseif code == 400 and low:find("not modified", 1, true) then
    return nil
  elseif code == 400 and body and body.parse_mode and low:find("parse", 1, true) then
    return nil, "style"
  elseif code == 400 then
    fail { kind = "unfit", text = "Telegram says: " .. said }
  end
  fail { text = "Telegram says: " .. said }
end

local function body(at, m, styled, is_edit)
  local b = {
    chat_id = num(at.chat),
    text = styled and (m.text or m.plain) or (m.plain or m.text),
    parse_mode = styled and "HTML" or nil,
    link_preview_options = { is_disabled = true }, -- a preview has Telegram open what an agent wrote
  }
  if not is_edit and m.answer and m.answer ~= "" then
    b.reply_markup = { force_reply = true, input_field_placeholder = clip("To " .. m.answer, 60) }
  else
    local rows = {}
    for i, r in ipairs(m.buttons or {}) do
      rows[i] = {}
      for j, x in ipairs(r or {}) do
        rows[i][j] = { text = x.text, callback_data = x.press }
      end
    end
    b.reply_markup = { inline_keyboard = json.list(rows) }
  end
  return b
end

-- write sends it as it should look, or if Telegram can't read that, as it is.
local function write(method, at, m, more, is_edit)
  for _, styled in ipairs { true, false } do
    local b = body(at, m, styled, is_edit)
    for k, v in pairs(more or {}) do
      b[k] = v
    end
    local r, why = ask(method, b)
    if why ~= "style" then
      return r
    end
  end
  fail { kind = "unfit", text = "Telegram can't read that message" }
end

chat {
  open = function()
    local u = ask("getMe")
    if type(u) ~= "table" then
      fail { text = "Telegram answered in other words than its own" }
    end
    local note
    if not u.has_topics_enabled then
      note = "Topics are off for this bot, so all is in one chat. To turn them on, " .. threads_help .. "Threaded Mode and Disallow users to create new threads."
    elseif u.allows_users_to_create_topics then
      note = "Each message you write outside an agent's topic begins a new one. To keep those in one place, " .. threads_help .. "Disallow users to create new threads."
    end
    local has_user = type(u.username) == "string" and u.username ~= ""
    return {
      id = id(u.id),
      name = has_user and ("@" .. u.username) or called(u),
      link = has_user and ("https://t.me/" .. u.username .. "?start={code}") or nil,
      topics = u.has_topics_enabled == true,
      note = note,
      toasts = true,
      text = 3600,
      style = { html = true, bold = { "<b>", "</b>" }, code = { "<code>", "</code>" }, pre = { "<pre>", "</pre>" } },
    }
  end,

  poll = function(at, from, wait)
    local next_one = num(from) or 0
    local got = ask("getUpdates", { offset = next_one, timeout = wait, allowed_updates = { "message", "callback_query" } })
    local out = {}
    if type(got) == "table" then
      for _, u in ipairs(got) do
        if type(u.update_id) == "number" then
          next_one = math.max(next_one, u.update_id + 1)
        end
        local m, who, s = u.message, nil, {}
        if u.callback_query and u.callback_query.message then
          m, who = u.callback_query.message, u.callback_query.from
          s.press, s.text = u.callback_query.id, u.callback_query.data or ""
        elseif m and m.from and not (m.forum_topic_created or m.forum_topic_edited or m.forum_topic_closed or m.forum_topic_reopened or m.general_forum_topic_hidden or m.general_forum_topic_unhidden or m.pinned_message) then
          who = m.from
          s.text, s.other = m.text or m.caption or "", (m.text or "") == ""
          -- The first message of a topic is what every other there replies to.
          local r = m.reply_to_message
          if r and not r.forum_topic_created then
            s.to = id(r.message_id)
          end
        end
        if who and not who.is_bot then
          s.who, s.name, s.message, s.thread = id(who.id), called(who), id(m.message_id), id(m.message_thread_id)
          if m.chat and m.chat.type == "private" and m.chat.id == who.id then
            s.chat = id(m.chat.id)
          end
          out[#out + 1] = s
        end
      end
    end
    return { messages = json.list(out), next = next_one > 0 and id(next_one) or nil }
  end,

  send = function(at, m)
    local more = { disable_notification = m.quiet }
    local thread = num(m.thread)
    if thread then
      more.message_thread_id = thread
    end
    local to = num(m.to)
    if to then
      more.reply_parameters = { message_id = to, allow_sending_without_reply = true }
    end
    local sent = write("sendMessage", at, m, more, false)
    return id(sent and sent.message_id)
  end,

  edit = function(at, message, m)
    write("editMessageText", at, m, { message_id = num(message) }, true)
  end,

  topic = function(at, name)
    local t = ask("createForumTopic", { chat_id = num(at.chat), name = clip(name, 128) })
    return id(t and t.message_thread_id)
  end,

  busy = function(at, thread)
    ask("sendChatAction", { chat_id = num(at.chat), action = "typing", message_thread_id = num(thread) })
  end,

  pressed = function(at, press, text)
    ask("answerCallbackQuery", { callback_query_id = press, text = clip(text, 190) })
  end,

  -- Agents are commands too, so their names come up as the user types /.
  offer = function(at, o)
    local agents = type(o) == "table" and o.agents or {}
    local commands = type(o) == "table" and o.commands or {}
    local all = {}
    for _, a in ipairs(agents) do
      if #all + #commands < 100 then
        all[#all + 1] = { command = a.command, description = "Write to " .. clip(a.name, 200) }
      end
    end
    for _, c in ipairs(commands) do
      if #all < 100 then
        all[#all + 1] = { command = c.name, description = clip(c.about, 256) }
      end
    end
    ask("setMyCommands", { commands = json.list(all), scope = { type = "chat", chat_id = num(at.chat) } })
  end,
}

local function is_allowed_chat(v)
  if #allowed_chats == 0 then
    return true
  end
  local want = v:lower()
  for _, entry in ipairs(allowed_chats) do
    if tostring(entry):match("^%s*(.-)%s*$"):lower() == want then
      return true
    end
  end
  return false
end

local function check_chat(v)
  if not (v:find("^%-?%d+$") or v:find("^@[A-Za-z][A-Za-z0-9_][A-Za-z0-9_][A-Za-z0-9_]+$")) then
    error("chat is a numeric chat id (such as 123456789 or -1001234567890) or @channelusername", 0)
  end
  if not is_allowed_chat(v) then
    error("chat " .. json.encode(v) .. " is not in allowed_chats", 0)
  end
  return v
end

local function tg_error(err)
  local text = tostring(err)
  local raw = text:match("({.+})%s*$")
  if raw then
    local ok, parsed = pcall(json.decode, raw)
    if ok and type(parsed) == "table" and type(parsed.description) == "string" and parsed.description ~= "" then
      error("Telegram: " .. parsed.description, 0)
    end
  end
  error(text, 0)
end

local function tg_get(method, query)
  local ok, r = pcall(http.get, api .. "/" .. method, query and { query = query } or nil)
  if not ok then
    tg_error(r)
  end
  if type(r) ~= "table" or not r.ok then
    error("Telegram: " .. tostring(type(r) == "table" and r.description or "request failed"), 0)
  end
  return r.result
end

local function tg_post(method, body)
  local ok, r = pcall(http.post, api .. "/" .. method, { json = body })
  if not ok then
    tg_error(r)
  end
  if type(r) ~= "table" or not r.ok then
    error("Telegram: " .. tostring(type(r) == "table" and r.description or "request failed"), 0)
  end
  return r.result
end

local function chat_label(c)
  if c.title and c.title ~= "" then
    return c.title
  end
  local parts = {}
  if c.first_name and c.first_name ~= "" then
    parts[#parts + 1] = c.first_name
  end
  if c.last_name and c.last_name ~= "" then
    parts[#parts + 1] = c.last_name
  end
  if #parts > 0 then
    return table.concat(parts, " ")
  end
  if c.username and c.username ~= "" then
    return "@" .. c.username
  end
  return tostring(c.id or "")
end

-- known_chat checks the chat's name before sending, editing or deleting: the
-- user can't tell from a numeric chat id who gets the message.
local function known_chat(a)
  local c = tg_get("getChat", { chat_id = check_chat(a.chat) })
  local is = chat_label(c)
  if is ~= a.chat_name then
    error("that chat is named " .. json.encode(is) .. ", not " .. json.encode(a.chat_name) .. ": give it as it is", 0)
  end
  return c
end

local chat_in = { name = "chat", about = "Numeric chat id (such as 123456789 or -1001234567890) or @channelusername" }
local chat_name_in = { name = "chat_name", about = "The chat's name from chat, exactly: the user sees it when they're asked" }

tool {
  name = "me",
  access = "read",
  about = "The bot's own id, name and username",
  run = function()
    local u = tg_get("getMe")
    return {
      id = u.id,
      name = chat_label(u),
      username = u.username and ("@" .. u.username) or nil,
    }
  end,
}

tool {
  name = "chat",
  access = "read",
  about = "Look up a Telegram chat, group or channel by its numeric id or @username",
  input = { chat_in },
  run = function(a)
    local c = tg_get("getChat", { chat_id = check_chat(a.chat) })
    return {
      id = c.id,
      kind = c.type,
      name = chat_label(c),
      username = c.username and ("@" .. c.username) or nil,
      about = (c.description and c.description ~= "" and c.description)
          or (c.bio and c.bio ~= "" and c.bio) or nil,
    }
  end,
}

tool {
  name = "send",
  access = "write",
  about = "Send a message to a Telegram chat, group or channel",
  input = {
    chat_in, chat_name_in,
    { name = "text", about = "Plain text, up to 4096 characters" },
    { name = "reply_to", type = "integer", about = "Message id to reply to", optional = true },
    { name = "silent", type = "boolean", about = "Send without notification sound", optional = true },
  },
  run = function(a)
    if not a.text:find("%S") then
      error("text is empty", 0)
    end
    if utf8.len(a.text) and utf8.len(a.text) > 4096 then
      error("Telegram messages are at most 4096 characters", 0)
    end
    known_chat(a)
    local body = {
      chat_id = a.chat,
      text = a.text,
      disable_notification = a.silent or nil,
    }
    if a.reply_to then
      body.reply_parameters = { message_id = a.reply_to }
    end
    local m = tg_post("sendMessage", body)
    return { message = m.message_id, chat = m.chat and m.chat.id }
  end,
}

tool {
  name = "send_photo",
  access = "write",
  about = "Send a photo by its https:// URL to a Telegram chat, group or channel",
  input = {
    chat_in, chat_name_in,
    { name = "photo", about = "An https:// image URL that Telegram can fetch" },
    { name = "caption", about = "Optional caption, up to 1024 characters", optional = true },
    { name = "reply_to", type = "integer", about = "Message id to reply to", optional = true },
    { name = "silent", type = "boolean", about = "Send without notification sound", optional = true },
  },
  run = function(a)
    if not a.photo:find("^https://%S+$") then
      error("photo must be an https:// URL", 0)
    end
    if a.caption and utf8.len(a.caption) and utf8.len(a.caption) > 1024 then
      error("Telegram photo captions are at most 1024 characters", 0)
    end
    known_chat(a)
    local body = {
      chat_id = a.chat,
      photo = a.photo,
      caption = a.caption,
      disable_notification = a.silent or nil,
    }
    if a.reply_to then
      body.reply_parameters = { message_id = a.reply_to }
    end
    local m = tg_post("sendPhoto", body)
    return { message = m.message_id, chat = m.chat and m.chat.id }
  end,
}

tool {
  name = "edit",
  access = "write",
  about = "Edit the text of a message the bot sent earlier",
  input = {
    chat_in, chat_name_in,
    { name = "message", type = "integer", about = "The message id to edit" },
    { name = "text", about = "New plain text, up to 4096 characters" },
  },
  run = function(a)
    if not a.text:find("%S") then
      error("text is empty", 0)
    end
    if utf8.len(a.text) and utf8.len(a.text) > 4096 then
      error("Telegram messages are at most 4096 characters", 0)
    end
    known_chat(a)
    local m = tg_post("editMessageText", {
      chat_id = a.chat,
      message_id = a.message,
      text = a.text,
    })
    return { message = type(m) == "table" and m.message_id or a.message, chat = a.chat }
  end,
}

tool {
  name = "delete",
  access = "write",
  about = "Delete a message in a Telegram chat, group or channel",
  input = {
    chat_in, chat_name_in,
    { name = "message", type = "integer", about = "The message id to delete" },
  },
  run = function(a)
    known_chat(a)
    tg_post("deleteMessage", { chat_id = a.chat, message_id = a.message })
    return "Deleted message " .. a.message
  end,
}
