// Package drive is how an agent uses a page: it reads what's on it as text
// with a number for each thing that can be used, and clicks, types and
// scrolls by those numbers. It speaks the DevTools protocol through whatever
// has the page (Page).
//
// Nothing is kept between calls: a number is Chromium's own for the element
// (backendNodeId), which stays the same as long as the element is there.
package drive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

// Page is a page that can be driven.
type Page interface {
	// Call makes a call of the DevTools protocol. result may be nil.
	Call(ctx context.Context, method string, params, result any) error
}

type m = map[string]any

// ErrGone is for a number whose element isn't on the page anymore.
var ErrGone = errors.New("that isn't on the page anymore: read the page again")

// MaxText is how many bytes of a page an agent gets at once.
const MaxText = 40_000

func cut(s string, from, limit int) string {
	if from < 0 || from > len(s) {
		from = len(s)
	}
	for from < len(s) && !utf8.RuneStart(s[from]) {
		from++
	}
	rest := s[from:]
	if len(rest) <= limit {
		return rest
	}
	for limit > 0 && !utf8.RuneStart(rest[limit]) {
		limit--
	}
	return rest[:limit] + fmt.Sprintf("\n… %d more bytes: read on with from %d", len(rest)-limit, from+limit)
}

// Run evaluates JavaScript and returns its value as JSON; a promise is waited
// for.
func Run(ctx context.Context, p Page, script string) (string, error) {
	v, err := run(ctx, p, script, false)
	if err != nil && strings.HasPrefix(err.Error(), "SyntaxError: await is only valid") {
		// As in a console. It doesn't wait for a promise that's the result.
		v, err = run(ctx, p, script, true)
	}
	if err != nil && strings.HasPrefix(err.Error(), "SyntaxError: Illegal return statement") {
		return run(ctx, p, "(async () => {\n"+script+"\n})()", false)
	}
	return v, err
}

func run(ctx context.Context, p Page, script string, console bool) (string, error) {
	var r struct {
		Result struct {
			Type, Subtype, Description string
			Value                      json.RawMessage
			UnserializableValue        string
		}
		ExceptionDetails *struct {
			Text      string
			Exception struct {
				Description string
				Value       json.RawMessage
			}
		}
	}
	if err := p.Call(ctx, "Runtime.evaluate", m{"expression": script, "returnByValue": true, "awaitPromise": true, "userGesture": true, "replMode": console}, &r); err != nil {
		return "", err
	}
	if x := r.ExceptionDetails; x != nil {
		why := x.Exception.Description
		if why == "" {
			why = strings.TrimSpace(x.Text + " " + string(x.Exception.Value))
		}
		return "", errors.New(cut(why, 0, 2000))
	}
	switch {
	case r.Result.UnserializableValue != "":
		return r.Result.UnserializableValue, nil
	case r.Result.Value != nil:
		// Chromium writes é as \u00e9.
		var b strings.Builder
		var v any
		d := json.NewDecoder(strings.NewReader(string(r.Result.Value)))
		d.UseNumber()
		to := json.NewEncoder(&b)
		to.SetEscapeHTML(false)
		if d.Decode(&v) != nil || to.Encode(v) != nil {
			return cut(string(r.Result.Value), 0, MaxText), nil
		}
		return cut(strings.TrimSpace(b.String()), 0, MaxText), nil
	case r.Result.Description != "":
		return r.Result.Description, nil
	}
	return r.Result.Type, nil // undefined
}

// Text is what the page says, from byte from on.
func Text(ctx context.Context, p Page, from int) (string, error) {
	var r struct{ Result struct{ Value string } }
	err := p.Call(ctx, "Runtime.evaluate", m{"expression": "document.body?document.body.innerText:document.documentElement.textContent", "returnByValue": true}, &r)
	return cut(r.Result.Value, from, MaxText), err
}

// Picture is what the page looks like, as a JPEG no larger than a model sees.
func Picture(ctx context.Context, p Page) ([]byte, error) {
	v, err := seen(ctx, p)
	if err != nil {
		return nil, err
	}
	// A picture has the screen's own pixels, two in a point on many.
	var screen struct{ Result struct{ Value float64 } }
	if err := p.Call(ctx, "Runtime.evaluate", m{"expression": "devicePixelRatio", "returnByValue": true}, &screen); err != nil {
		return nil, err
	}
	dense := max(screen.Result.Value, 0.1)
	var r struct{ Data []byte }
	err = p.Call(ctx, "Page.captureScreenshot", m{"format": "jpeg", "quality": 75, "clip": m{
		"x": v.PageX, "y": v.PageY, "width": v.ClientWidth, "height": v.ClientHeight, "scale": 1 / v.shrunk() / dense}}, &r)
	return r.Data, err
}

// on calls a JavaScript function with the element as this.
func on(ctx context.Context, p Page, ref int, function string, result any, args ...any) error {
	var o struct{ Object struct{ ObjectID string } }
	if err := p.Call(ctx, "DOM.resolveNode", m{"backendNodeId": ref}, &o); err != nil || o.Object.ObjectID == "" {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrGone
	}
	defer p.Call(context.WithoutCancel(ctx), "Runtime.releaseObject", m{"objectId": o.Object.ObjectID}, nil)
	in := make([]m, len(args))
	for i, a := range args {
		in[i] = m{"value": a}
	}
	var r struct {
		Result           struct{ Value json.RawMessage }
		ExceptionDetails *struct{ Exception struct{ Description string } }
	}
	if err := p.Call(ctx, "Runtime.callFunctionOn", m{"objectId": o.Object.ObjectID, "functionDeclaration": function, "arguments": in, "returnByValue": true, "awaitPromise": true, "userGesture": true}, &r); err != nil {
		return err
	}
	if r.ExceptionDetails != nil {
		return errors.New(cut(r.ExceptionDetails.Exception.Description, 0, 500))
	}
	if result == nil || r.Result.Value == nil {
		return nil
	}
	return json.Unmarshal(r.Result.Value, result)
}

// at is where to click an element: in the middle of the part of it that shows.
// It's an error if something else is there, which would get the click.
func at(ctx context.Context, p Page, ref int) (x, y float64, err error) {
	var there bool
	if err := on(ctx, p, ref, `function(){return this.isConnected}`, &there); err != nil {
		return 0, 0, err
	} else if !there {
		return 0, 0, ErrGone
	}
	if err := p.Call(ctx, "DOM.scrollIntoViewIfNeeded", m{"backendNodeId": ref}, nil); err != nil {
		return 0, 0, errors.New("that can't be seen on the page, so it can't be clicked")
	}
	var q struct{ Quads [][8]float64 }
	var size struct {
		CSSLayoutViewport struct{ ClientWidth, ClientHeight float64 }
	}
	if err := errors.Join(p.Call(ctx, "DOM.getContentQuads", m{"backendNodeId": ref}, &q), p.Call(ctx, "Page.getLayoutMetrics", nil, &size)); err != nil {
		return 0, 0, err
	}
	found := false
	for _, c := range q.Quads {
		left, right := min(c[0], c[2], c[4], c[6]), max(c[0], c[2], c[4], c[6])
		top, bottom := min(c[1], c[3], c[5], c[7]), max(c[1], c[3], c[5], c[7])
		left, top = max(left, 0), max(top, 0)
		right, bottom = min(right, size.CSSLayoutViewport.ClientWidth), min(bottom, size.CSSLayoutViewport.ClientHeight)
		if right-left >= 1 && bottom-top >= 1 {
			x, y, found = (left+right)/2, (top+bottom)/2, true
			break
		}
	}
	if !found {
		return 0, 0, errors.New("that can't be seen on the page, so it can't be clicked")
	}
	var over string
	err = on(ctx, p, ref, `function(x,y){
		let e=this.getRootNode().elementFromPoint?.(x,y)??document.elementFromPoint(x,y);
		const me=this.nodeType===1?this:this.parentElement;
		if(!e||!me||e===me||me.contains(e)||e.contains(me))return '';
		const l=e.closest('label');if(l&&l.control===me)return '';
		return '<'+e.tagName.toLowerCase()+(e.id?' id="'+e.id+'"':'')+(typeof e.className==='string'&&e.className?' class="'+e.className.slice(0,60)+'"':'')+'>'
	}`, &over, x, y)
	if err == nil && over != "" {
		err = fmt.Errorf("something covers that: %s would get the click", over)
	}
	return x, y, err
}

// Click presses the mouse on an element: button is "left", "right" or
// "middle".
func Click(ctx context.Context, p Page, ref int, button string, times int) error {
	x, y, err := at(ctx, p, ref)
	if err != nil {
		return err
	}
	return ClickAt(ctx, p, x, y, button, times)
}

// ClickAt presses it at a point.
func ClickAt(ctx context.Context, p Page, x, y float64, button string, times int) error {
	if button == "" {
		button = "left"
	}
	if button != "left" && button != "right" && button != "middle" {
		return fmt.Errorf("no mouse button %q: left, right or middle", button)
	}
	if err := move(ctx, p, x, y); err != nil {
		return err
	}
	for n := 1; n <= min(max(times, 1), 3); n++ {
		for _, kind := range []string{"mousePressed", "mouseReleased"} {
			if err := p.Call(ctx, "Input.dispatchMouseEvent", m{"type": kind, "x": x, "y": y, "button": button, "clickCount": n}, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

func move(ctx context.Context, p Page, x, y float64) error {
	return p.Call(ctx, "Input.dispatchMouseEvent", m{"type": "mouseMoved", "x": x, "y": y}, nil)
}

// Hover moves the mouse over an element.
func Hover(ctx context.Context, p Page, ref int) error {
	x, y, err := at(ctx, p, ref)
	if err != nil {
		return err
	}
	return move(ctx, p, x, y)
}

// Scroll turns the wheel over the element, or over the middle of the page if
// ref is 0.
func Scroll(ctx context.Context, p Page, ref int, dx, dy float64) error {
	var x, y float64
	if ref != 0 {
		var err error
		if x, y, err = at(ctx, p, ref); err != nil {
			return err
		}
	} else {
		var size struct {
			CSSLayoutViewport struct{ ClientWidth, ClientHeight float64 }
		}
		if err := p.Call(ctx, "Page.getLayoutMetrics", nil, &size); err != nil {
			return err
		}
		x, y = size.CSSLayoutViewport.ClientWidth/2, size.CSSLayoutViewport.ClientHeight/2
	}
	return p.Call(ctx, "Input.dispatchMouseEvent", m{"type": "mouseWheel", "x": x, "y": y, "deltaX": dx, "deltaY": dy}, nil)
}

// Fill puts text in a field in place of what's there, or chooses an option of
// a list by its words or its value.
func Fill(ctx context.Context, p Page, ref int, text string) error {
	var kind string
	err := on(ctx, p, ref, `function(text){
		if(!this.isConnected)return 'gone';
		const send=()=>{for(const n of ['input','change'])this.dispatchEvent(new Event(n,{bubbles:true}))};
		if(this.disabled||this.readOnly)return 'disabled';
		if(this instanceof HTMLSelectElement){
			const o=[...this.options].find(o=>o.value===text||o.label.trim()===text.trim());
			if(!o)return 'no option: '+[...this.options].map(o=>JSON.stringify(o.label)).join(', ').slice(0,600);
			this.value=o.value;send();return 'done'}
		if(this instanceof HTMLInputElement){
			if(['checkbox','radio','button','submit','reset','image','file','hidden'].includes(this.type))return 'not text: '+this.type;
			// These take a value only whole, as 2026-01-31.
			if(['date','time','datetime-local','month','week','color','range'].includes(this.type)){
				Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(this,text);send();
				return this.value?'done':'bad value for a field of type '+this.type}}
		else if(!(this instanceof HTMLTextAreaElement)&&!this.isContentEditable)return 'not text: '+this.tagName.toLowerCase();
		this.scrollIntoView({block:'nearest'});this.focus();
		if(this.select)this.select();else getSelection().selectAllChildren(this);
		return 'type'
	}`, &kind, text)
	switch {
	case err != nil:
		return err
	case kind == "done":
		return nil
	case kind == "gone":
		return ErrGone
	case kind == "disabled":
		return errors.New("that field can't be changed: it's disabled or read-only")
	case kind != "type":
		if what, ok := strings.CutPrefix(kind, "not text: "); ok {
			return fmt.Errorf("that isn't a field for text (%s): click it instead", what)
		}
		if all, ok := strings.CutPrefix(kind, "no option: "); ok {
			return fmt.Errorf("the list has no %q, only %s", text, all)
		}
		return errors.New(kind)
	}
	if text == "" {
		return Press(ctx, p, "Backspace")
	}
	return Type(ctx, p, text)
}

// Type gives text to whatever has the keyboard.
func Type(ctx context.Context, p Page, text string) error {
	return p.Call(ctx, "Input.insertText", m{"text": text}, nil)
}

// Wait returns once the page says text, or after most.
func Wait(ctx context.Context, p Page, text string, most time.Duration) error {
	most = time.Duration(math.Min(float64(most), float64(30*time.Second)))
	ctx, stop := context.WithTimeout(ctx, most)
	defer stop()
	for {
		if text != "" {
			var r struct{ Result struct{ Value bool } }
			b, _ := json.Marshal(text)
			err := p.Call(ctx, "Runtime.evaluate", m{"expression": "!!document.body&&document.body.innerText.includes(" + string(b) + ")", "returnByValue": true}, &r)
			if err == nil && r.Result.Value {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			if text != "" {
				return fmt.Errorf("the page doesn't say %q after %s", text, most)
			}
			return nil
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Place is where a point of Picture's is on the page.
func Place(ctx context.Context, p Page, x, y float64) (float64, float64, error) {
	v, err := seen(ctx, p)
	if err != nil {
		return 0, 0, err
	}
	if x < 0 || y < 0 || x*v.shrunk() > v.ClientWidth || y*v.shrunk() > v.ClientHeight {
		return 0, 0, fmt.Errorf("the page is %.0f by %.0f in its picture: %.0f, %.0f isn't in it", v.ClientWidth/v.shrunk(), v.ClientHeight/v.shrunk(), x, y)
	}
	return x * v.shrunk(), y * v.shrunk(), nil
}

// viewport is the part of a page that's seen.
type viewport struct{ PageX, PageY, ClientWidth, ClientHeight float64 }

// shrunk is how many of the page's pixels are one of the picture's.
func (v viewport) shrunk() float64 {
	const most = 1568 // pixels on the longer side
	return max(1, max(v.ClientWidth, v.ClientHeight)/most)
}

func seen(ctx context.Context, p Page) (viewport, error) {
	var size struct{ CSSVisualViewport viewport }
	err := p.Call(ctx, "Page.getLayoutMetrics", nil, &size)
	if v := size.CSSVisualViewport; err == nil && (v.ClientWidth < 1 || v.ClientHeight < 1) {
		err = errors.New("the page has no size")
	}
	return size.CSSVisualViewport, err
}
