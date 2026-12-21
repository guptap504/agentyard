An agent can run [OpenCode](https://opencode.ai) instead of Claude Code: `harness: opencode` in mesh.yaml, or in the project's own `agentyard.yaml`. agentyard runs OpenCode 2.6.6 in every isolation (a microVM, gVisor, a dev container, or none) on macOS, Linux and Windows.

```yaml
projects:
  api: { path: ~/code/api, harness: opencode, model: anthropic/claude-sonnet-5-5 }
```

The model comes from mesh.yaml only, as `provider/model`. A model with no provider is Anthropic's.

## How it signs in

The agent never holds a real key. It gets a placeholder that looks like the provider's key, and agentyard swaps the real key in on requests to that provider's API. The swap is done by smolvm in a microVM, and by agentyard's swap proxy everywhere else.

- **Reuse** (the default): the API key your own OpenCode keeps on this machine, in `~/.local/share/opencode/opencode.db`. agentyard reads it again whenever it changes there. It reuses Anthropic's key, or OpenAI's if there's no Anthropic key, and only an API key. It never reuses a sign-in that refreshes itself (GitHub Copilot, ChatGPT), and it never reads another harness's login.
- **API key**: `auth: { opencode: { api_key: keychain:anthropic-key } }` (also `env:` and `file:`). This overrides the reused key.
- **Login**: a provider agentyard can't swap a key for, such as `github-copilot/…`, signs in inside the agent's own window, once (`/connect`). agentyard opens only that provider's sign-in and API hosts.

## What's reused, and what isn't

Each agent has its own OpenCode config, data and state, in `<state>/opencode` (in `/state/opencode` in a sandbox). It always starts with `--standalone` and one fixed session, `ses_agentyard`, so it never joins your own OpenCode server, sessions or settings. Restarting the agent resumes that session.

agentyard writes three files into the agent's config dir:

- **`opencode.json`**: agentyard sets only its own keys and keeps everything else. It turns off updates, sharing and web search, adds the MCP servers (agentyard's, and the spec's, with code mode off), adds the spec's allowed permissions, and turns off the claude-agent provider.
- **`plugins/agentyard.js`**: reports OpenCode's events to agentyard (that's how agentyard knows whether the agent is working, blocked or idle), and puts the agent's brief (who it is, its peers) into the session's instructions.
- **`AGENTS.md`**: the spec's `instructions`. The repo's own `AGENTS.md` is still read.

The project's own `opencode.json` (or `.opencode/opencode.json`) still applies on top, as in OpenCode itself. MCP servers it declares are listed in the app.

Tasks are typed into the agent's window, like a person would type them. A `wait=true` `a2a_send_task` stays open for as long as the peer takes (tested past two minutes).

## Per isolation

- **microVM**: the template installs the pinned Linux build (checked against its sha256) into `/opt/opencode`. Its egress is the provider's API host alone. `opencode.ai` and `models.opencode.ai` are never allowed.
- **gVisor and dev container**: the same template. The key placeholder comes from the agent's env file, and OpenCode reaches the provider through agentyard's swap proxy, whose CA it trusts (`NODE_EXTRA_CA_CERTS`).
- **None**: `agentyard setup` installs the pinned build for your OS into `~/.local/share/agentyard/opencode-2.6.6`, unless your own OpenCode is 2.6.6 or newer. The agent runs as you, with its own config, data and state dirs (`OPENCODE_CONFIG_DIR`, `XDG_DATA_HOME`, `XDG_STATE_HOME`), so it doesn't see your sessions or logins. On Windows the install is a PowerShell download, checked against its sha256.

## Good to know

- **Ctrl+C** on an empty prompt quits OpenCode. agentyard sees the exit, and the agent restarts on its next task.
- OpenCode's own permission defaults apply unless the spec sets `permissions`. A permission prompt shows the agent as **blocked** until you answer it in its window.
- Only one key is reused per machine. If a sandboxed agent's model is from a different provider than that key, its start fails and says why. Give that agent an `api_key`.
