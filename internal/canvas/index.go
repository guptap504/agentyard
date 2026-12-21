package canvas

import "strings"

// Fractional indices: Excalidraw (0.17+) orders elements by an "index"
// key from rocicorp's fractional-indexing (base 62, digits 0-9A-Za-z, a
// head letter giving the integer part's length). An element without a
// valid one gets one when the app restores the scene, and that bumps its
// version, which would make the app's copy compete with the agent's next
// change to it. So Apply gives every new element a key.

const digits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

func intLen(head byte) int {
	switch {
	case head >= 'a' && head <= 'z':
		return int(head-'a') + 2
	case head >= 'A' && head <= 'Z':
		return int('Z'-head) + 2
	}
	return 0
}

// increment is the integer key after x ("" if there's none).
func increment(x string) string {
	head, digs := x[0], []byte(x[1:])
	for i := len(digs) - 1; i >= 0; i-- {
		d := strings.IndexByte(digits, digs[i]) + 1
		if d < len(digits) {
			digs[i] = digits[d]
			return string(head) + string(digs)
		}
		digs[i] = digits[0]
	}
	switch head {
	case 'Z':
		return "a0"
	case 'z':
		return ""
	}
	h := head + 1
	if h > 'a' {
		digs = append(digs, digits[0])
	} else {
		digs = digs[:len(digs)-1]
	}
	return string(h) + string(digs)
}

// keyAfter is a key after k: its integer part plus one ("a0" for none).
func keyAfter(k string) string {
	if k == "" {
		return "a0"
	}
	n := intLen(k[0])
	if n == 0 || n > len(k) {
		return ""
	}
	return increment(k[:n])
}

// keyBetween is a key between a and b ("" if it can't make one simply:
// the app then assigns it).
func keyBetween(a, b string) string {
	if b == "" {
		return keyAfter(a)
	}
	if a == "" {
		return ""
	}
	if k := a + "V"; k < b {
		return k
	}
	return ""
}

// index gives every element that has no index one between its
// neighbours'.
func (s *Scene) index() {
	els := s.Elements
	for i, e := range els {
		if e.str("index") != "" {
			continue
		}
		prev, next := "", ""
		if i > 0 {
			prev = els[i-1].str("index")
			if prev == "" {
				return // an earlier gap we couldn't fill: leave the rest to the app
			}
		}
		for _, n := range els[i+1:] {
			if k := n.str("index"); k != "" {
				next = k
				break
			}
		}
		if k := keyBetween(prev, next); k != "" && (prev == "" || k > prev) {
			e["index"] = k
		} else {
			return
		}
	}
}
