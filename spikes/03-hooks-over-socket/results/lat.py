import json,os,re,datetime as dt
D=os.path.expanduser("~/.agentyard-spike/p3/run2")
def T(s): return dt.datetime.fromisoformat(s.replace("Z","+00:00")).timestamp()
hooks=[json.loads(l) for l in open(f"{D}/events.jsonl")]
hooks=[h for h in hooks if h["method"]=="hook" and h["agent"]=="sm-p3-a" and not h.get("replayed")]
scr=[json.loads(l) for l in open(f"{D}/screen.jsonl")]
# screen predicates on the bottom 12 lines
def tail(s,n=14): return "\n".join(s["screen"].split("\n")[-n:])
pred={
 "UserPromptSubmit": lambda s: bool(re.search(r"esc to interrupt|…", tail(s))),
 "PermissionRequest": lambda s: "Do you want to proceed" in tail(s,20) or "enter to select" in tail(s,20),
 "Stop": lambda s: bool(re.search(r"done \d+:\d+ [AP]M", tail(s))) and "esc to interrupt" not in tail(s),
 "Interrupt": lambda s: "What should Claude do instead" in tail(s,8) and "esc to interrupt" not in tail(s),
 "StopFailure": lambda s: "API Error" in tail(s),
 "PostToolUse": lambda s: "esc to interrupt" in tail(s) and "Do you want to proceed" not in tail(s,20) and "enter to select" not in tail(s,20),
 "SessionEnd": lambda s: "Resume this session with" in tail(s),
}
for h in hooks:
    e=h["event"]
    if e not in pred: continue
    if e=="PostToolUse" and "->" not in h.get("state",""): continue
    th=T(h["t"])
    # find the first screen record within [th-3s, th+3s] where predicate turns true (previous false)
    best=None
    for i in range(1,len(scr)):
        ts=T(scr[i]["t"])
        if ts<th-3 or ts>th+3: continue
        if pred[e](scr[i]) and not pred[e](scr[i-1]):
            if best is None or abs(ts-th)<abs(best-th): best=ts
    d="n/a" if best is None else f"{(best-th)*1000:+.0f}ms"
    print(dt.datetime.fromtimestamp(th).strftime("%H:%M:%S.%f")[:-3], f"{e:<18}", "screen-hook:", d, h.get("detail","")[:50])
