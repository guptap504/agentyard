//go:build linux && !android && (amd64 || arm64 || loong64)

package vulkan

import (
	"testing"

	"github.com/egoist/mygo/internal/scene"
)

type held struct{ holds, releases int }

func (h *held) Hold()    { h.holds++ }
func (h *held) Release() { h.releases++ }

// A picture that another renderer drew into a DMA-BUF is shown in place, and
// one that can't be is asked for its pixels.
func TestBuffer(t *testing.T) {
	node, mods := BufferLayouts()
	if len(mods) == 0 {
		t.Skip("no GPU that imports DMA-BUFs")
	}
	t.Log(node, mods)
	const w, h = 256, 64
	from, err := newRenderer(false)
	if err != nil {
		t.Fatal(err)
	}
	defer from.Release()
	out := &dmabufOutput{r: from, usage: imageUsageColor | imageUsageSampled, mods: map[uint32][]modifier{}}
	for _, m := range mods {
		out.mods[fourccARGB8888] = append(out.mods[fourccARGB8888], modifier{mod: m, planes: 1, maxW: 4096, maxH: 4096})
	}
	sl, err := out.newSlot(w, h, fourccARGB8888)
	if err != nil {
		t.Fatal(err)
	}
	// Red, with a blue right half.
	drawn := &scene.Scene{Width: w, Height: h, Clear: scene.Color{R: 255, A: 255},
		Ops: []scene.Op{{Kind: scene.OpFill, Rect: scene.Rect{X: w / 2, W: w / 2, H: h}, Color: scene.Color{B: 255, A: 255}, Opacity: 1}}}
	if err := from.drawFrame(drawn, nil, false, sl.im, nil); err != nil {
		t.Fatal(err)
	}
	if err := from.waitSlot(from.inUse); err != nil {
		t.Fatal(err)
	}

	o, err := NewOffscreen()
	if err != nil {
		t.Fatal(err)
	}
	defer o.Release()
	hold, asked := &held{}, 0
	img := scene.NewImageRGBA(w, h, nil)
	img.Restore = func() []byte { asked++; return nil }
	pl := sl.buf.Planes[0]
	show := func(id uint64, fd int) []byte {
		img.Surface = &scene.Surface{Format: scene.SurfaceBGRA, DMABUF: &scene.DMABUF{Modifier: sl.buf.Modifier, ID: id, Holder: hold,
			Planes: [2]scene.DMABUFPlane{{FD: fd, Offset: pl.Offset, Stride: pl.Stride}}}}
		img.Changed()
		s := &scene.Scene{Width: w, Height: h, Clear: scene.Color{G: 255, A: 255}}
		s.Ops = []scene.Op{{Kind: scene.OpImage, Rect: scene.Rect{W: w, H: h}, ImageIdx: s.AddImage(img), Src: scene.Rect{W: w, H: h}, Opacity: 1}}
		pix, err := o.Render(s)
		if err != nil {
			t.Fatal(err)
		}
		return pix
	}
	at := func(pix []byte, x int) [4]byte { return [4]byte(pix[(h/2*w+x)*4:]) }
	for range 3 {
		pix := show(1, pl.FD)
		if asked > 0 {
			t.Skip("the driver says it imports DMA-BUFs, but not its own") // Venus
		}
		if l, r := at(pix, 10), at(pix, w-10); l != [4]byte{0, 0, 255, 255} || r != [4]byte{255, 0, 0, 255} {
			t.Fatalf("it shows %v and %v, want red and blue, as BGRA", l, r)
		}
	}
	o.r.waitAll()
	if hold.holds != 3 {
		t.Errorf("held %d times", hold.holds)
	}
	if show(2, -1); asked == 0 {
		t.Error("a file that's none: it isn't asked for its pixels")
	}
}
