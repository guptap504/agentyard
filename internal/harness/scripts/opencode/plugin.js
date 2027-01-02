// agentyard's OpenCode plugin, rendered by agentyard at every start (edits
// here are overwritten). It does six things and nothing else:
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
//   - holds the first prompt until startup login sync and model loading
//     have finished, and repairs any session that OpenCode created with its
//     fallback free model before the configured provider was ready;
//   - refuses requests to a free model that nobody chose (in agentyard, in
//     OpenCode's settings, or via /models in the window) whenever the agent
//     has a configured model or a provider login of its own, so a prompt
//     never leaves the machine to an unchosen provider;
//   - sends chosen free models' requests (OpenCode's own provider, no input
//     price) through a tunnel agentyard doesn't open, signed out: their
//     service refuses them when anything between opens their TLS;
//   - reports OpenCode's events to agentyard, one at a time and in order,
//     by running `agentyard guest hook --harness opencode <event>` with the
//     event as JSON on stdin (the command every harness's hooks run), and
//     puts agentyard's brief into the session's instructions.
const HOOK = __HOOK__
const LOGINS = __LOGINS__
const MODEL_FILE = __MODEL_FILE__
const DB = __DB__
const STATE_MODEL = __STATE_MODEL__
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

const parseModel = (s) => {
  if (s && typeof s === "object" && typeof s.providerID === "string") {
    const id = s.id ?? s.model ?? s.modelID ?? ""
    return s.providerID && id ? { providerID: s.providerID, id } : null
  }
  if (typeof s !== "string") return null
  const i = s.indexOf("/")
  return i > 0 && i < s.length - 1 ? { providerID: s.slice(0, i), id: s.slice(i + 1) } : null
}

const modelIDOf = (m) => m?.id ?? m?.modelID ?? ""

// errorText is a failed turn's error: its type and message.
const errorText = (e) => {
  if (!e || typeof e !== "object") return String(e ?? "")
  const msg = e.message ?? e.data?.message ?? ""
  const status = e.data?.statusCode ?? e.statusCode
  return [e.type ?? e.name ?? e._tag, status ? "HTTP " + status : "", msg].filter(Boolean).join(": ")
}

// parseJsonc parses JSON or JSONC (line/block comments and trailing commas),
// returning null on any syntax error.
const parseJsonc = (text) => {
  let out = ""
  let inStr = false
  let esc = false
  for (let i = 0; i < text.length; i++) {
    const c = text[i]
    const n = text[i + 1]
    if (inStr) {
      out += c
      if (esc) esc = false
      else if (c === "\\") esc = true
      else if (c === '"') inStr = false
      continue
    }
    if (c === '"') {
      inStr = true
      out += c
    } else if (c === "/" && n === "/") {
      while (i < text.length && text[i] !== "\n") i++
      if (i < text.length) out += "\n"
    } else if (c === "/" && n === "*") {
      i += 2
      while (i < text.length && !(text[i] === "*" && text[i + 1] === "/")) i++
      i++
    } else {
      out += c
    }
  }
  try {
    return JSON.parse(out.replace(/,\s*([}\]])/g, "$1"))
  } catch {
    return null
  }
}

const readConfigModel = async (filePath) => {
  try {
    const f = Bun.file(filePath)
    if (!(await f.exists())) return null
    const obj = parseJsonc(await f.text())
    return parseModel(obj?.model)
  } catch {
    return null
  }
}

// configuredModel returns the effective "model" setting across OpenCode's
// config layers (user global config -> agentyard MODEL -> project config ->
// OPENCODE_CONFIG_CONTENT), or null when none sets a model.
const configuredModel = async (dir) => {
  const { dirname, join, resolve } = await import("node:path")
  let picked = null
  const home = process.env.HOME || process.env.USERPROFILE || ""
  const globalDir =
    process.env.OPENCODE_CONFIG_DIR ||
    (process.env.XDG_CONFIG_HOME ? join(process.env.XDG_CONFIG_HOME, "opencode") : home ? join(home, ".config", "opencode") : "")
  if (globalDir) {
    for (const name of ["opencode.json", "opencode.jsonc"]) {
      const m = await readConfigModel(join(globalDir, name))
      if (m) picked = m
    }
  }
  if (MODEL) picked = parseModel(MODEL) ?? picked
  if (dir) {
    const dirs = []
    let cur = resolve(dir)
    for (let i = 0; i < 64; i++) {
      dirs.push(cur)
      const up = dirname(cur)
      if (up === cur) break
      cur = up
    }
    dirs.reverse()
    for (const d of dirs) {
      for (const rel of ["opencode.json", "opencode.jsonc", join(".opencode", "opencode.json"), join(".opencode", "opencode.jsonc")]) {
        const m = await readConfigModel(join(d, rel))
        if (m) picked = m
      }
    }
  }
  if (process.env.OPENCODE_CONFIG_CONTENT) {
    const obj = parseJsonc(process.env.OPENCODE_CONFIG_CONTENT)
    const m = parseModel(obj?.model)
    if (m) picked = m
  }
  return picked
}

// recentModel returns the most recent model picked in OpenCode's TUI (/models)
// from STATE_MODEL (state/opencode/model.json), which OpenCode only writes on
// explicit model selection (never on silent startup fallback). When since > 0,
// picks from before that timestamp are ignored (agentyard's MODEL changed).
const recentModel = async (since) => {
  try {
    const f = Bun.file(STATE_MODEL)
    if (!(await f.exists())) return null
    if (since > 0 && f.lastModified < since) return null
    const obj = JSON.parse(await f.text())
    const r = obj?.recent?.[0]
    if (r?.providerID && (r.modelID || r.id)) return { providerID: r.providerID, id: r.modelID ?? r.id }
  } catch {}
  return null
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

// hasDbCredential reports whether the agent's database holds any saved login.
const hasDbCredential = async () => {
  try {
    const { Database } = await import("bun:sqlite")
    const db = new Database(DB, { readonly: true })
    try {
      db.exec("PRAGMA busy_timeout = 1000")
      return !!db.query("SELECT 1 FROM credential WHERE integration_id IS NOT NULL AND integration_id != '' LIMIT 1").get()
    } finally {
      db.close()
    }
  } catch {
    return false
  }
}

// latest is the conversation --continue opens: the folder's newest one
// ("" with none yet).
const latest = async (ctx) => {
  const list = data(await ctx.session.list({ limit: 1, order: "desc", parentID: null, archived: false, directory: ctx.location?.directory }))
  return list?.[0]?.id ?? ""
}

// useModel gives the session sid MODEL if the setting isn't the one it was
// last started with (MODEL_FILE). Returns the mtime after which a /models
// selection in STATE_MODEL counts as newer than agentyard's MODEL setting
// (0 on the very first start). Best effort: with no session yet its first
// prompt takes the config's.
const useModel = async (ctx, sid) => {
  const file = Bun.file(MODEL_FILE)
  const last = (await file.exists()) ? await file.text() : null
  if (last === MODEL) return file.lastModified
  const model = parseModel(MODEL)
  if (sid && last !== null && model) {
    await ctx.session.switchModel({ sessionID: sid, model }).catch(() => {})
  }
  await Bun.write(file, MODEL)
  return last === null ? 0 : Bun.file(MODEL_FILE).lastModified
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
  if (!ref?.providerID) return false
  const id = modelIDOf(ref)
  const m = data(await ctx.model.list().catch(() => []))?.find((m) => m.providerID === ref.providerID && m.id === id)
  return !!m && !(m.cost ?? []).some((c) => c.input > 0)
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
    const chosenFree = new Map() // sid -> { providerID, id }, from /models in the window
    const pendingSessions = new Set() // sessions created before startup login sync finished
    let isReady = false
    let modelSince = 0
    let markReady
    const ready = new Promise((r) => (markReady = r))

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

    const logins = new Logins(ctx)

    // hasLogin reports whether this agent has any provider login or paid
    // model of its own (reused, saved in opencode.db, or connected via env).
    const hasLogin = async () => {
      if (logins.stored.size > 0) return true
      const want = await wanted()
      if ((want?.logins ?? []).length > 0) return true
      if (await hasDbCredential()) return true
      const list = data(await ctx.model.list().catch(() => [])) ?? []
      return list.some((m) => (m.cost ?? []).some((c) => c.input > 0))
    }

    // freeChosen reports whether the user explicitly chose a free model:
    // in agentyard (MODEL), in OpenCode's settings (user/project config), or
    // via /models in the window (session.model.selected or model.json).
    const freeChosen = async (sid) => {
      const cfg = await configuredModel(ctx.location?.directory)
      if (cfg && cfg.providerID === FREE && (await isFree(ctx, cfg))) return true
      if (sid && chosenFree.has(sid)) return true
      const rec = await recentModel(modelSince)
      if (rec && rec.providerID === FREE && (await isFree(ctx, rec))) return true
      return false
    }

    // freeAllowed reports whether a request to the free model may proceed:
    // either the user explicitly chose a free model, or the agent has neither
    // a configured model nor any provider login of its own.
    const freeAllowed = async (sid) => {
      if (await freeChosen(sid)) return true
      const cfg = await configuredModel(ctx.location?.directory)
      if (cfg) return false
      return !(await hasLogin())
    }

    // waitForModels waits until OpenCode's model list reflects the configured
    // model or the logins just synced, so a session isn't stuck on the free
    // fallback while provider.updated / model.updated are still in flight.
    const waitForModels = async () => {
      const cfg = await configuredModel(ctx.location?.directory)
      const wantTarget = cfg && !(cfg.providerID === FREE && (await isFree(ctx, cfg))) ? cfg : null
      const synced = [...logins.stored.keys()]
      if (!wantTarget && synced.length === 0) return
      const hasReady = (list) => {
        if (wantTarget) return list.some((m) => m.providerID === wantTarget.providerID && m.id === wantTarget.id)
        return list.some((m) => synced.includes(m.providerID) && (m.cost ?? []).some((c) => c.input > 0))
      }
      const list0 = data(await ctx.model.list().catch(() => [])) ?? []
      if (hasReady(list0)) return
      await ctx.provider.reload().catch(() => {})
      await ctx.model.reload().catch(() => {})
      // Bound wait: longer if we actually have a login for the provider,
      // short if not (so a missing login fails fast instead of hanging).
      const hasProviderLogin = wantTarget ? synced.includes(wantTarget.providerID) || (await hasDbCredential()) : synced.length > 0
      const deadline = Date.now() + (hasProviderLogin ? 5000 : 500)
      while (Date.now() < deadline) {
        const list = data(await ctx.model.list().catch(() => [])) ?? []
        if (hasReady(list)) return
        await new Promise((r) => setTimeout(r, 50))
      }
    }

    // desiredModel is the non-free model a session that silently fell back to
    // a free model during startup should be switched to (or null if none is
    // available, in which case the http.request guard refuses the request).
    const desiredModel = async () => {
      const list = data(await ctx.model.list().catch(() => [])) ?? []
      const cfg = await configuredModel(ctx.location?.directory)
      if (cfg && !(cfg.providerID === FREE && (await isFree(ctx, cfg)))) {
        return list.some((m) => m.providerID === cfg.providerID && m.id === cfg.id) ? cfg : null
      }
      for (let i = 0; i < 10; i++) {
        const def = data(await ctx.model.default().catch(() => null))
        if (def?.providerID && !(def.providerID === FREE && (await isFree(ctx, def)))) {
          return { providerID: def.providerID, id: modelIDOf(def) }
        }
        if (i === 0) await ctx.model.reload().catch(() => {})
        await new Promise((r) => setTimeout(r, 50))
      }
      const synced = [...logins.stored.keys()]
      const m = list.find((x) => synced.includes(x.providerID) && (x.cost ?? []).some((c) => c.input > 0))
      return m ? { providerID: m.providerID, id: m.id } : null
    }

    // ensureModel repairs a session that was stamped with OpenCode's fallback
    // free model before logins/models finished loading.
    const ensureModel = async (sid) => {
      if (!sid) return
      const sess = data(await ctx.session.get({ sessionID: sid }).catch(() => null))
      const cur = sess?.model
      if (!cur || cur.providerID !== FREE || !(await isFree(ctx, cur))) return
      if (await freeChosen(sid)) return
      const target = await desiredModel()
      if (target) await ctx.session.switchModel({ sessionID: sid, model: target }).catch(() => {})
    }

    // Register event subscription and hooks BEFORE awaiting logins.sync(), so
    // a --prompt or session.created that arrives while startup sync is still
    // running is intercepted and held until the configured model is ready.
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
              if (chosenFree.has(d.parentID)) chosenFree.set(sid, chosenFree.get(d.parentID))
            } else if (brief) {
              put(sid, brief)
            }
            if (sid && !isReady) pendingSessions.add(sid)
            break
          case "session.model.selected":
            if (sid && d.model) {
              if (d.model.providerID === FREE && (await isFree(ctx, d.model))) {
                chosenFree.set(sid, { providerID: d.model.providerID, id: modelIDOf(d.model) })
              } else {
                chosenFree.delete(sid)
              }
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
        if (!(await isFree(ctx, e.model))) return
        await ready
        if (!(await freeAllowed(e.sessionID ?? ""))) {
          const cfg = await configuredModel(ctx.location?.directory)
          const why = cfg ? ` (configured model: ${cfg.providerID}/${cfg.id})` : " (this agent has a provider login)"
          const message = `agentyard refused to send this request to OpenCode's free model (${e.model.providerID}/${e.model.id}) because nobody chose it${why}. Choose a model with /models if you want a free model, or check the provider login.`
          e.response = Response.json({ error: { type: "agentyard_model_guard", message } }, { status: 400 })
          return
        }
        const url = new URL(e.request.url)
        const proxy = tunnel()
        if (!proxy || url.protocol !== "https:" || url.host !== FREE_HOST) return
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
    await ctx.session.hook("prompt", async (e) => {
      const sid = e.sessionID ?? ""
      await ready
      await ensureModel(sid).catch(() => {})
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

    // Signed in before releasing ready: the first prompt's turn waits for it.
    let login = ""
    try {
      login = await logins.sync()
      await waitForModels().catch(() => {})
      const own = await latest(ctx).catch(() => "")
      modelSince = await useModel(ctx, own).catch(() => 0)
      isReady = true
      markReady()
      for (const sid of pendingSessions) await ensureModel(sid).catch(() => {})
      pendingSessions.clear()
      setInterval(() => logins.look().catch(() => {}), LOOK_EVERY).unref?.()
      report("start", { sessionID: own, directory: ctx.location?.directory ?? "", login }).then((out) => answer(own, out))
    } finally {
      if (!isReady) {
        isReady = true
        markReady()
      }
    }
  },
}
