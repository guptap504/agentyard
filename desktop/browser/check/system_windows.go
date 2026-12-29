//go:build e2e

package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/guptap504/agentyard/desktop/browser"
)

func init() {
	pages["/far"] = head + painted + `<title>…</title><body style="height:9000px"><p>A page to scroll</p><script>shown('far');onscroll=()=>t('at '+Math.round(scrollY))</script>`
	pages["/press"] = head + painted + `<title>…</title><input id=i style="top:20px"><script>shown('press');let was='';onkeydown=e=>was=[e.key,e.code,e.keyCode,e.location].join();onkeyup=e=>t(was+' '+$('i').value);onload=()=>$('i').focus()</script>`
	pages["/drop"] = head + painted + `<title>…</title><body style="height:600px"><script>shown('drop');let n=0;ondragenter=ondragover=e=>{e.preventDefault();n++};ondrop=e=>{e.preventDefault();const f=e.dataTransfer.files[0],l=e.dataTransfer.files.length;f.text().then(s=>t([l,f.name,s,e.clientX,e.clientY,n>1].join()))}</script>`
	pages["/dots"] = head + painted + `<title>…</title><script>setInterval(()=>t([devicePixelRatio,innerWidth,innerHeight].join()),50)</script>`
}

// system is what only Windows has.
func system(u func(string) string, _, dir string) {
	p := open(u("/far"))
	defer func() { do(p.Close) }()
	p.title("a long page", "far")
	time.Sleep(500 * time.Millisecond)
	wheelAt(p, -120, 0, 300, 200)
	p.title("a notch of the wheel scrolls as far as in Chrome", fmt.Sprint("at ", int(100*browser.WheelLines()/3)))
	time.Sleep(300 * time.Millisecond)
	wheelAt(p, 120, 0, 300, 200)
	p.title("and back", "at 0")

	wheelAt(p, 120, control, 300, 200)
	p.told("with Ctrl it asks for a larger page", "zoom", "1")
	wheelAt(p, -120, control, 300, 200)
	p.told("or a smaller one", "zoom", "-1")
	do(func() { p.Load(u("/map")) })
	p.title("load", "map")
	time.Sleep(300 * time.Millisecond)
	wheelAt(p, 120, control, 300, 200)
	p.title("a page that zooms by itself does", "map -100 1")
	time.Sleep(300 * time.Millisecond)
	check("and the app doesn't", func() bool { return p.mark("zoom") == "-1" }, func() string { return p.mark("zoom") })
	do(func() { p.Load(u("/sides")) })
	p.title("load", "sides")
	time.Sleep(300 * time.Millisecond)
	wheelAt(p, -120, shift, 300, 40)
	check("Shift and the wheel scroll sideways", func() bool { return strings.HasPrefix(p.at().Title, "sides 1") }, func() string { return p.at().Title })

	do(func() { p.Load(u("/press")) })
	p.title("load", "press")
	click(p, 60, 35, 0)
	types(p, "aZ;")
	check("letters", func() bool { return strings.HasSuffix(p.at().Title, " aZ;") }, func() string { return p.at().Title })
	stroke(0x27, 0)
	p.title("an arrow is no key of the keypad's", "ArrowRight,ArrowRight,39,0 aZ;")
	stroke('E', control|option, '€')
	check("a letter that AltGr types", func() bool { return strings.HasSuffix(p.at().Title, " aZ;€") }, func() string { return p.at().Title })
	types(p, "\U0001F600")
	stroke(0x10, shift)
	check("an emoji", func() bool { return strings.HasSuffix(p.at().Title, "€\U0001F600") }, func() string { return p.at().Title })
	check("Shift alone is a key", func() bool { return strings.HasPrefix(p.at().Title, "Shift,ShiftLeft,16,1") }, func() string { return p.at().Title })
	stroke(0x73, 0)
	check("F4", func() bool { return strings.HasPrefix(p.at().Title, "F4,F4,115,0") }, func() string { return p.at().Title })

	do(func() { p.Load(u("/drop")) })
	p.title("load", "drop")
	file := filepath.Join(dir, "dröp.txt")
	_ = os.WriteFile(file, []byte("in it"), 0o600)
	time.Sleep(300 * time.Millisecond)
	do(func() { viewOf(p).Drop(100, 120, file) })
	check("a file that's dropped", func() bool { return strings.HasPrefix(p.at().Title, "1,dröp.txt,in it,100,120,true") }, func() string { return p.at().Title })

	do(func() { p.Load(u("/dots")) })
	was := dots()
	for _, d := range []float64{1.5, 1, 2.25, 1.75, was} {
		do(func() { viewOf(p).Rescale(d) })
		up := func(points float64) int { return int(math.Ceil(points*was/d - .01)) }
		p.title(fmt.Sprint("at a scale of ", d), fmt.Sprintf("%v,%d,%d", d, up(800), up(640)))
		time.Sleep(200 * time.Millisecond)
		m := picture(win, filepath.Join(dir, fmt.Sprintf("scale-%v.png", d)))
		check("it fills the window", func() bool { // the page is white, what's around it black in the picture
			r, _, _, _ := m.At(m.Bounds().Dx()-2, m.Bounds().Dy()-2).RGBA()
			return r>>8 == 255
		}, func() string { return fmt.Sprint(m.Bounds()) })
	}
}
