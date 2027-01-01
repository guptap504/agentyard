-- Telegram's chat with agents. Its tools are in the plugin itself
-- (agentyard-plugins, telegram/telegram.lua).

connector {
  api = 5,
  name = "telegram",
  title = "Telegram",
  hosts = { "api.telegram.org" },
  sign_in = key { path = "/bot{key}" },
}

local bot_api = "https://api.telegram.org/"
local threads_help = "open @BotFather in Telegram, choose the bot, then Bot Settings, and turn on "

local function ask(method, body)
  local r = http.post(bot_api .. method, { json = body or {}, any = true })
  if type(r) ~= "table" then
    fail { text = "Telegram answered in other words than its own" }
  end
  if r.ok then
    return r.result
  end
  local code, said = r.error_code, tostring(r.description or "no")
  local low = said:lower()
  if code == 403 then
    fail { kind = "left", text = "you stopped it in Telegram. Open it there and press Start again" }
  elseif code == 401 or code == 404 then
    fail { kind = "key", text = "Telegram doesn't know the bot's key any more. Sign out, and paste the one BotFather gives you now." }
  elseif code == 429 then
    fail { kind = "later", text = "Telegram says: " .. said, wait = (r.parameters or {}).retry_after or 1 }
  elseif code == 409 and low:find("webhook", 1, true) then
    fail { text = "Another program gets this bot's messages (by a webhook). Make a bot of its own for agentyard." }
  elseif code == 409 then
    fail { kind = "taken", text = "Another program or computer listens to this bot too. Each needs a bot of its own." }
  elseif code == 400 and (low:find("thread not found", 1, true) or low:find("topic_", 1, true) or low:find("topic not found", 1, true)) then
    fail { kind = "thread", text = "that topic is gone" }
  elseif code == 400 and low:find("not modified", 1, true) then
    return nil
  elseif code == 400 and low:find("parse", 1, true) then
    return nil, "style"
  elseif code == 400 then
    fail { kind = "unfit", text = "Telegram says: " .. said }
  end
  fail { text = "Telegram says: " .. said }
end

local function id(n)
  return n and string.format("%d", n) or nil
end

local function called(u)
  local n = ((u.first_name or "") .. " " .. (u.last_name or "")):match("^%s*(.-)%s*$")
  if u.username then
    n = (n .. " (@" .. u.username .. ")"):match("^%s*(.-)$")
  end
  return n
end

local function body(at, m, styled)
  local b = {
    chat_id = math.tointeger(tonumber(at.chat)),
    text = styled and m.text or m.plain,
    parse_mode = styled and "HTML" or nil,
    link_preview_options = { is_disabled = true }, -- a preview has Telegram open what an agent wrote
  }
  if m.answer then
    b.reply_markup = { force_reply = true, input_field_placeholder = ("To " .. m.answer):sub(1, 60) }
  else
    local rows = {}
    for i, r in ipairs(m.buttons) do
      rows[i] = {}
      for j, x in ipairs(r) do
        rows[i][j] = { text = x.text, callback_data = x.press }
      end
    end
    b.reply_markup = { inline_keyboard = json.list(rows) }
  end
  return b
end

-- write sends it as it should look, or if Telegram can't read that, as it is.
local function write(method, at, m, more)
  for _, styled in ipairs { true, false } do
    local b = body(at, m, styled)
    for k, v in pairs(more) do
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
    local note
    if not u.has_topics_enabled then
      note = "Topics are off for this bot, so all is in one chat. To turn them on, " .. threads_help .. "Threaded Mode and Disallow users to create new threads."
    elseif u.allows_users_to_create_topics then
      note = "Each message you write outside an agent's topic begins a new one. To keep those in one place, " .. threads_help .. "Disallow users to create new threads."
    end
    return {
      id = id(u.id),
      name = "@" .. u.username,
      link = "https://t.me/" .. u.username .. "?start={code}",
      topics = u.has_topics_enabled == true,
      note = note,
      toasts = true,
      text = 3600,
      style = { html = true, bold = { "<b>", "</b>" }, code = { "<code>", "</code>" }, pre = { "<pre>", "</pre>" } },
    }
  end,

  poll = function(at, from, wait)
    local next_one = math.tointeger(tonumber(from)) or 0
    local got = ask("getUpdates", { offset = next_one, timeout = wait, allowed_updates = { "message", "callback_query" } })
    local out = {}
    for _, u in ipairs(got) do
      next_one = math.max(next_one, u.update_id + 1)
      local m, who, s = u.message, nil, {}
      if u.callback_query and u.callback_query.message then
        m, who = u.callback_query.message, u.callback_query.from
        s.press, s.text = u.callback_query.id, u.callback_query.data
      elseif m and m.from and not (m.forum_topic_created or m.forum_topic_edited or m.forum_topic_closed or m.forum_topic_reopened or m.pinned_message) then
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
        if m.chat.type == "private" and m.chat.id == who.id then
          s.chat = id(m.chat.id)
        end
        out[#out + 1] = s
      end
    end
    return { messages = out, next = next_one > 0 and id(next_one) or nil }
  end,

  send = function(at, m)
    local more = { disable_notification = m.quiet }
    if m.thread then
      more.message_thread_id = math.tointeger(tonumber(m.thread))
    end
    if m.to then
      more.reply_parameters = { message_id = math.tointeger(tonumber(m.to)), allow_sending_without_reply = true }
    end
    return id(write("sendMessage", at, m, more).message_id)
  end,

  edit = function(at, message, m)
    write("editMessageText", at, m, { message_id = math.tointeger(tonumber(message)) })
  end,

  topic = function(at, name)
    return id(ask("createForumTopic", { chat_id = math.tointeger(tonumber(at.chat)), name = name:sub(1, 128) }).message_thread_id)
  end,

  busy = function(at, thread)
    ask("sendChatAction", { chat_id = math.tointeger(tonumber(at.chat)), action = "typing", message_thread_id = thread ~= "" and math.tointeger(tonumber(thread)) or nil })
  end,

  pressed = function(at, press, text)
    ask("answerCallbackQuery", { callback_query_id = press, text = text:sub(1, 190) })
  end,

  -- Agents are commands too, so their names come up as the user types /.
  offer = function(at, o)
    local all = {}
    for _, a in ipairs(o.agents) do
      if #all + #o.commands < 100 then
        all[#all + 1] = { command = a.command, description = "Write to " .. a.name:sub(1, 200) }
      end
    end
    for _, c in ipairs(o.commands) do
      all[#all + 1] = { command = c.name, description = c.about }
    end
    ask("setMyCommands", { commands = all, scope = { type = "chat", chat_id = math.tointeger(tonumber(at.chat)) } })
  end,
}

tool { name = "me", about = "Who the bot is", access = "read", run = function() return http.get(bot_api .. "getMe") end }
