# What every agent has

Text for the wiki's Configuration and Isolation pages. It covers what an agent's sandbox has before your project adds anything.

## The base

Every template is built from `debian:trixie-slim`, or the image your spec names, with these Debian packages:

- the agent's own tools: `ca-certificates`, `curl`, `git`, `ripgrep`, `openssh-client`, `procps`, `less`, `jq`, `util-linux`, `vim`
- a C toolchain and `make` (`build-essential`)
- Python: `python3`, `python3-venv` and `python-is-python3`, so `python3`, `python` and `python3 -m venv .venv` work in every agent

The same list goes into microVMs, gVisor sandboxes and dev containers. An image without `apt-get` has to bring its own tools.

## Python

Coding agents use `python3` on their own: models write `python3 -c` for quick jobs, and some harnesses ship skills and subagents that are Python scripts. So every agent has Debian's Python 3.13 at `/usr/bin/python3`.

When your project wants its own Python, its Python wins. A `python@`, `pyenv@` or `conda@` layer (from `layers:`, or what `agentyard detect` picks) comes first on the PATH, in every shell the agent uses, and `#!/usr/bin/env python3` scripts use it too. A dev container image's own Python, for example `/usr/local/bin/python3` in the official `python:` images, also comes ahead of Debian's.

Debian's Python is marked externally managed: `pip install` outside a venv is refused. Make a venv (`python3 -m venv .venv`), or use `uv`.

## Node for MCP servers that start with npx

Node isn't in the base. Your project gets it in one of three ways:

- a `node@` layer (`layers:`, or what `agentyard detect` picks for a `package.json`)
- `toolchain.mcp_packages`, which installs Debian's `nodejs` and `npm` and the packages you list
- an MCP server that starts with `npx`, `npm exec` or `node`, when neither of the above applies. agentyard then adds the node layer at the version it pins by default (`node@26.15.1` today), the same layer `layers: [node@26.15.1]` gives.

The last rule covers servers in the spec's `mcp:` list (mesh.yaml or `.agentyard.yaml`), and in the project's own MCP file that its harness reads: `.mcp.json` for Claude Code, `.agents/mcp_config.json` for agy. The template doesn't change. The layer is filled once per machine (a download from nodejs.org), shared by every agent that uses it, and mounted read-only when the agent starts. Edit the MCP file and the next start follows it: a new `npx` server adds the layer, and when none is left, the layer goes.

The added layer goes on the PATH after the image's own folders. A dev container image that brings its own Node keeps it, and the layer is only a fallback. `npm install -g` with the layer's npm fails, since the layer is read-only. `npx` works.

`agentyard spec <agent>` says when this happens and why:

```
  node               the node@26.15.1 layer joins the agent: the MCP server playwright (.mcp.json) starts with npx  [repo]
```

`npx` downloads the server's package when it starts, so the agent needs `registry.npmjs.org` in its egress (spec warns when it's missing), or the package listed in `mcp_packages`.

Agents with no isolation run on your machine and use its Node. Nothing is added for them.
