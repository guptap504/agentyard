connector {
  name = "tracker",
  title = "Issue tracker",
  about = "Issues in the team's tracker",
  hosts = { "tracker.example.com" },
  sign_in = key {},
  setup = [[
Make a key under [your account](https://tracker.example.com/keys), and paste it below.
]],
}

tool { name = "issues", access = "read", about = "The open issues", run = function() end }
