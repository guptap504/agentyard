-- GitHub: issues and pull requests, with a key.

connector {
  name = "github",
  title = "GitHub",
  about = "Issues and pull requests on GitHub",
  hosts = { "api.github.com" },
  sign_in = key {},
  setup = [[
1. Make a [fine-grained token](https://github.com/settings/personal-access-tokens/new) on GitHub.
2. Under **Repository access**, choose the repositories your agents may use.
3. Under **Permissions**, add **Issues** and **Pull requests**: read, or read and write if agents may create and comment.
4. Paste the token below.

The token is a second limit: agentyard can't do more with it than it allows.
]],
}

tool {
  name = "search",
  access = "read",
  about = "Search issues and pull requests, with GitHub's search words, such as: repo:octocat/hello-world is:open is:issue label:bug crash",
  input = {
    { name = "query" },
    { name = "limit", type = "integer", about = "How many, up to 50. 20 if left out.", optional = true },
  },
  run = function() end,
}

tool {
  name = "read",
  access = "read",
  about = "Read an issue or a pull request, with its latest comments",
  input = {
    { name = "repo", about = "owner/name" },
    { name = "number", type = "integer" },
  },
  run = function() end,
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
  run = function() end,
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
  run = function() end,
}
