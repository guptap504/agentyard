// agentyard's OpenCode plugin, rendered by agentyard at every start (edits
// here are overwritten). It does five things and nothing else:
//   - signs OpenCode in with the logins agentyard gives it (LOGINS): the
//     host's reused API keys and sign-ins, one of each provider, as
//     placeholders that agentyard swaps for the real ones on egress (no
//     refresh token, never expiring), stored through OpenCode's own sign-in
//     API so they're used exactly as the host's. It looks at the file as
//     long as OpenCode runs: one that's no longer in it is removed. A login
//     made in OpenCode's window is never touched, and wins;
//   - moves the agent's session to the model its settings name (MODEL),
//     once, when that setting has changed: a session keeps the model it
//     has, whatever opencode.json says since. One picked in the window
//     stays until then;
//   - sends the free models' requests (OpenCode's own provider, no input
//     price) through a tunnel agentyard doesn't open, signed out: their
//     service refuses them when anything between opens their TLS;
//   - reports OpenCode's events to agentyard, one at a time and in order,
//     by running `agentyard guest hook --harness opencode <event>` with the
//     event as JSON on stdin (the command every harness's hooks run);
//   - puts agentyard's brief (who this agent is, its peers) into the
//     session's instructions, from what that command prints at the start
//     and when the peers change.
const HOOK = __HOOK__
const LOGINS = __LOGINS__
const MODEL_FILE = __MODEL_FILE__
const DB = __DB__
const LABEL = __LABEL__
const METHOD = __METHOD__
const MODEL = __MODEL__
const UNOPENED = __UNOPENED__
const UNOPENED_USER = __UNOPENED_USER__
const FREE = __FREE__
const FREE_HOST = __FREE_HOST__
const KEY = "agentyard"
const LOOK_EVERY = 2000 // ms

const data = (r) => r?.data ?? r

// errorText is a failed turn's error: its type and message.
const errorText = (e) => {
  if (!e || typeof e !== "object") return String(e ?? "")
  const msg = e.message ?? e.data?.message ?? ""
  const status = e.data?.statusCode ?? e.statusCode
  return [e.type ?? e.name ?? e._tag, status ? "HTTP " + status : "", msg].filter(Boolean).join(": ")
}

// wanted is LOGINS as it is now: its text, and the logins in it (none
// without the file); null when it can't be read now.
const wanted = async () => {
  try {
    const f = Bun.file(LOGINS)
    if (!(await f.exists())) return { text: "", logins: [] }
    const text = await f.text()
    return { text, logins: JSON.parse(text).logins.filter((l) => l?.integrationID) }
  } catch {
    return null
  }
}

const tokenOf = (l) => (l.type === "key" ? l.key : l.access)

// same: OpenCode's credential v is the login l.
const same = (v, l) =>
  v?.type === l.type &&
  (l.type === "key"
    ? v.key === l.key
    : v.access === l.access &&
      v.methodID === l.methodID &&
      v.refresh === (l.refresh ?? "") &&
      !v.expires === !l.expires &&
      JSON.stringify(v.metadata ?? {}) === JSON.stringify(l.metadata ?? {}))

// Logins signs OpenCode in with LOGINS, and keeps it so.
class Logins {
  constructor(ctx) {
    this.ctx = ctx
    this.text = null // LOGINS as it was last taken up whole
    this.tries = 0
    this.stored = new Map() // what this process found or put there, by provider
    this.offers = new Map() // the sign-ins to store, by provider
    this.running = Promise.resolve()
  }

  // sync signs OpenCode in with what LOGINS holds now, one at a time; it
  // says how it went ("" when there's nothing to sign in with).
  sync() {
    return (this.running = this.running.then(() => this.once()).catch((e) => "failed: " + String(e?.message ?? e)))
  }

  // look is sync when LOGINS has changed; one that didn't go is tried a few
  // times.
  async look() {
    const want = await wanted()
    if (!want || want.text === this.text) return
    if (want.text !== this.trying) [this.trying, this.tries] = [want.text, 0]
    if (this.tries++ < 5) await this.sync()
  }

  async once() {
    const want = await wanted()
    if (!want) return "failed: the logins couldn't be read"
    const failed = []
    for (const l of want.logins) {
      try {
        await this.signIn(l)
      } catch (e) {
        failed.push(l.integrationID + ": " + String(e?.message ?? e))
      }
    }
    await this.forget(want.logins.map((l) => l.integrationID))
    if (failed.length) return "failed: " + failed.join("; ")
    this.text = want.text
    return want.logins.length ? "ok" : ""
  }

  // ours is agentyard's login of provider id that OpenCode uses now, or
  // null.
  async ours(id, l) {
    const c = await this.ctx.integration.connection.active(id)
    if (c?.type !== "credential" || c.label !== LABEL) return null
    return same(await this.ctx.integration.connection.resolve(c).catch(() => null), l) ? c : null
  }

  // signIn stores l as the active login of its provider, unless it is
  // already, or the user made one of their own in OpenCode's window.
  async signIn(l) {
    const id = l.integrationID
    const connection = this.ctx.integration.connection
    const text = JSON.stringify(l)
    const active = await connection.active(id)
    if (active?.type === "credential" && active.label !== LABEL) {
      this.stored.delete(id)
      return
    }
    if (active?.type !== "credential" && this.stored.get(id) === text) return // the user signed it out
    if (!(await this.ours(id, l))) {
      if (l.type === "key") {
        await this.ctx.integration.connect.key({ integrationID: id, key: l.key, label: LABEL })
      } else {
        await this.offer(l)
        const attempt = data(await this.ctx.integration.oauth.connect({ integrationID: id, methodID: METHOD, label: LABEL }))
        for (let i = 0; i < 100; i++) {
          const st = data(await this.ctx.integration.oauth.status({ integrationID: id, attemptID: attempt.attemptID }))
          if (st?.status !== "pending") break
          await new Promise((r) => setTimeout(r, 50))
        }
      }
      if (!(await this.ours(id, l))) throw new Error("OpenCode didn't take the login")
    }
    this.stored.set(id, text)
  }

  // offer has l's provider take a sign-in that gives l.
  async offer(l) {
    const id = l.integrationID
    const value = { type: "oauth", methodID: l.methodID, access: l.access, refresh: l.refresh ?? "", expires: l.expires ?? 0 }
    if (l.metadata) value.metadata = l.metadata
    const known = this.offers.has(id)
    this.offers.set(id, value)
    if (known) return
    await this.ctx.integration.transform((editor) => {
      editor.method.update({
        integrationID: id,
        method: { id: METHOD, type: "oauth", label: "agentyard: the host's sign-in" },
        authorize: async () => ({ url: "https://agentyard.invalid/", instructions: "", mode: "auto", callback: Promise.resolve(this.offers.get(id)) }),
      })
    })
  }

  // forget removes agentyard's logins from the agent's own database (plugins
  // have no removal in OpenCode's API), all but the active ones of the
  // providers in keep. Where the user made another one there, that's the
  // active one from now on.
  async forget(keep) {
    let gone = []
    try {
      const { Database } = await import("bun:sqlite")
      const db = new Database(DB)
      try {
        db.exec("PRAGMA busy_timeout = 2000")
        const active = new Set()
        for (const id of keep) active.add((await this.ctx.integration.connection.active(id).catch(() => null))?.id)
        const rows = db.query("SELECT id, integration_id AS provider FROM credential WHERE label = ?").all(LABEL)
        gone = rows.filter((r) => !active.has(r.id) && !keep.includes(r.provider))
        for (const r of gone) {
          const other = db.query("SELECT id FROM credential WHERE integration_id = ? AND label != ? ORDER BY time_created DESC, id DESC").get(r.provider, LABEL)
          if (other) await this.ctx.credential.activate({ credentialID: other.id }).catch(() => {})
        }
        const drop = db.query("DELETE FROM credential WHERE id = ? AND label = ?")
        for (const r of rows) if (!active.has(r.id)) drop.run(r.id, LABEL)
      } finally {
        db.close()
      }
    } catch {}
    for (const r of gone) this.stored.delete(r.provider)
    if (gone.length) {
      // OpenCode wasn't told: it looks again.
      await this.ctx.integration.reload().catch(() => {})
      await this.ctx.provider.reload().catch(() => {})
    }
  }
}

// latest is the conversation --continue opens: the folder's newest one
// ("" with none yet).
const latest = async (ctx) => {
  const list = data(await ctx.session.list({ limit: 1, order: "desc", parentID: null, archived: false, directory: ctx.location?.directory }))
  return list?.[0]?.id ?? ""
}

// useModel gives the session sid MODEL if the setting isn't the one it was
// last started with (MODEL_FILE). Best effort: with no session yet
// its first prompt takes the config's.
const useModel = async (ctx, sid) => {
  const file = Bun.file(MODEL_FILE)
  const last = (await file.exists()) ? await file.text() : null
  if (last === MODEL) return
  const slash = MODEL.indexOf("/")
  if (sid && last !== null && slash > 0) {
    const model = { providerID: MODEL.slice(0, slash), id: MODEL.slice(slash + 1) }
    await ctx.session.switchModel({ sessionID: sid, model }).catch(() => {})
  }
  await Bun.write(file, MODEL)
}

// tunnel is the proxy that opens nothing: agentyard's, under its user for
// that. "": no proxy of agentyard's is between, so there's nothing to avoid.
const tunnel = () => {
  if (UNOPENED) return UNOPENED
  try {
    const u = new URL(process.env.HTTPS_PROXY || process.env.https_proxy)
    if (u.username !== "agentyard") return ""
    u.username = UNOPENED_USER
    return u.href
  } catch {
    return ""
  }
}

// isFree is OpenCode's own rule for its free models.
const isFree = async (ctx, ref) => {
  const m = data(await ctx.model.list())?.find((m) => m.providerID === ref.providerID && m.id === ref.id)
  return !!m && !m.cost.some((c) => c.input > 0)
}

// CREDENTIALS are the headers that say who asks. The rest are OpenCode's.
const CREDENTIALS = ["authorization", "x-api-key", "x-goog-api-key", "x-org-id", "x-opencode-org-id", "cookie"]

// sendFree answers a free model's request itself, as a signed-out OpenCode
// sends it: the key "public" and no account. The tunnel's bytes are the
// service's and this process's alone, so nothing would be swapped there: a
// header that holds one of the agent's placeholders is never sent.
const sendFree = async (req, proxy) => {
  const headers = new Headers(req.headers)
  const held = ((await wanted())?.logins ?? []).map(tokenOf).filter(Boolean)
  for (const [k, v] of [...headers]) {
    if (CREDENTIALS.includes(k) || held.some((ph) => v.includes(ph))) headers.delete(k)
  }
  headers.set("authorization", "Bearer public")
  if (req.headers.has("x-api-key")) headers.set("x-api-key", "public")
  const body = req.body ? await req.arrayBuffer() : undefined
  return fetch(req.url, { method: req.method, headers, body, signal: req.signal, proxy, timeout: false })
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
    const logins = new Logins(ctx)
    const login = await logins.sync()
    setInterval(() => logins.look().catch(() => {}), LOOK_EVERY).unref?.()
    const own = await latest(ctx).catch(() => "")
    await useModel(ctx, own).catch(() => {})
    report("start", { sessionID: own, directory: ctx.location?.directory ?? "", login }).then((out) => answer(own, out))

    ;(async () => {
      for await (const ev of ctx.event.subscribe({})) {
        const d = ev.data ?? {}
        const sid = d.sessionID ?? ""
        switch (ev.type) {
          case "credential.updated":
          case "credential.switched":
            // The user signed in or out in OpenCode's window (or this is of
            // a login just stored: then there's nothing to do).
            logins.sync()
            break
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
            report(ev.type, { sessionID: sid, sub: sub(sid), reused: logins.stored.size > 0, error: errorText(d.error) })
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

    await ctx.session.hook(
      "http.request",
      async (e) => {
        const url = new URL(e.request.url)
        const proxy = tunnel()
        if (!proxy || url.protocol !== "https:" || url.host !== FREE_HOST || !(await isFree(ctx, e.model))) return
        try {
          e.response = await sendFree(e.request, proxy)
        } catch (err) {
          // Never the other way instead: refused there, it would read as
          // the user's limit reached. A proxy that says no will again
          // (400); one that's away may be back (503, which OpenCode retries).
          const status = err?.code === "ERR_PROXY_TUNNEL" ? 400 : 503
          const message = `agentyard couldn't pass this free model's request on to ${FREE_HOST}: ${err?.message ?? err}. It isn't about your usage limit.`
          e.response = Response.json({ error: { type: "agentyard_tunnel", message } }, { status })
        }
      },
      { providerID: FREE },
    )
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
