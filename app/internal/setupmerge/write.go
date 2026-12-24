package setupmerge

import "bytes"

// writer writes a tree in the style of one file: what comes from that file keeps its text, the rest gets its indent.
type writer struct {
	doc     *doc
	out     []byte
	nl      string
	indent  string // one step
	compact bool   // no space at all
}

// write is d's text with root in place of its own root. other has the style when d has none.
func write(d *doc, root *node, other *doc) []byte {
	style := d
	if len(d.root.items) == 0 {
		style = other
	}
	w := writer{doc: d, nl: lineEnd(style.src), indent: "  "}
	inline := false
	if items := style.root.items; len(items) > 0 {
		if inline = !bytes.Contains(items[0].pre, []byte("\n")); inline {
			w.compact = string(items[0].mid) == ":"
		} else {
			w.indent = lastLine(items[0].pre)
		}
	}
	start := bytes.IndexByte(d.src, '{')
	if start < 0 {
		w.put(root, "", inline)
		return append(w.out, '\n')
	}
	w.out = append(make([]byte, 0, len(d.src)+len(d.src)/8), d.src[:start]...)
	w.put(root, "", inline)
	return append(w.out, d.src[start+len(d.root.raw):]...)
}

// lineEnd is the line end that most lines of text have.
func lineEnd(text []byte) string {
	if n := bytes.Count(text, []byte("\r\n")); n > 0 && 2*n >= bytes.Count(text, []byte("\n")) {
		return "\r\n"
	}
	return "\n"
}

func lastLine(space []byte) string { return string(space[bytes.LastIndexByte(space, '\n')+1:]) }

// put writes n, which stands on a line with the indent ind. inline: its container is on one line.
func (w *writer) put(n *node, ind string, inline bool) {
	if n.kind != '{' && n.kind != '[' || n.doc == w.doc && n.raw != nil {
		w.out = append(w.out, n.raw...)
		return
	}
	w.out = append(w.out, byte(n.kind))
	defer func() { w.out = append(w.out, byte(n.kind)+2) }() // in ASCII, a closing bracket is two after its opening one
	if len(n.items) == 0 {
		return
	}
	var first, next, end string
	mid := ": "
	if w.compact {
		mid = ":"
	}
	here := n.doc == w.doc && len(n.from.items) > 0
	if here {
		old := n.from.items
		first, end = string(old[0].pre), string(n.from.end)
		if n.kind == '{' {
			mid = string(old[0].mid)
		}
		inline = !bytes.Contains(old[0].pre, []byte("\n"))
		if !inline {
			ind = lastLine(old[len(old)-1].pre)
			next = w.nl + ind
		}
	} else if !inline {
		end = w.nl + ind
		ind += w.indent
		first = w.nl + ind
		next = first
	}
	if inline && !w.compact {
		next = " "
	}
	for i, it := range n.items {
		pre := next
		if i > 0 {
			w.out = append(w.out, ',')
			if here && it.pre != nil {
				pre = string(it.pre)
			}
		} else {
			pre = first
		}
		w.out = append(w.out, pre...)
		if n.kind == '{' {
			w.out = append(w.out, it.key...)
			if here && it.pre != nil {
				w.out = append(w.out, it.mid...)
			} else {
				w.out = append(w.out, mid...)
			}
		}
		w.put(it.val, ind, inline)
	}
	w.out = append(w.out, end...)
}
