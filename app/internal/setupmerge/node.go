package setupmerge

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// A file is read into nodes that remember their text, so that what did not change is written back byte for byte.

// rule is what the Spec says about one place.
type rule struct {
	path  []string
	set   bool // an array: a set, whose elements name names
	name  func(element any) string
	unit  bool // an object: one value
	newer func(mine, theirs any) bool
	elem  bool // an element of a set
}

var elemRule = &rule{elem: true}

type doc struct {
	src  []byte
	root *node
}

type item struct {
	name string // an object's key
	key  []byte // the same as text
	// The space before the key or element, and what stands between key and value. nil: added by a merge.
	pre, mid []byte
	val      *node
}

type node struct {
	doc   *doc // where it was read, or what it was made from
	kind  jsontext.Kind
	raw   []byte // its text; nil for one that a merge made
	items []item
	end   []byte // the space before the closing bracket
	from  *node  // of one that a merge made: the node whose style it keeps
	rule  *rule

	byName map[string]*node
	value  any
	valued bool
}

func (n *node) isObject() bool { return n != nil && n.kind == '{' }
func (n *node) isSet() bool    { return n != nil && n.kind == '[' && n.rule != nil && n.rule.set }
func (n *node) isUnit() bool   { return n != nil && n.kind == '{' && n.rule != nil && n.rule.unit }

// get is the value of an object's key, or nil.
func (n *node) get(name string) *node {
	if !n.isObject() {
		return nil
	}
	if len(n.items) <= 8 {
		for i := range n.items {
			if n.items[i].name == name {
				return n.items[i].val
			}
		}
		return nil
	}
	if n.byName == nil {
		n.byName = make(map[string]*node, len(n.items))
		for i := range n.items {
			n.byName[n.items[i].name] = n.items[i].val
		}
	}
	return n.byName[name]
}

// any is the value as encoding/json makes it with UseNumber.
func (n *node) any() any {
	if n.valued {
		return n.value
	}
	switch n.kind {
	case '{':
		m := make(map[string]any, len(n.items))
		for _, it := range n.items {
			m[it.name] = it.val.any()
		}
		n.value = m
	case '[':
		l := make([]any, len(n.items))
		for i, it := range n.items {
			l[i] = it.val.any()
		}
		n.value = l
	case '"':
		s, _ := jsontext.AppendUnquote(nil, n.raw)
		n.value = string(s)
	case '0':
		n.value = json.Number(n.raw)
	case 't', 'f':
		n.value = n.kind == 't'
	}
	n.valued = true
	return n.value
}

// parse reads a JSON object. An empty file is an empty object. No error holds a part of the file: it could be a key.
func parse(which string, src []byte, rules []*rule) (*doc, error) {
	d := &doc{src: src}
	if !utf8.Valid(src) {
		return nil, fmt.Errorf("setupmerge: %s is not UTF-8", which)
	}
	if len(bytes.TrimSpace(src)) == 0 {
		d.root = &node{doc: d, kind: '{', raw: []byte("{}")}
		return d, nil
	}
	// Half of a character pair ("\ud83d"), which JavaScript writes when it cuts a text, is no reason to refuse the file.
	p := parser{doc: d, dec: jsontext.NewDecoder(bytes.NewBuffer(src),
		jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))}
	if p.dec.PeekKind() == '[' {
		return nil, fmt.Errorf("setupmerge: %s is no JSON object", which)
	}
	root, err := p.node(rules, 0, nil)
	if err == nil {
		if _, after := p.dec.ReadToken(); !errors.Is(after, io.EOF) {
			err = errors.New("more than one value")
		}
	}
	switch {
	case errors.Is(err, errTwice):
		return nil, fmt.Errorf("setupmerge: %s has a key twice, at byte %d", which, p.dec.InputOffset())
	case err != nil:
		return nil, fmt.Errorf("setupmerge: %s is not JSON, at byte %d", which, p.dec.InputOffset())
	case !root.isObject():
		return nil, fmt.Errorf("setupmerge: %s is no JSON object", which)
	}
	d.root = root
	return d, nil
}

var errTwice = errors.New("a key twice")

type parser struct {
	doc *doc
	dec *jsontext.Decoder
}

func (p *parser) at() int { return int(p.dec.InputOffset()) }

// node reads the next value. rules are those that can still match at or below it, and depth is the length of its path.
func (p *parser) node(rules []*rule, depth int, own *rule) (*node, error) {
	src, kind := p.doc.src, p.dec.PeekKind()
	n := &node{doc: p.doc, kind: kind, rule: own}
	if kind != '{' && kind != '[' {
		v, err := p.dec.ReadValue()
		if err != nil {
			return nil, err
		}
		n.raw = src[p.at()-len(v) : p.at()]
		return n, nil
	}
	if _, err := p.dec.ReadToken(); err != nil {
		return nil, err
	}
	start, last := p.at()-1, p.at()
	for {
		next := p.dec.PeekKind()
		if next == '}' || next == ']' {
			if _, err := p.dec.ReadToken(); err != nil {
				return nil, err
			}
			n.end = src[last : p.at()-1]
			n.raw = src[start:p.at()]
			return n, nil
		}
		var it item
		var err error
		if kind == '{' {
			key, err := p.dec.ReadValue()
			if err != nil {
				return nil, err
			}
			keyEnd := p.at()
			it.key = src[keyEnd-len(key) : keyEnd]
			it.pre = afterComma(src[last : keyEnd-len(key)])
			if name, err := jsontext.AppendUnquote(nil, it.key); err == nil {
				it.name = string(name)
			} else {
				it.name = string(it.key)
			}
			if n.get(it.name) != nil {
				return nil, errTwice
			}
			below, own := descend(rules, depth, it.name)
			if it.val, err = p.node(below, depth+1, own); err != nil {
				return nil, err
			}
			it.mid = src[keyEnd : p.at()-len(it.val.raw)]
			if n.byName != nil {
				n.byName[it.name] = it.val
			}
		} else {
			var elem *rule
			if n.isSet() {
				elem = elemRule
			}
			if it.val, err = p.node(nil, 0, elem); err != nil {
				return nil, err
			}
			it.pre = afterComma(src[last : p.at()-len(it.val.raw)])
		}
		n.items = append(n.items, it)
		last = p.at()
	}
}

func afterComma(gap []byte) []byte { return gap[bytes.IndexByte(gap, ',')+1:] }

// descend is what is left of rules below name, and the rule for name itself.
func descend(rules []*rule, depth int, name string) (below []*rule, own *rule) {
	for _, r := range rules {
		if r.path[depth] != "*" && r.path[depth] != name {
			continue
		}
		if len(r.path) == depth+1 {
			own = r
		} else {
			below = append(below, r)
		}
	}
	return below, own
}

func (s Spec) rules() []*rule {
	var rules []*rule
	for p, name := range s.Sets {
		rules = append(rules, &rule{path: segments(p), set: true, name: name})
	}
	for p, newer := range s.Units {
		rules = append(rules, &rule{path: segments(p), unit: true, newer: newer})
	}
	return rules
}

var (
	unescape = strings.NewReplacer("~1", "/", "~0", "~")
	escape   = strings.NewReplacer("~", "~0", "/", "~1")
)

func segments(pointer string) []string {
	list := strings.Split(strings.TrimPrefix(pointer, "/"), "/")
	for i := range list {
		list[i] = unescape.Replace(list[i])
	}
	return list
}

func pointer(path []string) string {
	var b strings.Builder
	for _, s := range path {
		b.WriteString("/" + escape.Replace(s))
	}
	return b.String()
}

// none reports that n says nothing: it is absent, or an object or a set without a value in it.
func none(n *node) bool {
	switch {
	case n == nil:
		return true
	case n.rule != nil && (n.rule.unit || n.rule.elem):
		return false
	case n.isObject():
		return !slices.ContainsFunc(n.items, func(it item) bool { return !none(it.val) })
	}
	return n.isSet() && len(n.items) == 0
}

// equal compares by meaning.
func equal(a, b *node) bool {
	switch {
	case a == b:
		return true
	case a == nil || b == nil:
		return none(a) && none(b)
	case a.raw != nil && bytes.Equal(a.raw, b.raw):
		return true
	case a.rule == elemRule || b.rule == elemRule:
	case a.isObject() && b.isObject():
		for _, it := range a.items {
			if !equal(it.val, b.get(it.name)) {
				return false
			}
		}
		for _, it := range b.items {
			if a.get(it.name) == nil && !none(it.val) {
				return false
			}
		}
		return true
	case a.isSet() && b.isSet():
		return slices.Equal(contents(a), contents(b))
	case none(a) && none(b):
		return true
	}
	return bytes.Equal(canon(nil, a), canon(nil, b))
}

func contents(set *node) []string {
	list := make([]string, len(set.items))
	for i, it := range set.items {
		list[i] = string(canon(nil, it.val))
	}
	slices.Sort(list)
	return slices.Compact(list)
}

// canon appends a text that is the same for two values exactly when they mean the same.
func canon(b []byte, n *node) []byte {
	switch n.kind {
	case '{':
		items := slices.Clone(n.items)
		slices.SortFunc(items, func(x, y item) int { return strings.Compare(x.name, y.name) })
		b = append(b, '{')
		for _, it := range items {
			b = strconv.AppendInt(b, int64(len(it.name)), 10)
			b = append(b, ':')
			b = append(b, it.name...)
			b = canon(b, it.val)
		}
		return append(b, '}')
	case '[':
		b = append(b, '[')
		for _, it := range n.items {
			b = canon(b, it.val)
		}
		return append(b, ']')
	case '"':
		s, err := jsontext.AppendUnquote(nil, n.raw)
		mark := byte('"')
		if err != nil { // half a character pair: only the same text is the same value
			s, mark = n.raw, '!'
		}
		b = append(b, mark)
		b = strconv.AppendInt(b, int64(len(s)), 10)
		b = append(b, ':')
		return append(b, s...)
	case '0':
		return append(append(b, '#'), number(string(n.raw))...)
	}
	return append(b, n.raw...)
}

// number writes 1, 1.0 and 10e-1 the same way, without losing a digit of a long one.
func number(s string) string {
	digits, sign := strings.CutPrefix(s, "-")
	digits, exp, _ := strings.Cut(strings.ToLower(digits), "e")
	whole, frac, _ := strings.Cut(digits, ".")
	digits = strings.TrimLeft(whole+frac, "0")
	if digits == "" {
		return "0"
	}
	short := strings.TrimRight(digits, "0")
	e := 0
	if exp != "" {
		var err error
		if e, err = strconv.Atoi(exp); err != nil || e > 1<<40 || e < -1<<40 {
			return s
		}
	}
	e += len(digits) - len(short) - len(frac)
	if sign {
		short = "-" + short
	}
	return short + "e" + strconv.Itoa(e)
}
