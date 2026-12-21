// agentyard's OpenCode plugin, rendered by agentyard at every start (edits
// here are overwritten). It does two things and nothing else:
//   - reports OpenCode's events to agentyard, one at a time and in order,
//     by running `agentyard guest hook --harness opencode <event>` with the
//     event as JSON on stdin (the command every harness's hooks run);
//   - puts agentyard's brief (who this agent is, its peers) into the
//     session's instructions, from what that command prints at the start
//     and when the peers change.
const HOOK = __HOOK__
const SESSION = __SESSION__
const KEY = "agentyard"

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

    report("start", { sessionID: SESSION, directory: ctx.location?.directory ?? "" }).then((out) => answer(SESSION, out))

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
            report(ev.type, { sessionID: sid, sub: sub(sid), error: String(d.error?.type ?? d.error?.message ?? d.error ?? "") })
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
