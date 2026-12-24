// agentyard's OpenCode plugin, rendered by agentyard at every start (edits
// here are overwritten). It does four things and nothing else:
//   - signs OpenCode in with the login agentyard rendered (LOGIN): the
//     host's reused API key or sign-in, as a placeholder that agentyard
//     swaps for the real one on egress (no refresh token, never expiring),
//     stored through OpenCode's own sign-in API so it's used exactly as
//     the host's; with no such file it removes agentyard's login;
//   - moves the agent's session to the model its settings name (MODEL),
//     once, when that setting has changed: a session keeps the model it
//     has, whatever opencode.json says since. One picked in the window
//     stays until then;
//   - reports OpenCode's events to agentyard, one at a time and in order,
//     by running `agentyard guest hook --harness opencode <event>` with the
//     event as JSON on stdin (the command every harness's hooks run);
//   - puts agentyard's brief (who this agent is, its peers) into the
//     session's instructions, from what that command prints at the start
//     and when the peers change.
const HOOK = __HOOK__
const LOGIN = __LOGIN__
const DB = __DB__
const LABEL = __LABEL__
const METHOD = __METHOD__
const MODEL = __MODEL__
const KEY = "agentyard"

const data = (r) => r?.data ?? r

// errorText is a failed turn's error: its type and message.
const errorText = (e) => {
  if (!e || typeof e !== "object") return String(e ?? "")
  const msg = e.message ?? e.data?.message ?? ""
  const status = e.data?.statusCode ?? e.statusCode
  return [e.type ?? e.name ?? e._tag, status ? "HTTP " + status : "", msg].filter(Boolean).join(": ")
}

// forget removes agentyard's logins from the agent's own database, all
// but keep (OpenCode's API has no removal for plugins). Best effort.
const forget = async (keep) => {
  try {
    const { Database } = await import("bun:sqlite")
    const db = new Database(DB)
    try {
      db.exec("PRAGMA busy_timeout = 2000")
      db.query("DELETE FROM credential WHERE label = ? AND id != ?").run(LABEL, keep ?? "")
    } finally {
      db.close()
    }
  } catch {}
}

// signIn stores LOGIN as the agent's active login of its provider, unless
// it already is; it says how it went ("" when there's nothing to do).
const signIn = async (ctx) => {
  let want = null
  try {
    want = await Bun.file(LOGIN).json()
  } catch {}
  if (!want?.integrationID) {
    await forget(null)
    return ""
  }
  const id = want.integrationID
  const token = want.type === "key" ? want.key : want.access
  const current = async () => {
    const c = await ctx.integration.connection.active(id)
    if (!c || c.label !== LABEL) return null
    const v = await ctx.integration.connection.resolve(c)
    return v && (v.key === token || v.access === token) ? c : null
  }
  let have = await current().catch(() => null)
  if (!have) {
    if (want.type === "key") {
      await ctx.integration.connect.key({ integrationID: id, key: want.key, label: LABEL })
    } else {
      const value = { type: "oauth", methodID: want.methodID, access: want.access, refresh: want.refresh ?? "", expires: want.expires ?? 0 }
      if (want.metadata) value.metadata = want.metadata
      await ctx.integration.transform((editor) => {
        editor.method.update({
          integrationID: id,
          method: { id: METHOD, type: "oauth", label: "agentyard: the host's sign-in" },
          authorize: async () => ({ url: "https://agentyard.invalid/", instructions: "", mode: "auto", callback: Promise.resolve(value) }),
        })
      })
      const attempt = data(await ctx.integration.oauth.connect({ integrationID: id, methodID: METHOD, label: LABEL }))
      for (let i = 0; i < 100; i++) {
        const st = data(await ctx.integration.oauth.status({ integrationID: id, attemptID: attempt.attemptID }))
        if (st?.status !== "pending") break
        await new Promise((r) => setTimeout(r, 50))
      }
    }
    have = await current()
  }
  if (!have) return "failed: OpenCode didn't take the login"
  await forget(have.id)
  return "ok"
}

// latest is the conversation --continue opens: the folder's newest one
// ("" with none yet).
const latest = async (ctx) => {
  const list = data(await ctx.session.list({ limit: 1, order: "desc", parentID: null, archived: false, directory: ctx.location?.directory }))
  return list?.[0]?.id ?? ""
}

// useModel gives the session sid MODEL if the setting isn't the one it was
// last started with (kept beside LOGIN). Best effort: with no session yet
// its first prompt takes the config's.
const useModel = async (ctx, sid) => {
  const file = Bun.file(LOGIN + ".model")
  const last = (await file.exists()) ? await file.text() : null
  if (last === MODEL) return
  const slash = MODEL.indexOf("/")
  if (sid && last !== null && slash > 0) {
    const model = { providerID: MODEL.slice(0, slash), id: MODEL.slice(slash + 1) }
    await ctx.session.switchModel({ sessionID: sid, model }).catch(() => {})
  }
  await Bun.write(file, MODEL)
}

let queue = Promise.resolve()
const report = (event, payload) => {
  const run = queue.then(async () => {
    try {
      const p = Bun.spawn({ cmd: [...HOOK, event], stdin: "pipe", stdout: "pipe", stderr: "ignore" })
      p.stdin.write(JSON.stringify({ event, ...payload }))
      p.stdin.end()
      const out = await new Response(p.stdout).text()
      await p.exited
      return out.trim()
    } catch {
      return ""
    }
  })
  queue = run
  return run
}

export default {
  id: "agentyard",
  async setup(ctx) {
    const children = new Set()
    const sub = (sid) => !!sid && children.has(sid)
    let brief = ""
    const briefed = new Set()
    const put = async (sid, text) => {
      if (!sid || !text) return
      try {
        await ctx.session.instructions.entry.put({ sessionID: sid, key: KEY, value: text })
        briefed.add(sid)
      } catch {
        // No such session yet (it's made at its first prompt): put at
        // session.created, and until then the context hook carries it.
      }
    }
    const answer = (sid, out) => {
      if (out) {
        brief = out
        briefed.clear()
        put(sid, out)
      }
    }

    // Signed in before anything else: the first prompt's turn needs it.
    const login = await signIn(ctx).catch((e) => "failed: " + String(e?.message ?? e))
    const reused = login === "ok"
    const own = await latest(ctx).catch(() => "")
    await useModel(ctx, own).catch(() => {})
    report("start", { sessionID: own, directory: ctx.location?.directory ?? "", login }).then((out) => answer(own, out))

    ;(async () => {
      for await (const ev of ctx.event.subscribe({})) {
        const d = ev.data ?? {}
        const sid = d.sessionID ?? ""
        switch (ev.type) {
          case "session.created":
            if (d.parentID) {
              children.add(sid)
            } else if (brief) {
              put(sid, brief)
            }
            break
          case "session.execution.started":
          case "session.execution.succeeded":
          case "session.execution.interrupted":
          case "permission.replied":
          case "form.replied":
          case "form.cancelled":
            report(ev.type, { sessionID: sid, sub: sub(sid) })
            break
          case "session.execution.failed":
            report(ev.type, { sessionID: sid, sub: sub(sid), reused, error: errorText(d.error) })
            break
          case "permission.asked":
            report(ev.type, { sessionID: sid, sub: sub(sid), action: d.action ?? "", resources: d.resources ?? [] })
            break
          case "form.created":
            report(ev.type, { sessionID: sid, sub: sub(sid) })
            break
        }
      }
    })().catch(() => {})

    await ctx.session.hook("prompt", (e) => {
      const sid = e.sessionID ?? ""
      report("prompt", { sessionID: sid, sub: sub(sid), text: e.prompt?.text ?? "" }).then((out) => answer(sid, out))
    })
    await ctx.session.hook("context", (e) => {
      const sid = e.sessionID ?? ""
      if (brief && !briefed.has(sid) && !sub(sid)) e.system.push({ type: "text", text: brief })
    })
    await ctx.tool.hook("execute.before", (e) => {
      report("tool.before", { sessionID: e.sessionID ?? "", sub: sub(e.sessionID), tool: e.tool ?? "" })
    })
    await ctx.tool.hook("execute.after", (e) => {
      report("tool.after", { sessionID: e.sessionID ?? "", sub: sub(e.sessionID), tool: e.tool ?? "", status: e.status ?? "" })
    })
  },
}
