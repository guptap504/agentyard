import json,sys,os,datetime as dt
D=os.path.expanduser("~/.agentyard-spike/p3/run2")
since=sys.argv[1] if len(sys.argv)>1 else ""
def T(s): return dt.datetime.fromisoformat(s.replace("Z","+00:00")).astimezone()
rows=[]
for l in open(f"{D}/events.jsonl"):
    r=json.loads(l)
    if r["method"]!="hook": continue
    st=r.get("state","")
    rows.append((T(r["t"]),f"HOOK  {r['event']:<18} {('state '+st) if '->' in st else '':<24} {'REPLAYED ' if r.get('replayed') else ''}{r.get('detail','')[:110]}"))
prev=None
for l in open(f"{D}/screen.jsonl"):
    r=json.loads(l)
    if r["cls"]!=prev:
        rows.append((T(r["t"]),f"SCRN  {r['cls']}"))
        prev=r["cls"]
if os.path.exists(f"{D}/marks.jsonl"):
    for l in open(f"{D}/marks.jsonl"):
        r=json.loads(l); rows.append((T(r["t"]),f"MARK  >>> {r['m']}"))
rows.sort(key=lambda x:x[0])
for t,s in rows:
    ts=t.strftime("%H:%M:%S.%f")[:-3]
    if ts[:len(since)]<since and since: continue
    print(ts,s)
