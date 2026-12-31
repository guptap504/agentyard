package markdown

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/egoist/mygo/internal/l10n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
)

const (
	// imageLoadWorkers caps concurrent LoadImage calls per Options, matching
	// ui/netimage's worker count.
	imageLoadWorkers = 6
	// imageCacheLimit bounds pixels kept from LoadImage per Options, matching
	// ui/netimage's memory limit.
	imageCacheLimit = 128 << 20
)

// imageEntry is an image loading or loaded, and the views showing it,
// which follow it. set tells that SetImage gave it, which a load still
// running doesn't replace and LRU eviction doesn't drop. dead tells that
// the entry was removed from imageCache.entries.
type imageEntry struct {
	url      string
	src      ui.ImageSource
	size     int64
	used     uint64
	done     bool
	set      bool
	queued   bool
	inFlight bool
	dead     bool
	load     func(context.Context, string) (ui.ImageSource, error)
	cancel   context.CancelFunc
	qPrev    *imageEntry
	qNext    *imageEntry
	next     int
	views    map[int]func(ui.ImageSource)
}

// imageCache holds loaded and in-flight images for one Options, bounding
// concurrent LoadImage calls and memory kept for unreferenced images.
type imageCache struct {
	mu      sync.Mutex
	entries map[string]*imageEntry
	qHead   *imageEntry
	qTail   *imageEntry
	running int
	held    int64
	tick    uint64
	// limit and workers default to imageCacheLimit and imageLoadWorkers when <= 0;
	// tests may set smaller values.
	limit   int64
	workers int
}

func (c *imageCache) maxWorkers() int {
	if c.workers > 0 {
		return c.workers
	}
	return imageLoadWorkers
}

func (c *imageCache) maxBytes() int64 {
	if c.limit > 0 {
		return c.limit
	}
	return imageCacheLimit
}

func (c *imageCache) enqueueLocked(e *imageEntry) {
	if e.queued {
		return
	}
	e.queued = true
	e.qPrev = c.qTail
	e.qNext = nil
	if c.qTail != nil {
		c.qTail.qNext = e
	} else {
		c.qHead = e
	}
	c.qTail = e
}

func (c *imageCache) removeQueuedLocked(e *imageEntry) {
	if !e.queued {
		return
	}
	if e.qPrev != nil {
		e.qPrev.qNext = e.qNext
	} else {
		c.qHead = e.qNext
	}
	if e.qNext != nil {
		e.qNext.qPrev = e.qPrev
	} else {
		c.qTail = e.qPrev
	}
	e.qPrev = nil
	e.qNext = nil
	e.queued = false
}

func (c *imageCache) dequeueLocked() *imageEntry {
	e := c.qHead
	if e == nil {
		return nil
	}
	c.removeQueuedLocked(e)
	return e
}

func (c *imageCache) startLocked() {
	for c.running < c.maxWorkers() && c.qHead != nil {
		e := c.dequeueLocked()
		if e.dead || e.set {
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		e.inFlight = true
		e.cancel = cancel
		load := e.load
		e.load = nil
		url := e.url
		c.running++
		go c.runLoad(e, ctx, cancel, load, url)
	}
}

func (c *imageCache) runLoad(e *imageEntry, ctx context.Context, cancel context.CancelFunc, load func(context.Context, string) (ui.ImageSource, error), url string) {
	defer cancel()
	src, err := load(ctx, url)
	if err != nil {
		src = nil
	}

	c.mu.Lock()
	c.running--
	e.inFlight = false
	e.cancel = nil
	var notify []func(ui.ImageSource)
	if !e.dead && !e.set {
		if ctx.Err() != nil {
			// Canceled while running: discard without caching.
			e.dead = true
			if c.entries[e.url] == e {
				delete(c.entries, e.url)
			}
		} else {
			e.src = src
			e.done = true
			if src != nil {
				e.size = imageSourceSize(src)
				c.held += e.size
				c.tick++
				e.used = c.tick
				c.evictLocked()
			} else if len(e.views) == 0 {
				e.dead = true
				if c.entries[e.url] == e {
					delete(c.entries, e.url)
				}
			}
			if len(e.views) > 0 {
				notify = make([]func(ui.ImageSource), 0, len(e.views))
				for _, v := range e.views {
					notify = append(notify, v)
				}
			}
		}
	}
	c.startLocked()
	c.mu.Unlock()

	for _, v := range notify {
		v(src)
	}
}

// evictLocked drops the least-recently-used unreferenced LoadImage entries
// until c.held is within c.maxBytes(). Entries shown by a mounted view or
// populated by SetImage are not evicted.
func (c *imageCache) evictLocked() {
	limit := c.maxBytes()
	if c.held <= limit {
		return
	}
	var evictable []*imageEntry
	for _, e := range c.entries {
		if !e.set && e.done && e.src != nil && len(e.views) == 0 {
			evictable = append(evictable, e)
		}
	}
	slices.SortFunc(evictable, func(a, b *imageEntry) int {
		return cmp.Compare(a.used, b.used)
	})
	for _, e := range evictable {
		if c.held <= limit {
			break
		}
		c.held -= e.size
		e.dead = true
		delete(c.entries, e.url)
	}
}

type imageLease struct {
	e        *imageEntry
	id       int
	released bool
}

func (c *imageCache) leaveLocked(e *imageEntry, id int) (cancel context.CancelFunc, needEvict bool) {
	delete(e.views, id)
	if len(e.views) > 0 || e.dead {
		return nil, false
	}
	switch {
	case !e.done && !e.set:
		// No view waits for this load or placeholder any more.
		e.dead = true
		e.load = nil
		c.removeQueuedLocked(e)
		cancel = e.cancel
		e.cancel = nil
		if c.entries[e.url] == e {
			delete(c.entries, e.url)
		}
	case e.done && e.src == nil && !e.set:
		// Failed load with no remaining views: let a future view try again.
		e.dead = true
		if c.entries[e.url] == e {
			delete(c.entries, e.url)
		}
	case e.done && e.src != nil && !e.set:
		c.tick++
		e.used = c.tick
		needEvict = true
	}
	return cancel, needEvict
}

func (c *imageCache) leave(e *imageEntry, id int) {
	c.mu.Lock()
	cancel, needEvict := c.leaveLocked(e, id)
	if needEvict {
		c.evictLocked()
	}
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// leaveBatch detaches leases together under one lock so queued entries are
// removed before any in-flight load's context is canceled.
func (c *imageCache) leaveBatch(leases []*imageLease) {
	if len(leases) == 0 {
		return
	}
	c.mu.Lock()
	var cancels []context.CancelFunc
	needEvict := false
	for _, l := range leases {
		cancel, evict := c.leaveLocked(l.e, l.id)
		if cancel != nil {
			cancels = append(cancels, cancel)
		}
		if evict {
			needEvict = true
		}
	}
	if needEvict {
		c.evictLocked()
	}
	c.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (c *imageCache) clear() {
	c.mu.Lock()
	var cancels []context.CancelFunc
	for url, e := range c.entries {
		e.dead = true
		e.load = nil
		if e.cancel != nil {
			cancels = append(cancels, e.cancel)
			e.cancel = nil
		}
		e.queued = false
		e.qPrev = nil
		e.qNext = nil
		delete(c.entries, url)
	}
	c.qHead = nil
	c.qTail = nil
	c.held = 0
	c.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// SetImage gives the views that share o the image at url, decoded by the
// app, as one it fetched with its own authorization or keeps in a cache
// of its own: a view made after shows it at once, even without
// LoadImage, and one showing it or waiting for it shows it next. A load
// LoadImage started for url is canceled and doesn't replace it when it
// ends. A nil src forgets the image, so that views made after load it
// again with LoadImage. An empty url does nothing. Safe from any
// goroutine.
func (o *Options) SetImage(url string, src ui.ImageSource) {
	if url == "" {
		return
	}
	c := &o.images
	c.mu.Lock()
	if src == nil {
		var cancel context.CancelFunc
		if e := c.entries[url]; e != nil {
			delete(c.entries, url)
			if !e.set && e.src != nil {
				c.held -= e.size
			}
			e.dead = true
			e.load = nil
			c.removeQueuedLocked(e)
			cancel = e.cancel
			e.cancel = nil
		}
		c.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return
	}
	e := c.entries[url]
	if e == nil {
		if c.entries == nil {
			c.entries = map[string]*imageEntry{}
		}
		c.entries[url] = &imageEntry{url: url, src: src, done: true, set: true}
		c.mu.Unlock()
		return
	}
	if !e.set && e.src != nil {
		c.held -= e.size
		e.size = 0
	}
	c.removeQueuedLocked(e)
	e.load = nil
	cancel := e.cancel
	e.cancel = nil
	e.src, e.done, e.set = src, true, true
	notify := make([]func(ui.ImageSource), 0, len(e.views))
	for _, v := range e.views {
		notify = append(notify, v)
	}
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	for _, v := range notify {
		v(src)
	}
}

// ClearImages forgets every image cached in o and cancels loads still
// running or queued: views made after load them again with LoadImage.
// Safe from any goroutine.
func (o *Options) ClearImages() {
	o.images.clear()
}

// imageRef is an image of a paragraph of images.
type imageRef struct {
	dest, alt, title string
	pending          bool
}

// FileImages returns a LoadImage for the files inside directory dir:
// relative paths to PNG, JPEG, GIF and SVG files. URLs with a scheme,
// absolute paths, and paths or symbolic links that leave dir do not
// load.
func FileImages(dir string) func(ctx context.Context, url string) (ui.ImageSource, error) {
	return func(ctx context.Context, url string) (ui.ImageSource, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if url == "" || strings.Contains(url, "://") ||
			hasPrefixFold(url, "data:") || hasPrefixFold(url, "file:") {
			return nil, os.ErrNotExist
		}
		path := filepath.FromSlash(url)
		root, err := os.OpenRoot(dir)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		data, err := root.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if strings.EqualFold(filepath.Ext(path), ".svg") {
			return ui.ParseSVG(data)
		}
		return ui.DecodeBitmap(data)
	}
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// imageOf returns the image that inline k of in is.
func imageOf(in []parser.Inline, k int) imageRef {
	n := &in[k]
	return imageRef{dest: n.Dest, alt: parser.PlainText(in[k+1 : n.Next]), title: n.Title, pending: n.Pending}
}

// syncImages makes the images of a paragraph of images alone follow it.
func (st *viewState) syncImages(r *blockRow, j int) {
	in := st.doc.Inlines(j)
	var refs []imageRef
	for k := 0; k < len(in); k = in[k].Next {
		if in[k].Kind == parser.Image {
			refs = append(refs, imageOf(in, k))
		}
	}
	if r.imgs == nil {
		r.imgs = ui.NewSignalFunc(refs, slices.Equal)
		return
	}
	r.imgs.Set(refs)
}

// image returns a signal of the image at url, nil until it loaded,
// loading it the first time.
func (st *viewState) image(c *ui.Context, r *blockRow, url string) ui.Reader[ui.ImageSource] {
	o := st.o
	if url == "" {
		return ui.NewSignal[ui.ImageSource](nil)
	}
	cache := &o.images
	cache.mu.Lock()
	e := cache.entries[url]
	if e == nil {
		if cache.entries == nil {
			cache.entries = map[string]*imageEntry{}
		}
		e = &imageEntry{url: url}
		cache.entries[url] = e
		if o.LoadImage != nil {
			e.load = o.LoadImage
			cache.enqueueLocked(e)
		}
	}
	cache.tick++
	e.used = cache.tick
	out := ui.NewSignal(e.src)
	alive := true
	if e.views == nil {
		e.views = map[int]func(ui.ImageSource){}
	}
	id := e.next
	e.next++
	e.views[id] = func(src ui.ImageSource) {
		c.Post(func() {
			if alive {
				out.Set(src)
			}
		})
	}
	cache.startLocked()
	cache.mu.Unlock()
	lease := &imageLease{e: e, id: id}
	if st.imgLeases == nil {
		st.imgLeases = map[*imageLease]struct{}{}
	}
	st.imgLeases[lease] = struct{}{}
	if r != nil {
		r.imgLeases = append(r.imgLeases, lease)
	}
	ui.OnCleanup(func() {
		alive = false
		if lease.released {
			return
		}
		lease.released = true
		delete(st.imgLeases, lease)
		cache.leave(e, id)
	})
	return out
}

func (st *viewState) leaveAllImages() {
	if len(st.imgLeases) == 0 {
		return
	}
	leases := make([]*imageLease, 0, len(st.imgLeases))
	for l := range st.imgLeases {
		if !l.released {
			l.released = true
			leases = append(leases, l)
		}
	}
	clear(st.imgLeases)
	st.o.images.leaveBatch(leases)
}

func (st *viewState) releaseRowImages(rows []*blockRow) {
	var leases []*imageLease
	var walk func(r *blockRow)
	walk = func(r *blockRow) {
		for _, l := range r.imgLeases {
			if !l.released {
				l.released = true
				delete(st.imgLeases, l)
				leases = append(leases, l)
			}
		}
		r.imgLeases = nil
		for _, child := range r.kidMap {
			walk(child)
		}
	}
	for _, r := range rows {
		walk(r)
	}
	st.o.images.leaveBatch(leases)
}

// images makes a paragraph of images alone: each as large as it is, at
// most as wide as the view, its description showing until it loads.
func (st *viewState) images(c *ui.Context, r *blockRow) {
	th := &st.th
	label := l10n.In(c.Locale()).Image()
	ui.Column().Style(style.Gap(th.em(0.5)), style.Align(style.Start)).Children(func() {
		ui.For(r.imgs, func(ref imageRef) imageRef { return ref }, func(ref imageRef) {
			var src ui.Reader[ui.ImageSource]
			if !ref.pending {
				src = st.image(c, r, ref.dest)
			}
			ui.Show(func() bool { return src != nil && src.Get() != nil }, func() {
				// It follows the image SetImage gives in its place.
				shown := func() ui.ImageSource {
					if v := src.Get(); v != nil {
						return v
					}
					return src.Peek()
				}
				img := ui.Image(shown).Fit(ui.Contain)
				img.Style(style.MaxWidth(style.Percent(100)), style.Radius(th.em(0.3)), style.Dynamic(func() style.Attr {
					if w, h := imageSize(shown()); w > 0 && h > 0 {
						// Narrowed to the view, it keeps its shape: its
						// height follows its width, as CSS's height: auto.
						return style.Of(style.Height(style.Auto), style.AspectRatio(w/h))
					}
					return style.Of()
				})).Label(ref.alt)
				if ref.title != "" {
					img.Tooltip(ref.title)
				}
			}, func() {
				text := ref.alt
				if text == "" {
					text = label
				}
				ui.Row().Style(style.Padding(th.em(0.5), th.em(0.75)), style.Radius(th.em(0.3)), style.Background(th.CodeBackground)).
					Role(ui.RoleImage).Label(ref.alt).Children(func() {
					st.noteImage(ui.Text(text).Style(style.TextColor(th.Muted), style.FontSize(th.em(0.875))), r, ref)
				})
			})
		})
	})
}

// imageSize returns the size of an image's picture, 0 when not known.
func imageSize(src ui.ImageSource) (w, h float32) {
	switch s := src.(type) {
	case *ui.Bitmap:
		iw, ih := s.Size()
		return float32(iw), float32(ih)
	case *ui.SVG:
		return s.Size()
	}
	return 0, 0
}

// imageSourceSize estimates the memory held by src, in bytes.
func imageSourceSize(src ui.ImageSource) int64 {
	switch s := src.(type) {
	case *ui.Bitmap:
		w, h := s.Size()
		if n := int64(w) * int64(h) * 4; n > 0 {
			return n
		}
	case *ui.SVG:
		w, h := s.Size()
		if n := int64(w) * int64(h) * 4; n > 0 {
			return min(n, 64<<10)
		}
	}
	return 1024
}
