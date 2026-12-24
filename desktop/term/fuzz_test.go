package term

import (
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Whatever a program writes, whatever is done to its terminal meanwhile, the
// view lives, and shows what's written once it's over. More with
// AGENTYARD_FUZZ=<steps>.
func TestHandsAgainstTheProgram(t *testing.T) {
	steps := 300
	if n, err := strconv.Atoi(os.Getenv("AGENTYARD_FUZZ")); err == nil {
		steps = n
	}
	quick(t)
	for seed := range uint64(3) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rnd := rand.New(rand.NewPCG(seed, 7))
			f := newFake(t)
			r := start(t, f, nil)
			r.live()
			seqs := []string{red, "\x1b[?1049h", "\x1b[?1049l", "\x1b[2J", "\x1b[H", "\x1b[999;999H", "\x1b[3;1r", "\x1b[r", "\x1bc", "\x1b[?7l", "\x1b[?6h",
				"\x1b[99999S", "\x1b[99999L", "\x1b[99999@", "\x1b[99999X", "\x1b[99999b", "\x1b[?69h\x1b[5;6s", "\x1b]0;", "\x1b\\", "\x07", "\x1b_G", "\x1bPq#0;2;0;0;0!9999~-", "\x1b[?2026h", "\x1b[?2026l",
				"\x1b_Ga=T,U=1,f=24,s=1,v=1,i=9,c=999,r=999;/wAA\x1b\\", "\U0010eeee\u0305\u0305", "\x1b_Ga=d,d=A\x1b\\", "\x1b_Ga=T,f=24,s=99999,v=99999,i=8;/wAA\x1b\\", "\x1b_Ga=T,f=24,s=1,v=1,X=9999,Y=9999,z=-2147483648;/wAA\x1b\\",
				"\u4e2d\u6587", "e" + strings.Repeat("\u0301", 300), "\u202eabc\u202c", "\U0001f468\u200d\U0001f469\u200d\U0001f467", "\xff\xfe", "\t\t\t", "\r\n", strings.Repeat("x", 500), "\x1b]8;;http://x\x1b\\link\x1b]8;;\x1b\\", "\x1b[?1000h\x1b[?1006h", "\x1b[>31u", "\x1b[?2004h", "\x1b[4:3m\x1b[38;2;1;2;3m"}
			for range steps {
				switch rnd.IntN(14) {
				case 0:
					r.tt.Resize(float32(rnd.IntN(1500)), float32(rnd.IntN(900)))
				case 1:
					r.tt.Resize(float32(rnd.IntN(12)), float32(rnd.IntN(12)))
				case 2:
					r.SetTheme(rnd.IntN(2) == 0)
				case 3:
					r.SetFontSize(float32(rnd.IntN(60)))
				case 4:
					r.Find([]string{"", "x", "link", "\u4e2d", "\x1b", strings.Repeat("x", 400)}[rnd.IntN(6)])
				case 5:
					r.FindNext()
					r.FindPrevious()
				case 6:
					r.EndFind()
				case 7:
					r.Paste(seqs[rnd.IntN(len(seqs))])
				case 8:
					r.SetShown(rnd.IntN(2) == 0)
				case 9:
					r.term.ScrollToRow(rnd.IntN(2000) - 100)
				case 10:
					r.tt.Key(0, []ui.Key{ui.KeyUp, ui.KeyEnter, ui.KeyPageUp}[rnd.IntN(3)])
				default:
					var b strings.Builder
					for range 1 + rnd.IntN(30) {
						s := seqs[rnd.IntN(len(seqs))]
						if rnd.IntN(6) == 0 {
							s = s[:rnd.IntN(len(s)+1)] // cut short
						}
						b.WriteString(s)
					}
					f.program(b.String())
				}
				r.frame()
			}
			r.SetShown(true)
			r.EndFind()
			r.SetFontSize(12)
			r.tt.Resize(640, 400)
			f.program("\x18\x1b\\\x1bcalive")
			r.wait("the program's last word", func() bool { r.frame(); return strings.Contains(r.Text(), "alive") })
		})
	}
}
