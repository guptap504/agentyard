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
  setup = [[
Google lets a program read your mail only through an app registered with Google. You make one of your own, once. It costs nothing, and only your account can use it, so Google doesn't have to review it.

1. Open [Google's page for a personal app](https://console.cloud.google.com/auth/overview/personal?clientType=desktop&isAgent=true), signed in with the account whose mail it is.
2. Under **Select Project**, choose **Create a new project**.
3. Name the app, such as `agentyard`. Keep the type **Desktop app** and **Use this client for an AI-powered agent**, and create it.
4. Download the file with the client's secret. Google shows the secret only then.
5. Turn on the [Gmail API](https://console.cloud.google.com/flows/enableapi?apiid=gmail.googleapis.com) in the same project.
6. Choose **From the file Google gave…** below, then **Sign in**. Your browser opens. Tick both permissions there: reading mail, and managing drafts.

Google has no permission for drafts alone: the one it asks for covers sending too. This connector has no way to send.

You can take the access back in [your Google account](https://myaccount.google.com/connections). If you change your Google password, sign in again here.
]],
}

tool {
  name = "search",
  access = "read",
  about = "Find mail, the newest first, with Gmail's search words, such as: from:ann@example.com newer_than:7d is:unread subject:invoice",
  input = {
    { name = "query" },
    { name = "limit", type = "integer", about = "How many, up to 25. 10 if left out.", optional = true },
  },
  run = function() end,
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
  run = function() end,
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
  run = function() end,
}
