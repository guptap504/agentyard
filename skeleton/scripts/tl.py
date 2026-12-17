#!/usr/bin/env python3
"""tl.py <transcript.jsonl>...: one line per prompt / tool call / final text, with local timestamps."""
import json, sys, datetime
for path in sys.argv[1:]:
    print("==", path.split("/")[-1][:40])
    for line in open(path):
        try: r = json.loads(line)
        except Exception: continue
        ts = r.get("timestamp")
        if not ts: continue
        t = datetime.datetime.fromisoformat(ts.replace("Z", "+00:00")).astimezone().strftime("%H:%M:%S")
        m = r.get("message") or {}
        c = m.get("content")
        if r.get("type") == "user":
            if isinstance(c, str):
                print(t, "USER   ", c.replace("\n", "⏎")[:160]); continue
            for b in c or []:
                if b.get("type") == "text": print(t, "USER   ", b["text"].replace("\n", "⏎")[:160])
                if b.get("type") == "tool_result":
                    txt = b.get("content")
                    if isinstance(txt, list): txt = " ".join(x.get("text", "") for x in txt if isinstance(x, dict))
                    s = str(txt).replace("\n", "⏎")
                    if "a2a" in s or "task" in s[:200]: print(t, "RESULT ", s[:220])
        elif r.get("type") == "assistant":
            for b in c or []:
                if b.get("type") == "tool_use":
                    i = b.get("input", {})
                    s = i.get("command") or i.get("file_path") or json.dumps(i)
                    print(t, "TOOL   ", b["name"], str(s).replace("\n", "⏎")[:150])
                elif b.get("type") == "text" and b["text"].strip():
                    print(t, "SAY    ", b["text"].replace("\n", "⏎")[:160])
