-- Gmail: find and read mail, and write drafts. It has no tool that sends:
-- a draft waits in Gmail for the user.

connector {
  name = "gmail",
  title = "Gmail",
  about = "Mail in Gmail: find it, read it, and write drafts",
  hosts = { "gmail.googleapis.com" },
  sign_in = google {
    "https://www.googleapis.com/auth/gmail.readonly",
    "https://www.googleapis.com/auth/gmail.compose",
  },
}

local api = "https://gmail.googleapis.com/gmail/v1/users/me"

local function headers(part)
  local out = {}
  for _, h in ipairs(part and part.headers or {}) do
    out[h.name:lower()] = h.value
  end
  return out
end

local function get(id, opts)
  return http.get(api .. "/messages/" .. url.escape(id), { query = opts })
end

tool {
  name = "search",
  access = "read",
  about = "Find mail, the newest first, with Gmail's search words, such as: from:ann@example.com newer_than:7d is:unread subject:invoice",
  input = {
    { name = "query" },
    { name = "limit", type = "integer", about = "How many, up to 25. 10 if left out.", optional = true },
  },
  run = function(a)
    local found = http.get(api .. "/messages", { query = { q = a.query, maxResults = math.min(math.max(a.limit or 10, 1), 25) } })
    local out = {}
    for _, m in ipairs(found.messages or {}) do
      local x = get(m.id, { format = "metadata", metadataHeaders = { "From", "To", "Subject", "Date" } })
      local h = headers(x.payload)
      out[#out + 1] = { id = m.id, from = h.from, to = h.to, subject = h.subject, date = h.date, start = html.text(x.snippet or "") }
    end
    return json.list(out)
  end,
}

-- walk finds a mail's text, and what's attached, in its parts.
local function walk(part, found)
  local body = part.body or {}
  if part.filename and part.filename ~= "" then
    table.insert(found.attached, { name = part.filename, type = part.mimeType, bytes = body.size })
  elseif body.data and part.mimeType == "text/plain" then
    found.plain = (found.plain or "") .. base64.decode(body.data)
  elseif body.data and part.mimeType == "text/html" then
    found.html = (found.html or "") .. base64.decode(body.data)
  end
  for _, p in ipairs(part.parts or {}) do
    walk(p, found)
  end
end

tool {
  name = "read",
  access = "read",
  about = "Read a mail: its text, and the names of what's attached",
  input = { { name = "id", about = "From search" } },
  run = function(a)
    local m = get(a.id, { format = "full" })
    local h, found = headers(m.payload), { attached = {} }
    walk(m.payload, found)
    local text = found.plain
    if not text or not text:find("%S") then
      text = html.text(found.html or "")
    end
    return { id = m.id, from = h.from, to = h.to, cc = h.cc, subject = h.subject, date = h.date, text = text, attached = json.list(found.attached) }
  end,
}

-- A header is one line; one that isn't plain ASCII is encoded.
local function header(text)
  text = text:gsub("[\r\n]+", " ")
  if text:find("[\128-\255]") then
    return "=?UTF-8?B?" .. base64.encode(text) .. "?="
  end
  return text
end

-- An address keeps its <…>: only the name before it is encoded.
local function address(text)
  text = text:gsub("[\r\n]+", " ")
  local name, at = text:match("^%s*(.-)%s*(<[^<>]+>)%s*$")
  if name and name ~= "" then
    return header(name) .. " " .. at
  end
  return text
end

local function addresses(list)
  local out = {}
  for i, a in ipairs(list) do
    out[i] = address(a)
  end
  return table.concat(out, ", ")
end

tool {
  name = "draft",
  access = "write",
  about = "Write a draft, which waits in the user's Gmail for them to read and send. You can't send it.",
  input = {
    { name = "to", type = "list", about = "Addresses, such as ann@example.com or Ann <ann@example.com>" },
    { name = "cc", type = "list", optional = true },
    { name = "subject", about = "Left out for an answer: the mail's own", optional = true },
    { name = "text", about = "Plain text" },
    { name = "answers", about = "The id of the mail this answers", optional = true },
  },
  run = function(a)
    local lines, thread, subject = {}, nil, a.subject
    if a.answers then
      local m = get(a.answers, { format = "metadata", metadataHeaders = { "Message-ID", "References", "Subject" } })
      local h = headers(m.payload)
      thread = m.threadId
      if not subject then
        subject = h.subject or ""
        if not subject:lower():find("^re:") then
          subject = "Re: " .. subject
        end
      end
      if h["message-id"] then
        lines[#lines + 1] = "In-Reply-To: " .. header(h["message-id"])
        lines[#lines + 1] = "References: " .. header((h.references and h.references .. " " or "") .. h["message-id"])
      end
    end
    lines[#lines + 1] = "To: " .. addresses(a.to)
    if a.cc and #a.cc > 0 then
      lines[#lines + 1] = "Cc: " .. addresses(a.cc)
    end
    lines[#lines + 1] = "Subject: " .. header(subject or "")
    lines[#lines + 1] = "MIME-Version: 1.0"
    lines[#lines + 1] = "Content-Type: text/plain; charset=UTF-8"
    lines[#lines + 1] = "Content-Transfer-Encoding: base64"
    lines[#lines + 1] = ""
    lines[#lines + 1] = (base64.encode(a.text):gsub(("."):rep(76), "%0\r\n"))
    local d = http.post(api .. "/drafts", { json = { message = { raw = base64.url(table.concat(lines, "\r\n")), threadId = thread } } })
    return { draft = d.id, note = "It's in the user's drafts. They send it." }
  end,
}
