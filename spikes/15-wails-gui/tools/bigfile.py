# bigfile.py: ~5 MB of terminal output: plain lines, SGR colours, truecolour,
# box drawing, CJK and emoji, as a stress for the widgets.
import random
random.seed(15)
words = "alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu".split()
out, size = [], 0
i = 0
while size < 5_000_000:
    i += 1
    k = i % 6
    if k == 0:
        s = f"{i:07d} " + " ".join(random.choice(words) for _ in range(12))
    elif k == 1:
        s = f"\x1b[3{i%8}m{i:07d}\x1b[0m \x1b[1mbold\x1b[0m \x1b[4munder\x1b[0m " + " ".join(random.choice(words) for _ in range(8))
    elif k == 2:
        r, g, b = (i * 7) % 256, (i * 13) % 256, (i * 29) % 256
        s = f"\x1b[38;2;{r};{g};{b}m{i:07d} truecolour ████████\x1b[0m"
    elif k == 3:
        s = f"│ {i:07d} ├──────┼──────┤ ╭─╮ ╰─╯ ┃"
    elif k == 4:
        s = f"{i:07d} 日本語のテキスト 中文 한국어 ✓ ✗ → ←"
    else:
        s = f"{i:07d} emoji 🙂 🚀 👍🏽 🇮🇳 done"
    out.append(s)
    size += len(s.encode()) + 1
print("\n".join(out))
