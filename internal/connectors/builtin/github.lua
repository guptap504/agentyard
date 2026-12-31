-- GitHub: issues and pull requests, with a key.

connector {
  name = "github",
  title = "GitHub",
  about = "Issues and pull requests on GitHub",
  hosts = { "api.github.com" },
  sign_in = key {
    header = "Authorization",
    prefix = "Bearer ",
    help = "Make a fine-grained token at https://github.com/settings/personal-access-tokens, for the repositories agents may use, with Issues and Pull requests: read, or read and write.",
  },
}

local api = "https://api.github.com"

local function repo(name)
  local owner, repo = name:match("^([%w._-]+)/([%w._-]+)$")
  if not owner or owner:find("^%.+$") or repo:find("^%.+$") then
    error("repo is owner/name, such as octocat/hello-world", 0)
  end
  return api .. "/repos/" .. owner .. "/" .. repo
end

local function login(user)
  return user and user.login
end

local function line(i)
  return {
    repo = i.repository_url and i.repository_url:match("/repos/(.+)$"),
    number = i.number, title = i.title, state = i.state, by = login(i.user),
    pull_request = i.pull_request ~= nil, comments = i.comments, updated = i.updated_at, url = i.html_url,
  }
end

tool {
  name = "search",
  access = "read",
  about = "Search issues and pull requests, with GitHub's search words, such as: repo:octocat/hello-world is:open is:issue label:bug crash",
  input = {
    { name = "query" },
    { name = "limit", type = "integer", about = "How many, up to 50. 20 if left out.", optional = true },
  },
  run = function(a)
    local r = http.get(api .. "/search/issues", { query = { q = a.query, per_page = math.min(math.max(a.limit or 20, 1), 50) } })
    local out = {}
    for _, i in ipairs(r.items) do
      out[#out + 1] = line(i)
    end
    return { total = r.total_count, items = json.list(out) }
  end,
}

tool {
  name = "read",
  access = "read",
  about = "Read an issue or a pull request, with its latest comments",
  input = {
    { name = "repo", about = "owner/name" },
    { name = "number", type = "integer" },
  },
  run = function(a)
    local at = repo(a.repo) .. "/issues/" .. a.number
    local i = http.get(at)
    local out = line(i)
    out.text = i.body
    out.discussion = {}
    if i.comments > 0 then
      local last = math.ceil(i.comments / 50)
      for _, c in ipairs(http.get(at .. "/comments", { query = { per_page = 50, page = last } })) do
        table.insert(out.discussion, { by = login(c.user), at = c.created_at, text = c.body })
      end
    end
    out.discussion = json.list(out.discussion)
    return out
  end,
}

tool {
  name = "create_issue",
  access = "write",
  about = "Open an issue",
  input = {
    { name = "repo", about = "owner/name" },
    { name = "title" },
    { name = "text", about = "Markdown", optional = true },
    { name = "labels", type = "list", optional = true },
  },
  run = function(a)
    local i = http.post(repo(a.repo) .. "/issues", { json = { title = a.title, body = a.text, labels = a.labels } })
    return { number = i.number, url = i.html_url }
  end,
}

tool {
  name = "comment",
  access = "write",
  about = "Comment on an issue or a pull request",
  input = {
    { name = "repo", about = "owner/name" },
    { name = "number", type = "integer" },
    { name = "text", about = "Markdown" },
  },
  run = function(a)
    local c = http.post(repo(a.repo) .. "/issues/" .. a.number .. "/comments", { json = { body = a.text } })
    return { url = c.html_url }
  end,
}
