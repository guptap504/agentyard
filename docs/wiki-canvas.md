Every agent has a **canvas**: an [Excalidraw](https://excalidraw.com) whiteboard, as a tab beside its terminal, that you and the agent both draw on. It's best for an agent to explain architecture: ask "draw how the services in this repo talk to each other" and it draws the diagram, which you can then move, recolour and annotate, and it reads back.

On Linux and Windows, read **Ctrl+Shift** wherever this page says **⌘**.

## Using it

- **canvas**, after the agent's windows on its page, shows its canvas in place of the terminal. **⌘W** goes back to the window; **⌘⇧]** and **⌘⇧[** step through the windows and the canvas.
- It's there whether or not the agent runs, and for agents on other machines too.
- The agent's drawing shows up as it writes, its first diagram fitted to the view. Your edits are saved as you make them (within half a second), and the agent sees them the next time it reads the canvas.
- You and the agent can change the canvas at the same time. Changes merge shape by shape: the agent changing one box never undoes your edit to another. When you both change the same shape at once, the later change wins.
- Each write is an Activity entry: "drew 7 shapes and 6 arrows on its canvas". Canvas writes never notify you.
- A link on a shape opens in your browser, but only after the app shows you the whole address and you say **Open in browser**.
- It follows the app's theme.

## The tools

An agent has two tools, `canvas_read` and `canvas_write`, in agentyard's MCP server.

**`canvas_write`** takes a Mermaid flowchart, or shapes and arrows, and lays them out itself: the agent says what's connected to what, not where things go.

```json
{"mermaid": "flowchart LR\n  web[Web app] -->|HTTPS| api[API gateway]\n  subgraph backend[Backend]\n    api --> orders[Orders service]\n    api --> users[Users service]\n  end\n  orders -->|SQL| db[(Postgres)]\n  users --> db\n  orders -.->|events| queue[[Kafka]]"}
```

answers `{"version": 34, "added": ["backend", "web", "api", …, "orders->queue"]}`. Its other fields:

- **`add`**: shapes, as `{"id": "cache", "text": "Redis cache"}` (a rectangle) or `{"id": "c1", "from": "orders", "to": "cache", "text": "reads"}` (an arrow, bound to both ends). Also `type` (rectangle, ellipse, diamond, text, arrow, line, frame), `x`, `y`, `w`, `h`, `fill`, `stroke`, `style` (solid, dashed, dotted), `font_size`, `frame` (the frame it's in), `head` (end, start, both, none), `link` (http, https or mailto). Boxes are sized to their text. Shapes given without `x` and `y` are laid out in layers along the flow, with frames around their members; a new block goes under what's already there, or beside the shape it's joined to.
- **`update`**: shapes by id, with the same fields; only the fields given change, so updating a label leaves your colours and position alone.
- **`delete`**: ids. **`clear`**: everything. **`direction`**: TB, BT, LR or RL.

A field the tool doesn't have is refused by name, and a write that fails changes nothing.

**`canvas_read`** answers with the canvas as text, a line a shape, with ids to update by:

```
canvas version 43: 8 shapes, 7 arrows, in (0,-120)-(1198,300)
frame backend "Backend" at (305,0) 575x300
  rectangle api "API gateway" at (345,110) 183x80
  rectangle orders "Orders service (Go)" at (618,40) 222x80 fill #a5d8ff
  rectangle users "Users service" at (625,180) 209x80
rectangle web "Web app" at (0,110) 160x80 stroke #e03131
rectangle db "Postgres" at (1038,40) 160x80
rectangle cache "Redis cache" at (638,-120) 183x80
arrow web->api web -> api "HTTPS"
arrow orders->queue orders -> queue "events" style dotted
…
```

or, with `{"format": "json"}`, as the shapes `canvas_write` takes.

**Mermaid**: flowcharts only (`graph` or `flowchart`, TD, TB, BT, LR, RL): nodes in every bracket shape (drawn as rectangles, ellipses and diamonds), `-->`, `---`, `-.->`, `==>`, `<-->`, `~~~` and labels on them (`-->|text|` and `-- text -->`), chains and `&`, `subgraph … end` (as frames; nested ones join their outermost), `style` fill and stroke, `<br>` in labels. Classes, clicks and link styles are left out with a note in the answer. Other diagram kinds are refused.

## Where it lives

Each agent's canvas is one file, `canvas.excalidraw` in its state folder (`~/.agentyard/state/<agent>/`), a standard Excalidraw file you can open in excalidraw.com. The daemon reads and writes it, under a lock, merging each write into what's there. Nothing is copied into the project folder. For an agent on another machine, the app reaches its canvas through that machine's daemon, over the same link as its terminals. An agent that writes the file itself (one running without isolation could) isn't shown until the next write or reopening the tab.

Limits: 5,000 shapes and 8 MB a canvas, 4,000 characters of text a shape, 64 KB of Mermaid a write, images of up to 4 MB.

## Security

An agent writes what the canvas shows, so the canvas is treated as untrusted content.

- **Excalidraw runs in a sandboxed frame** (`sandbox="allow-scripts"`, without `allow-same-origin`): its own page and bundle, with an opaque origin. It can't read the app's page, storage or cookies, open windows or navigate the app. It doesn't load the app's backend runtime, and a guard in front of the app's asset server refuses its requests to the runtime's endpoints (Wails takes any request there outside its server mode): every request without the runtime's own headers, every request from the frame's origin, and the preflight that adding those headers would need.
- **It says six things, and only to the app**: the scene, a save, the theme, a link, an app shortcut, ready. The app checks each message's source and shape before acting.
- **What the daemon keeps out of a canvas**: embedded web pages and iframes (turned into plain rectangles), links other than http, https and mailto, images other than PNG, JPEG, WebP and GIF, oversized shapes and images. An agent's write with such a link or colour is refused; a canvas file that has them anyway (written by hand, or by an older version) has them dropped when it's read, and the app says what above the canvas.
- **Links** open in your browser, never in the app, after you've seen and confirmed the whole address.
- **Offline.** Excalidraw's fonts come with the app, and its fallback to a CDN for fonts is taken out when the app is built. The CJK font (Xiaolai, 12 MB) isn't bundled: Chinese, Japanese and Korean text is drawn in a system font.
- An agent's canvas is its own: agents can't read or write each other's, and workers (an orchestrator's short-lived helpers) have none.

## Keyboard

The app's shortcuts are the app's on the canvas too, as in the terminal: **⌘K**, **⌘L**, **⌘J**, **⌘B**, **⌘1–9**, **⌘T**, **⌘W**, **⌘↑** and **⌘↓**, **⌘⇧]** and **⌘⇧[**, and the top bar's **⌘⇧** letters. **⌘F** stays Excalidraw's: it finds text on the canvas. Excalidraw's own shortcuts that clash are reached another way: add a link (**⌘K** in Excalidraw) from a shape's right-click menu. On macOS, Excalidraw's command palette (**⌘/**, **⌘⇧P**) isn't there; on Linux and Windows its **Ctrl+/** still opens it. Saving, opening and exporting files are taken out of the canvas's menu: the file is the agent's state.
