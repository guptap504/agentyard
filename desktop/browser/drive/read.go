package drive

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/guptap504/agentyard/desktop/browser/wire"
	"strings"
)

// node is one of the accessibility tree: what a screen reader would tell.
type node struct {
	NodeID     string
	Ignored    bool
	Role, Name struct{ Value any }
	Value      struct{ Value any }
	Properties []struct {
		Name  string
		Value struct{ Value any }
	}
	ChildIDs         []string
	BackendDOMNodeID int
}

// usable are the roles of things that are clicked or typed in. Others get a
// number too if they can have the keyboard.
var usable = map[string]bool{
	"button": true, "link": true, "textbox": true, "searchbox": true, "combobox": true, "listbox": true, "option": true, "checkbox": true, "radio": true,
	"switch": true, "slider": true, "spinbutton": true, "menuitem": true, "menuitemcheckbox": true, "menuitemradio": true, "tab": true, "treeitem": true,
	"PopUpButton": true, "ComboBoxSelect": true, "ComboBoxMenuButton": true, "MenuListPopup": false, "DisclosureTriangle": true, "Date": true, "DateTime": true, "InputTime": true,
	"ColorWell": true, "Iframe": false,
}

// plain are the roles that say nothing by themselves.
var plain = map[string]bool{"generic": true, "none": true, "InlineTextBox": true, "LayoutTable": true, "LayoutTableRow": true, "LayoutTableCell": true, "LineBreak": true, "RootWebArea": true, "ListMarker": true, "MenuListPopup": true}

// Read is the page as text, from byte from on: a line for each thing, further
// in than what it's part of, with [number] on what can be used.
func Read(ctx context.Context, p Page, from int) (string, error) {
	var r struct{ Nodes []node }
	if err := p.Call(ctx, "Accessibility.getFullAXTree", nil, &r); err != nil {
		return "", err
	}
	return cut(outline(r.Nodes), from, MaxText), nil
}

func outline(nodes []node) string {
	if len(nodes) == 0 {
		return ""
	}
	by := make(map[string]*node, len(nodes))
	for i := range nodes {
		by[nodes[i].NodeID] = &nodes[i]
	}
	var b strings.Builder
	seen := map[string]bool{}
	var walk func(n *node, depth int, above string)
	walk = func(n *node, depth int, above string) {
		if seen[n.NodeID] {
			return
		}
		seen[n.NodeID] = true
		role, name := say(n.Role.Value), clean(say(n.Name.Value))
		is := map[string]any{}
		for _, x := range n.Properties {
			is[x.Name] = x.Value.Value
		}
		can := usable[role] || is["focusable"] == true && role != "RootWebArea" && role != "Iframe"
		value := clean(say(n.Value.Value))
		show := !n.Ignored && (can || !plain[role])
		if role == "StaticText" && (name == "" || strings.Contains(above, name)) { // its button or link said so
			show = false
		}
		if show && !can && name == "" && value == "" && len(n.ChildIDs) == 0 {
			show = false
		}
		if show {
			b.WriteString(strings.Repeat("  ", min(depth, 20)))
			if role == "StaticText" {
				b.WriteString(name)
			} else {
				b.WriteString(role)
				if name != "" {
					fmt.Fprintf(&b, " %q", short(name))
				}
			}
			if can && n.BackendDOMNodeID != 0 {
				fmt.Fprintf(&b, " [%d]", n.BackendDOMNodeID)
			}
			if value != "" && value != name {
				fmt.Fprintf(&b, " value=%q", short(value))
			}
			for _, x := range []string{"checked", "pressed", "selected", "expanded", "disabled", "required", "focused", "modal", "level", "invalid"} {
				switch v := is[x].(type) {
				case bool:
					if v || x == "expanded" {
						b.WriteString(" " + map[bool]string{true: "", false: "not "}[v] + x)
					}
				case string:
					if v == "true" {
						b.WriteString(" " + x)
					} else if v != "false" && v != "" {
						b.WriteString(" " + x + "=" + v)
					}
				case float64:
					fmt.Fprintf(&b, " %s=%v", x, v)
				}
			}
			if to, _ := is["url"].(string); role == "link" && to != "" && !strings.HasPrefix(to, "javascript:") {
				b.WriteString(" → " + short(to))
			}
			b.WriteByte('\n')
			depth++
			if name != "" {
				above = name
			}
		}
		for _, id := range n.ChildIDs {
			if c := by[id]; c != nil {
				walk(c, depth, above)
			}
		}
	}
	walk(&nodes[0], 0, "")
	return b.String()
}

func say(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case json.Number:
		return v.String()
	}
	return fmt.Sprint(v)
}

func clean(s string) string { return strings.Join(strings.Fields(s), " ") }

func short(s string) string {
	if r := []rune(s); len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return s
}

// Console is what the page's scripts said in its console, the errors that
// Chromium added too, and how many of them all are errors.
func Console(ctx context.Context, p Page) (lines string, wrong int, err error) {
	var r struct {
		Lines       []string
		Lost, Wrong int
	}
	if err := p.Call(ctx, wire.Console, nil, &r); err != nil {
		return "", 0, err
	}
	if len(r.Lines) == 0 {
		return "The console is empty.", 0, nil
	}
	lines = strings.Join(r.Lines, "\n")
	if r.Lost > 0 {
		lines = fmt.Sprintf("… %d lines before these\n", r.Lost) + lines
	}
	return lines, r.Wrong, nil
}
