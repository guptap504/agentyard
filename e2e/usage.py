#!/usr/bin/env python3
"""usage.py [run…]: Claude token usage per run, summed from the collected transcripts
(e2e/logs/<run>/transcript-*.jsonl; assistant messages' usage, each message id once)."""
import glob, json, os, sys
E2E = os.path.dirname(os.path.abspath(__file__))
runs = sys.argv[1:] or sorted(os.path.basename(d) for d in glob.glob(os.path.join(E2E, "logs", "*")) if os.path.isdir(d))
keys = ["input_tokens", "cache_creation_input_tokens", "cache_read_input_tokens", "output_tokens"]
tot = dict.fromkeys(keys, 0)
print(f"{'run':12} {'agent':9} {'turns':>5} " + " ".join(f"{k.replace('_input_tokens','').replace('_tokens',''):>14}" for k in keys))
for r in runs:
    for f in sorted(glob.glob(os.path.join(E2E, "logs", r, "transcript-*.jsonl"))):
        agent = os.path.basename(f).split("-")[1]
        seen, sums, n = set(), dict.fromkeys(keys, 0), 0
        for line in open(f):
            try:
                m = json.loads(line)
            except ValueError:
                continue
            msg = m.get("message") or {}
            u = msg.get("usage")
            if m.get("type") != "assistant" or not u or msg.get("id") in seen:
                continue
            seen.add(msg.get("id")); n += 1
            for k in keys:
                sums[k] += u.get(k) or 0
        for k in keys:
            tot[k] += sums[k]
        print(f"{r:12} {agent:9} {n:5} " + " ".join(f"{sums[k]:14,}" for k in keys))
print(f"{'total':12} {'':9} {'':5} " + " ".join(f"{tot[k]:14,}" for k in keys))
