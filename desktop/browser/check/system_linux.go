//go:build e2e

package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

func init() {
	pages["/far"] = head + painted + `<title>…</title><body style="height:9000px"><p>A page to scroll</p><script>shown('far');onscroll=()=>t('at '+Math.round(scrollY))</script>`
	pages["/press"] = head + painted + `<title>…</title><input id=i style="top:20px"><script>shown('press');let was='';onkeydown=e=>was=[e.key,e.code,e.keyCode,e.location].join();onkeyup=e=>t(was+' '+$('i').value);onload=()=>$('i').focus()</script>`
	pages["/drop"] = head + painted + `<title>…</title><body style="height:600px"><script>shown('drop');let n=0;ondragenter=ondragover=e=>{e.preventDefault();n++};ondrop=e=>{e.preventDefault();const f=e.dataTransfer.files[0],l=e.dataTransfer.files.length;f.text().then(s=>t([l,f.name,s,e.clientX,e.clientY,n>1].join()))}</script>`
	pages["/dots"] = head + painted + `<title>…</title><script>setInterval(()=>t([devicePixelRatio,innerWidth,innerHeight].join()),50)</script><body style="background:#cde7ff"><p>Sharp letters, and lines of one point:<div style="border:1px solid #000;margin:8px;height:20px"></div>`
	pages["/clip"] = head + painted + `<title>…</title><input id=i style="top:20px"><script>shown('clip');addEventListener('paste',e=>t('pasted '+e.clipboardData.getData('text/plain')+' '+e.clipboardData.getData('text/html')))</script>`
}

// system is what only Linux has.
func system(u func(string) string, _, dir string) {
	p := open(u("/far"))
	defer func() { do(p.Close) }()
	p.title("a long page", "far")
	time.Sleep(500 * time.Millisecond)
	wheelAt(p, -1, 0, 300, 200)
	p.title("a notch of the wheel scrolls as far as in Chrome", "at 120")
	time.Sleep(300 * time.Millisecond)
	wheelAt(p, 1, 0, 300, 200)
	p.title("and back", "at 0")
	wheelAt(p, 1, control, 300, 200)
	p.told("with Ctrl it asks for a larger page", "zoom", "1")
	wheelAt(p, -1, control, 300, 200)
	p.told("or a smaller one", "zoom", "-1")
	do(func() { p.Load(u("/sides")) })
	p.title("load", "sides")
	time.Sleep(300 * time.Millisecond)
	wheelAt(p, -1, shift, 300, 40)
	check("Shift and the wheel scroll sideways", func() bool { return strings.HasPrefix(p.at().Title, "sides 1") }, func() string { return p.at().Title })

	do(func() { p.Load(u("/press")) })
	p.title("load", "press")
	click(p, 60, 35, 0)
	types(p, "aZ;")
	check("letters", func() bool { return strings.HasSuffix(p.at().Title, " aZ;") }, func() string { return p.at().Title })
	stroke(p, named{ui.KeyRight, ui.CodeArrowRight}, 0, "")
	p.title("an arrow is no key of the keypad's", "ArrowRight,ArrowRight,39,0 aZ;")
	stroke(p, named{ui.KeyE, ui.CodeKeyE}, 0, "€")
	p.title("a letter that AltGr types", "€,KeyE,69,0 aZ;€")
	stroke(p, named{ui.KeyUnknown, ui.CodeShiftLeft}, shift, "")
	p.title("Shift alone is a key", "Shift,ShiftLeft,16,1 aZ;€")
	stroke(p, named{ui.KeyF4, ui.CodeF4}, 0, "")
	p.title("F4", "F4,F4,115,0 aZ;€")
	stroke(p, named{ui.Key7, ui.CodeNumpad7}, 0, "7")
	p.title("a key of the keypad's", "7,Numpad7,103,3 aZ;€7")

	dropped(p, u, dir)

	do(func() { p.Load(u("/dots")) })
	was := viewOf(p).Dots()
	var wide, tall float64 // GNOME has the window's title bar in it
	do(func() { wide, tall = sizeOf(p) })
	for _, d := range []float64{1.5, 1, 2.25, 1.75, 1.25, was} {
		do(func() { viewOf(p).Rescale(d) })
		up := func(points float64) int { // to whole points, and Chromium from whole pixels to points again
			return int(math.Round(math.Ceil(math.Ceil(points*was/d-.01)*d) / d))
		}
		p.title(fmt.Sprint("at a scale of ", d), fmt.Sprintf("%v,%d,%d", d, up(wide), up(tall)))
		time.Sleep(200 * time.Millisecond)
		m := picture(win, filepath.Join(dir, fmt.Sprintf("scale-%v.png", d)))
		check("it fills the window", func() bool {
			r, _, _, _ := m.At(m.Bounds().Dx()-1, m.Bounds().Dy()-1).RGBA()
			return r>>8 == 0xcd
		}, func() string { return fmt.Sprint(m.Bounds()) })
	}
}

func dropped(p *seenPage, u func(string) string, dir string) {
	do(func() { p.Load(u("/drop")) })
	p.title("load", "drop")
	file := filepath.Join(dir, "dröp.txt")
	_ = os.WriteFile(file, []byte("in it"), 0o600)
	time.Sleep(300 * time.Millisecond)
	do(func() { viewOf(p).Drop(100, 120, file) })
	p.title("a file that's dropped", "1,dröp.txt,in it,100,120,true")
}
