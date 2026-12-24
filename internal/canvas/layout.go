package canvas

// Layout: shapes a write adds without x and y are placed here, so that a
// model can describe a diagram (boxes, the arrows between them, frames
// around groups) and never do geometry. It is a small layered layout
// (Sugiyama's method, simplified): break cycles, put each shape on the
// layer after the shapes it comes from, order each layer to cross few
// arrows, then line the shapes up with their neighbours. A frame whose
// shapes are being placed is laid out the same way inside, and placed as
// one box outside. Shapes no arrow joins go in a grid under the rest.

import (
	"cmp"
	"math"
	"slices"
	"sort"
)

// Spacing, in canvas pixels.
const (
	layerGap = 90.0  // between layers (more when arrows there have labels)
	nodeGap  = 60.0  // between shapes in a layer
	framePad = 40.0  // inside a frame, around what's in it
	blockGap = 100.0 // between what was on the canvas and what's added
	dummyW   = 20.0  // the room a long arrow takes in a layer it crosses
	gridGap  = 40.0  // between shapes in the grid of unconnected ones
	nearGap  = 80.0  // a shape placed beside the one it's joined to
	// maxDummies is the most places that the long arrows of a diagram take in
	// the layers they cross. With more, they take none.
	maxDummies = 20_000
	labelRoom  = 40.0 // around an arrow's label, between layers
)

// lnode is a box to place: a shape, a frame of shapes, or the place a
// long arrow passes through a layer (dummy).
type lnode struct {
	w, h  float64
	x, y  float64 // top-left, once placed
	dummy bool
	layer int
}

type ledge struct {
	from, to int
	label    float64 // the label's extent along the layout's direction
}

// layout fills in x and y (and a frame's w and h) for the shapes in add
// that have neither, in direction dir.
func (ed *editor) layout(add []Shape, dir string) error {
	idx := map[string]int{}
	for i, sh := range add {
		if sh.ID != "" {
			idx[sh.ID] = i
		}
	}
	free := func(sh Shape) bool {
		return sh.X == nil && sh.Y == nil && sh.Type != "arrow" && sh.Type != "line"
	}
	// What's fixed: shapes the caller placed, and (below) those placed
	// beside one; the rest get places relative to their block first.
	ed.fixed = map[int]bool{}
	for i, sh := range add {
		ed.fixed[i] = !free(sh)
	}
	defer func() { ed.fixed = nil }()
	// Who's in which frame: a free frame's shapes are placed inside it.
	members := map[string][]int{} // frame id → indices in add
	var top []int                 // free shapes not in a free frame
	for i, sh := range add {
		if !free(sh) {
			continue
		}
		if f := val(sh.Frame, ""); f != "" && sh.Type != "frame" {
			members[f] = append(members[f], i)
			continue
		}
		top = append(top, i)
	}
	freeFrame := func(id string) bool {
		i, ok := idx[id]
		return ok && free(add[i]) && add[i].Type == "frame"
	}
	// The members of a frame that's placed already (given x and y, or on
	// the canvas) go inside it, under what's there.
	for f, ms := range members {
		if freeFrame(f) {
			continue
		}
		if err := ed.layoutInto(add, ms, f, dir); err != nil {
			return err
		}
	}
	if len(top) == 0 {
		return nil
	}

	// Each free frame is one box outside: lay out its shapes first.
	inner := map[int][]int{} // the frame's index in add → its members
	for _, i := range top {
		if add[i].Type == "frame" {
			inner[i] = members[add[i].ID]
		}
	}
	type framed struct{ w, h float64 }
	sizes := map[int]framed{}
	for fi, ms := range inner {
		if len(ms) == 0 {
			w, h := shapeSize(add[fi])
			sizes[fi] = framed{w, h}
			continue
		}
		d := or(add[fi].dir, dir)
		nodes, edges := graph(add, ms, d)
		w, h := arrange(nodes, edges, d)
		for k, i := range ms {
			add[i].X, add[i].Y = ptr(nodes[k].x+framePad), ptr(nodes[k].y+framePad)
		}
		fw, fh := w+2*framePad, h+2*framePad
		if add[fi].W != nil {
			fw = max(fw, *add[fi].W)
		}
		if add[fi].H != nil {
			fh = max(fh, *add[fi].H)
		}
		sizes[fi] = framed{fw, fh}
	}

	// Outside, a frame's members stand for it: an arrow to one of them
	// is an arrow to the frame.
	stand := map[string]string{}
	for fi, ms := range inner {
		for _, i := range ms {
			stand[add[i].ID] = add[fi].ID
		}
	}
	nodes, edges := graphWith(add, top, dir, stand, func(i int) (float64, float64) {
		if sz, ok := sizes[i]; ok {
			return sz.w, sz.h
		}
		return sizeOf(add[i])
	})

	// A shape joined only to shapes already placed goes beside one of
	// them, not in the new block.
	joined := map[int]bool{}
	for _, e := range edges {
		joined[e.from], joined[e.to] = true, true
	}
	var block []int // positions in top
	for k, i := range top {
		if !joined[k] && add[i].Type != "frame" {
			if x, y, ok := ed.beside(add, i, idx); ok {
				add[i].X, add[i].Y = &x, &y
				ed.fixed[i] = true
				continue
			}
		}
		block = append(block, k)
	}
	if len(block) < len(top) {
		var keep []int
		for _, k := range block {
			keep = append(keep, top[k])
		}
		top = keep
		nodes, edges = graphWith(add, top, dir, stand, func(i int) (float64, float64) {
			if sz, ok := sizes[i]; ok {
				return sz.w, sz.h
			}
			return sizeOf(add[i])
		})
		if len(top) == 0 {
			return nil
		}
	}
	arrange(nodes, edges, dir)

	// The block goes under what's on the canvas, and what's added at a
	// place of its own.
	ox, oy := 0.0, 0.0
	if minX, _, _, maxY, ok := ed.taken(add); ok {
		ox, oy = minX, maxY+blockGap
	}
	for k, i := range top {
		x, y := nodes[k].x+ox, nodes[k].y+oy
		add[i].X, add[i].Y = ptr(x), ptr(y)
		if sz, ok := sizes[i]; ok {
			add[i].W, add[i].H = ptr(sz.w), ptr(sz.h)
			for _, m := range inner[i] {
				add[m].X, add[m].Y = ptr(*add[m].X+x), ptr(*add[m].Y+y)
			}
		}
	}
	return nil
}

// layoutInto places frame f's new shapes ms inside it (it's on the canvas
// or added with x and y), under what's in it, and grows the frame to fit.
func (ed *editor) layoutInto(add []Shape, ms []int, f, dir string) error {
	idx := map[string]int{}
	for i, sh := range add {
		idx[sh.ID] = i
	}
	nodes, edges := graph(add, ms, dir)
	w, h := arrange(nodes, edges, dir)
	var fx, fy, fw, fh float64
	var el Element
	if i, ok := idx[f]; ok && add[i].Type == "frame" {
		fx, fy = val(add[i].X, 0), val(add[i].Y, 0)
		fw, fh = shapeSize(add[i])
	} else if e, ok := ed.s.Get(f); ok && e.Type() == "frame" {
		el = e
		fx, fy, fw, fh = e.num("x"), e.num("y"), e.num("width"), e.num("height")
	} else {
		return nil // add reports the missing frame
	}
	y0 := fy + framePad
	for _, e := range ed.s.Live() {
		if e.str("frameId") == f && e.Type() != "arrow" && e.Type() != "line" {
			y0 = max(y0, e.num("y")+e.num("height")+nodeGap)
		}
	}
	for k, i := range ms {
		add[i].X, add[i].Y = ptr(fx+framePad+nodes[k].x), ptr(y0+nodes[k].y)
	}
	nw, nh := max(fw, w+2*framePad), max(fh, y0-fy+h+framePad)
	if el != nil {
		if nw != fw || nh != fh {
			el["width"], el["height"] = nw, nh
			ed.touch(el)
		}
		return nil
	}
	i := idx[f]
	add[i].W, add[i].H = ptr(nw), ptr(nh)
	return nil
}

// sizeOf is the box a new shape takes.
func sizeOf(sh Shape) (float64, float64) {
	if sh.Type == "text" {
		return textSize(val(sh.Text, ""), val(sh.Size, defaultFont))
	}
	return shapeSize(sh)
}

// graph is the shapes at add[ms] as boxes, and the arrows in add between
// two of them.
func graph(add []Shape, ms []int, dir string) ([]*lnode, []ledge) {
	return graphWith(add, ms, dir, nil, func(i int) (float64, float64) { return sizeOf(add[i]) })
}

// graphWith is graph, with stand naming the box that stands for a shape
// that isn't one of ms (a frame's member is its frame).
func graphWith(add []Shape, ms []int, dir string, stand map[string]string, size func(int) (float64, float64)) ([]*lnode, []ledge) {
	at := map[string]int{}
	nodes := make([]*lnode, len(ms))
	for k, i := range ms {
		w, h := size(i)
		nodes[k] = &lnode{w: w, h: h}
		at[add[i].ID] = k
	}
	find := func(id string) (int, bool) {
		if k, ok := at[id]; ok {
			return k, true
		}
		if s, ok := stand[id]; ok {
			k, ok := at[s]
			return k, ok
		}
		return 0, false
	}
	var edges []ledge
	for _, sh := range add {
		if sh.Type != "arrow" {
			continue
		}
		a, ok1 := find(val(sh.From, ""))
		b, ok2 := find(val(sh.To, ""))
		if !ok1 || !ok2 || a == b {
			continue
		}
		e := ledge{from: a, to: b}
		if t := val(sh.Text, ""); t != "" {
			w, h := textSize(t, val(sh.Size, defaultFont))
			e.label = h
			if dir == "right" || dir == "left" {
				e.label = w
			}
		}
		edges = append(edges, e)
	}
	return nodes, edges
}

// arrange places nodes along edges, in direction dir, from (0,0); it
// returns the size of what it placed.
func arrange(nodes []*lnode, edges []ledge, dir string) (w, h float64) {
	across := dir == "right" || dir == "left"
	if across { // lay out top to bottom, then turn it
		for _, n := range nodes {
			n.w, n.h = n.h, n.w
		}
	}
	deg := make([]int, len(nodes))
	for _, e := range edges {
		deg[e.from]++
		deg[e.to]++
	}
	var conn, alone []int
	for i := range nodes {
		if deg[i] > 0 {
			conn = append(conn, i)
		} else {
			alone = append(alone, i)
		}
	}
	mw, mh := layered(nodes, conn, edges)
	if dir == "up" || dir == "left" {
		for _, i := range conn {
			nodes[i].y = mh - nodes[i].y - nodes[i].h
		}
	}
	if across {
		for _, n := range nodes {
			n.w, n.h = n.h, n.w
			n.x, n.y = n.y, n.x
		}
		mw, mh = mh, mw
	}
	// The unconnected ones: a grid under the rest.
	if len(alone) > 0 {
		cols := int(math.Ceil(math.Sqrt(float64(len(alone)))))
		if len(conn) > 0 {
			cols = max(cols, int(mw/(160+gridGap)))
		}
		y0 := 0.0
		if len(conn) > 0 {
			y0 = mh + layerGap
		}
		x, y, rowH := 0.0, y0, 0.0
		for k, i := range alone {
			if k > 0 && k%cols == 0 {
				x, y, rowH = 0, y+rowH+gridGap, 0
			}
			n := nodes[i]
			n.x, n.y = x, y
			x += n.w + gridGap
			rowH = max(rowH, n.h)
			mw = max(mw, x-gridGap)
		}
		mh = max(mh, y+rowH)
	}
	return mw, mh
}

// layered places the nodes at ids, joined by edges (indices into nodes),
// top to bottom; it returns the size.
func layered(nodes []*lnode, ids []int, edges []ledge) (float64, float64) {
	if len(ids) == 0 {
		return 0, 0
	}
	in := map[int]bool{}
	for _, i := range ids {
		in[i] = true
	}
	// Edges as a DAG: one that closes a cycle (found depth first, in the
	// order the shapes came) is turned round, for the layering only.
	out := map[int][]int{}
	var es []ledge
	for _, e := range edges {
		if in[e.from] && in[e.to] {
			out[e.from] = append(out[e.from], len(es))
			es = append(es, e)
		}
	}
	state := map[int]int{} // 1: on the stack, 2: done
	var dfs func(v int)
	dfs = func(v int) {
		state[v] = 1
		for _, k := range out[v] {
			w := es[k].to
			switch state[w] {
			case 1:
				es[k].from, es[k].to = es[k].to, es[k].from
			case 0:
				dfs(w)
			}
		}
		state[v] = 2
	}
	for _, i := range ids {
		if state[i] == 0 {
			dfs(i)
		}
	}
	preds, succs := map[int][]int{}, map[int][]int{}
	for _, e := range es {
		succs[e.from] = append(succs[e.from], e.to)
		preds[e.to] = append(preds[e.to], e.from)
	}
	// Longest path from the sources, in a topological order.
	layer := map[int]int{}
	indeg := map[int]int{}
	for _, e := range es {
		indeg[e.to]++
	}
	var queue, topo []int
	for _, i := range ids {
		if indeg[i] == 0 {
			queue = append(queue, i)
		}
	}
	for len(queue) > 0 {
		v := queue[0]
		queue = queue[1:]
		topo = append(topo, v)
		for _, w := range succs[v] {
			layer[w] = max(layer[w], layer[v]+1)
			if indeg[w]--; indeg[w] == 0 {
				queue = append(queue, w)
			}
		}
	}
	// A source sits just above the first shape it leads to, not at the top.
	for k := len(topo) - 1; k >= 0; k-- {
		v := topo[k]
		if len(preds[v]) == 0 && len(succs[v]) > 0 {
			m := math.MaxInt
			for _, w := range succs[v] {
				m = min(m, layer[w])
			}
			layer[v] = m - 1
		}
	}
	nl := 0
	for _, i := range ids {
		nodes[i].layer = layer[i]
		nl = max(nl, layer[i]+1)
	}
	// A long arrow passes through the layers between its ends as dummies,
	// so the ordering keeps it clear of other shapes.
	all := slices.Clone(ids)
	type link struct{ a, b int }
	var links []link
	gapOf := make([]float64, nl)
	long := 0
	for _, e := range es {
		long += max(0, layer[e.to]-layer[e.from]-1)
	}
	for _, e := range es {
		a, b := e.from, e.to
		for l := layer[a]; l < layer[b]; l++ {
			gapOf[l] = max(gapOf[l], e.label)
		}
		if long > maxDummies && layer[b]-layer[a] > 1 {
			continue // it crosses what it crosses
		}
		prev := a
		for l := layer[a] + 1; l < layer[b]; l++ {
			d := len(nodes)
			nodes = append(nodes, &lnode{w: dummyW, dummy: true, layer: l})
			layer[d] = l
			all = append(all, d)
			links = append(links, link{prev, d})
			prev = d
		}
		links = append(links, link{prev, b})
	}
	up, down := map[int][]int{}, map[int][]int{}
	for _, l := range links {
		down[l.a] = append(down[l.a], l.b)
		up[l.b] = append(up[l.b], l.a)
	}
	layers := make([][]int, nl)
	for _, v := range all {
		layers[nodes[v].layer] = append(layers[nodes[v].layer], v)
	}
	// Order: barycentre sweeps, down then up, keeping the order that
	// crosses least.
	pos := map[int]int{}
	setPos := func() {
		for _, l := range layers {
			for k, v := range l {
				pos[v] = k
			}
		}
	}
	setPos()
	crossings := func() int {
		n := 0
		for li := 0; li+1 < nl; li++ {
			var ps [][2]int
			for _, v := range layers[li] {
				for _, w := range down[v] {
					ps = append(ps, [2]int{pos[v], pos[w]})
				}
			}
			n += crossed(ps, len(layers[li+1]))
		}
		return n
	}
	best, bestN := cloneLayers(layers), crossings()
	for sweep := 0; sweep < 8 && bestN > 0; sweep++ {
		order := func(li int, nb map[int][]int) {
			bary := map[int]float64{}
			for _, v := range layers[li] {
				if len(nb[v]) == 0 {
					bary[v] = float64(pos[v])
					continue
				}
				s := 0.0
				for _, w := range nb[v] {
					s += float64(pos[w])
				}
				bary[v] = s / float64(len(nb[v]))
			}
			sort.SliceStable(layers[li], func(a, b int) bool { return bary[layers[li][a]] < bary[layers[li][b]] })
			for k, v := range layers[li] {
				pos[v] = k
			}
		}
		if sweep%2 == 0 {
			for li := 1; li < nl; li++ {
				order(li, up)
			}
		} else {
			for li := nl - 2; li >= 0; li-- {
				order(li, down)
			}
		}
		if n := crossings(); n < bestN {
			best, bestN = cloneLayers(layers), n
		}
	}
	layers = best
	setPos()

	// Layers top to bottom, each as tall as its tallest shape, further
	// apart where arrows between them have labels.
	y := 0.0
	for li, l := range layers {
		lh := 0.0
		for _, v := range l {
			lh = max(lh, nodes[v].h)
		}
		for _, v := range l {
			nodes[v].y = y + (lh-nodes[v].h)/2
		}
		gap := layerGap
		if li < len(gapOf) && gapOf[li] > 0 {
			gap = max(gap, gapOf[li]+2*labelRoom)
		}
		y += lh + gap
	}
	height := y - layerGap
	if nl > 0 && gapOf[nl-1] > 0 {
		height = y - max(layerGap, gapOf[nl-1]+2*labelRoom)
	}

	// Across: packed, then each shape pulled towards the middle of its
	// neighbours above (going down) or below (going up), as far as the
	// shapes beside it allow.
	for _, l := range layers {
		x := 0.0
		for _, v := range l {
			nodes[v].x = x
			x += nodes[v].w + nodeGap
		}
	}
	centre := func(v int) float64 { return nodes[v].x + nodes[v].w/2 }
	align := func(l []int, nb func(v int) []int) {
		want := make([]float64, len(l))
		for k, v := range l {
			ns := nb(v)
			if len(ns) == 0 {
				want[k] = nodes[v].x
				continue
			}
			cs := make([]float64, len(ns))
			for j, w := range ns {
				cs[j] = centre(w)
			}
			sort.Float64s(cs)
			m := cs[len(cs)/2]
			if len(cs)%2 == 0 {
				m = (cs[len(cs)/2-1] + m) / 2
			}
			want[k] = m - nodes[v].w/2
		}
		// As close to want as the gaps allow: the mean of packing from
		// the left and from the right, both of which keep the gaps.
		lx := make([]float64, len(l))
		rx := make([]float64, len(l))
		for k := range l {
			lx[k] = want[k]
			if k > 0 {
				lx[k] = max(lx[k], lx[k-1]+nodes[l[k-1]].w+nodeGap)
			}
		}
		for k := len(l) - 1; k >= 0; k-- {
			rx[k] = want[k]
			if k < len(l)-1 {
				rx[k] = min(rx[k], rx[k+1]-nodes[l[k]].w-nodeGap)
			}
		}
		for k, v := range l {
			nodes[v].x = (lx[k] + rx[k]) / 2
		}
	}
	both := func(v int) []int { return append(slices.Clone(up[v]), down[v]...) }
	for it := 0; it < 4; it++ {
		for li := 1; li < nl; li++ {
			align(layers[li], func(v int) []int { return up[v] })
		}
		for li := nl - 2; li >= 0; li-- {
			align(layers[li], func(v int) []int { return down[v] })
		}
	}
	for li := 0; li < nl; li++ {
		align(layers[li], both)
	}
	minX, maxX := math.Inf(1), math.Inf(-1)
	for _, l := range layers {
		for _, v := range l {
			minX, maxX = min(minX, nodes[v].x), max(maxX, nodes[v].x+nodes[v].w)
		}
	}
	for _, l := range layers {
		for _, v := range l {
			nodes[v].x -= minX
		}
	}
	return maxX - minX, height
}

// crossed counts the pairs of arrows that cross, each from a place in one
// layer to a place in the next, which has n.
func crossed(ps [][2]int, n int) int {
	slices.SortFunc(ps, func(a, b [2]int) int { return cmp.Or(cmp.Compare(a[0], b[0]), cmp.Compare(a[1], b[1])) })
	seen := make([]int, n+1) // a Fenwick tree of the ends so far
	c := 0
	for k, p := range ps {
		c += k // those before it, but for the ones that end at its place or left of it
		for i := p[1] + 1; i > 0; i -= i & -i {
			c -= seen[i]
		}
		for i := p[1] + 1; i <= n; i += i & -i {
			seen[i]++
		}
	}
	return c
}

func cloneLayers(ls [][]int) [][]int {
	out := make([][]int, len(ls))
	for i, l := range ls {
		out[i] = slices.Clone(l)
	}
	return out
}

// taken is the box around what's on the canvas and the shapes being
// added at places of their own.
func (ed *editor) taken(add []Shape) (minX, minY, maxX, maxY float64, ok bool) {
	minX, minY, maxX, maxY, ok = bounds(ed.s.Live())
	if !ok {
		minX, minY, maxX, maxY = math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	}
	for i, sh := range add {
		if !ed.fixed[i] || sh.X == nil || sh.Y == nil || sh.Type == "arrow" || sh.Type == "line" {
			continue
		}
		w, h := sizeOf(sh)
		minX, minY, maxX, maxY = min(minX, *sh.X), min(minY, *sh.Y), max(maxX, *sh.X+w), max(maxY, *sh.Y+h)
		ok = true
	}
	return
}

// beside is a free place next to a shape that add[i] has an arrow to or
// from, when every shape it's joined to is placed already.
func (ed *editor) beside(add []Shape, i int, idx map[string]int) (float64, float64, bool) {
	id := add[i].ID
	var anchor []float64 // x, y, w, h
	for _, sh := range add {
		if sh.Type != "arrow" || (val(sh.From, "") != id && val(sh.To, "") != id) {
			continue
		}
		other := val(sh.From, "")
		if other == id {
			other = val(sh.To, "")
		}
		if j, ok := idx[other]; ok {
			if !ed.fixed[j] || add[j].X == nil || add[j].Y == nil {
				return 0, 0, false // joined to one being laid out
			}
			w, h := sizeOf(add[j])
			anchor = []float64{*add[j].X, *add[j].Y, w, h}
		} else if e, ok := ed.s.Get(other); ok && anchor == nil {
			anchor = []float64{e.num("x"), e.num("y"), e.num("width"), e.num("height")}
		}
	}
	if anchor == nil {
		return 0, 0, false
	}
	w, h := sizeOf(add[i])
	ax, ay, aw, ah := anchor[0], anchor[1], anchor[2], anchor[3]
	for _, c := range [][2]float64{
		{ax + aw + nearGap, ay + (ah-h)/2}, // right
		{ax + (aw-w)/2, ay + ah + nearGap}, // below
		{ax - w - nearGap, ay + (ah-h)/2},  // left
		{ax + (aw-w)/2, ay - h - nearGap},  // above
	} {
		if !ed.overlaps(add, c[0], c[1], w, h) {
			return c[0], c[1], true
		}
	}
	return 0, 0, false
}

// overlaps reports whether the box comes within nodeGap/2 of anything on
// the canvas or placed in add.
func (ed *editor) overlaps(add []Shape, x, y, w, h float64) bool {
	g := nodeGap / 2
	hit := func(bx, by, bw, bh float64) bool {
		return x < bx+bw+g && bx < x+w+g && y < by+bh+g && by < y+h+g
	}
	for _, e := range ed.s.Live() {
		switch e.Type() {
		case "arrow", "line", "frame":
			continue
		}
		if e.str("containerId") != "" {
			continue
		}
		if hit(e.num("x"), e.num("y"), e.num("width"), e.num("height")) {
			return true
		}
	}
	for i, sh := range add {
		if !ed.fixed[i] || sh.X == nil || sh.Y == nil || sh.Type == "arrow" || sh.Type == "line" || sh.Type == "frame" {
			continue
		}
		bw, bh := sizeOf(sh)
		if hit(*sh.X, *sh.Y, bw, bh) {
			return true
		}
	}
	return false
}
