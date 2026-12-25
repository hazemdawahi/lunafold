package setupmerge

import (
	"slices"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The three steps for JSON. A place is a key path, and nil is a place without a value.

// build is host with vals in place of its items (nil: taken out) and more at its end: host itself when nothing changed.
func build(host *node, vals []*node, more []item) *node {
	same := len(more) == 0
	for i, v := range vals {
		same = same && v == host.items[i].val
	}
	if same {
		return host
	}
	n := &node{doc: host.doc, kind: host.kind, rule: host.rule, end: host.end, from: host}
	for i, v := range vals {
		if v != nil {
			it := host.items[i]
			it.val = v
			n.items = append(n.items, it)
		}
	}
	n.items = append(n.items, more...)
	return n
}

// buildObject is host with pick's value for each key of host and guest.
func buildObject(host, guest *node, pick func(name string) *node) *node {
	if host == nil {
		host, guest = guest, nil
	}
	vals := make([]*node, len(host.items))
	for i, it := range host.items {
		vals[i] = pick(it.name)
	}
	var more []item
	if guest != nil {
		for _, it := range guest.items {
			if host.get(it.name) == nil {
				if v := pick(it.name); !none(v) {
					more = append(more, item{name: it.name, key: it.key, val: v})
				}
			}
		}
	}
	return filled(build(host, vals, more), host, guest)
}

// filled is n, made of host, or nil when a change left nothing in it and guest, the other side, has not kept it either.
func filled(n, host, guest *node) *node {
	if n != host && guest == nil && none(n) {
		return nil
	}
	return n
}

// members are the elements of a set by the name that several versions of it share.
type members struct {
	ids []string // of each element, in order
	by  map[string]*node
}

func (m members) has(id string) bool { return m.by[id] != nil }

// identify names the elements of several versions of one set. A name that one of them has twice counts in none.
func identify(sets ...*node) []members {
	names := make([][]string, len(sets))
	twice := map[string]bool{"": true}
	for i, set := range sets {
		if set == nil {
			continue
		}
		seen := map[string]bool{}
		for _, it := range set.items {
			name := set.rule.nameOf(it.val)
			names[i] = append(names[i], name)
			twice[name] = twice[name] || seen[name]
			seen[name] = true
		}
	}
	out := make([]members, len(sets))
	for i, set := range sets {
		out[i].by = map[string]*node{}
		for j, name := range names[i] {
			id := "n" + name
			if twice[name] {
				id = "c" + string(canon(nil, set.items[j].val))
			}
			out[i].ids = append(out[i].ids, id)
			if !out[i].has(id) {
				out[i].by[id] = set.items[j].val
			}
		}
	}
	return out
}

// segment is an element's place in its set's path: its name, or "*" without one.
func segment(id string) string {
	if id[0] == 'n' {
		return id[1:]
	}
	return "*"
}

func (r *rule) nameOf(element *node) string {
	if r.name == nil {
		return ""
	}
	return r.name(element.any())
}

// asObject and asSet are n when it is one.
func asObject(n *node) *node {
	if n.isObject() {
		return n
	}
	return nil
}

func asSet(n *node) *node {
	if n.isSet() {
		return n
	}
	return nil
}

// both reports that a and b are of one kind, where one of them may be absent.
func both(is func(*node) bool, a, b *node) bool {
	return (a != nil || b != nil) && (a == nil || is(a)) && (b == nil || is(b))
}

// merger merges two sides: disk and stored are the two parts of the base (Base), each for its own side.
type merger struct{ clashes []Clash }

func (g *merger) merge(path []string, disk, stored, mine, theirs *node) *node {
	unit := mine.isUnit() || theirs.isUnit()
	switch {
	case unit && (mine == nil || theirs == nil || mine.rule.newer != nil):
	case both((*node).isObject, mine, theirs):
		return g.object(path, asObject(disk), asObject(stored), mine, theirs, unit)
	case both((*node).isSet, mine, theirs):
		return g.set(path, asSet(disk), asSet(stored), mine, theirs)
	}
	return g.one(path, disk, stored, mine, theirs)
}

// one merges a value that has no parts.
func (g *merger) one(path []string, disk, stored, mine, theirs *node) *node {
	if none(disk) { // this disk never held it: what was stored since is no reason to take mine
		stored = nil
	}
	switch {
	case equal(mine, theirs), equal(mine, disk):
		return theirs
	case equal(theirs, stored), none(theirs):
		return mine
	case none(mine):
		return theirs
	case mine.rule != nil && mine.rule.newer != nil: // the rule of the place, whatever stands there
		if mine.rule.newer(mine.any(), theirs.any()) {
			return mine
		}
		return theirs
	}
	g.clashes = append(g.clashes, Clash{Path: pointer(path)})
	return theirs
}

func (g *merger) object(path []string, disk, stored, mine, theirs *node, unit bool) *node {
	byKey := func(name string) *node {
		return g.merge(append(path, name), disk.get(name), stored.get(name), mine.get(name), theirs.get(name))
	}
	if !unit {
		return buildObject(theirs, mine, byKey)
	}
	// Of a unit only the objects in it merge by key. The rest is one value, from one side.
	inner := func(name string) bool {
		m, t := mine.get(name), theirs.get(name)
		if m == nil && t == nil {
			return disk.get(name).isObject() || stored.get(name).isObject()
		}
		return both((*node).isObject, m, t)
	}
	rest := func(n *node) *node {
		if n == nil {
			return nil
		}
		r := &node{doc: n.doc, kind: '{', rule: n.rule}
		for _, it := range n.items {
			if !inner(it.name) {
				r.items = append(r.items, it)
			}
		}
		return r
	}
	mineRest := rest(mine)
	kept := g.one(path, rest(disk), rest(stored), mineRest, rest(theirs))
	return buildObject(theirs, mine, func(name string) *node {
		if inner(name) {
			return byKey(name)
		}
		if t := theirs.get(name); kept != mineRest || t != nil && equal(t, mine.get(name)) {
			return t
		}
		return mine.get(name)
	})
}

func (g *merger) set(path []string, disk, stored, mine, theirs *node) *node {
	all := identify(disk, stored, mine, theirs)
	d, s, m, t := all[0], all[1], all[2], all[3]
	pick := func(id string) *node { return g.one(append(path, segment(id)), d.by[id], s.by[id], m.by[id], t.by[id]) }
	// Two of one name that both sides added are no versions of each other: both stay.
	two := func(id string) bool {
		return !d.has(id) && m.has(id) && t.has(id) && !equal(m.by[id], t.by[id])
	}
	host, h, guest := theirs, t, m
	if theirs == nil {
		host, h, guest, mine = mine, m, members{}, nil
	}
	vals := make([]*node, len(host.items))
	for i, id := range h.ids {
		if two(id) {
			vals[i] = host.items[i].val
			continue
		}
		vals[i] = pick(id)
		if vals[i] != nil && equal(vals[i], host.items[i].val) {
			vals[i] = host.items[i].val // the second of two that are the same
		}
	}
	var more []item
	added := map[string]bool{}
	for _, id := range guest.ids {
		if h.has(id) && !two(id) || added[id] {
			continue
		}
		added[id] = true
		v := m.by[id]
		if !h.has(id) {
			v = pick(id)
		}
		if v != nil {
			more = append(more, item{val: v})
		}
	}
	return filled(build(host, vals, more), host, mine)
}

// left says what form still has of the values of disk, the base: how many of all are as they were, but for those that
// every new file gets, and the places of the ones that it lacks. held: all that these were in is still there.
func left(disk, form *node, routine func(path []string) bool) (kept, all int, lost []string, held bool) {
	held = true
	value := func(path []string, was, is, in *node) {
		all++
		switch {
		case is == nil:
			lost = append(lost, pointer(path))
			held = held && in != nil
		case equal(was, is) && (routine == nil || !routine(path)):
			kept++
		}
	}
	var walk func(path []string, was, is, in *node)
	walk = func(path []string, was, is, in *node) {
		switch {
		case was.isObject() && !was.isUnit() && (is == nil || is.isObject()):
			for _, it := range was.items {
				walk(append(path, it.name), it.val, is.get(it.name), is)
			}
		case was.isSet() && (is == nil || is.isSet()):
			all := identify(was, is)
			for i, id := range all[0].ids {
				value(append(path, segment(id)), was.items[i].val, all[1].by[id], is)
			}
		default:
			value(path, was, is, in)
		}
	}
	walk(nil, disk, form, nil)
	return kept, all, lost, held
}

// missing are the places of the values of disk, the base, that form lacks because a program made the file again. nil: it
// is the old file, since one of them is still in it, or a person took out the last few and left what held them.
func missing(disk, form *node, routine func(path []string) bool) []string {
	kept, _, lost, held := left(disk, form, routine)
	if kept > 0 || held && len(lost) <= contract.SetupLastValuesMax {
		return nil
	}
	return lost
}

// keeper knows what stays on this computer.
type keeper struct {
	own, secret func(path []string, v any) bool
	keeps       func(path []string, file, merged any) bool
}

func (k *keeper) stays(path []string, n *node) bool { return k.own != nil && k.own(path, n.any()) }

// sharedForm is n without what stays here. Where disk, the base, has another value at such a place, it stands there.
func (k *keeper) sharedForm(path []string, n, disk *node) *node {
	switch {
	case n.isObject():
		vals := make([]*node, len(n.items))
		for i, it := range n.items {
			below := append(path, it.name)
			if k.stays(below, it.val) {
				vals[i] = k.open(below, disk.get(it.name))
			} else {
				vals[i] = k.sharedForm(below, it.val, disk.get(it.name))
			}
		}
		return build(n, vals, nil)
	case n.isSet():
		hidden := k.hidden(path, n)
		vals := make([]*node, len(n.items))
		var more []item
		for i, it := range n.items {
			if !k.stays(append(path, "*"), it.val) {
				vals[i] = it.val
			}
		}
		if disk = asSet(disk); disk != nil && len(hidden) > 0 {
			for _, it := range disk.items {
				if v := k.open(append(path, "*"), it.val); v != nil && hidden[disk.rule.nameOf(it.val)] {
					more = append(more, item{val: v})
				}
			}
		}
		return build(n, vals, more)
	}
	return n
}

// open is n, a value of the base, without what counts as a secret by now.
func (k *keeper) open(path []string, n *node) *node {
	s := keeper{own: k.secret}
	switch {
	case n == nil, k.secret == nil:
		return n
	case len(path) > 0 && s.stays(path, n):
		return nil
	}
	return s.sharedForm(path, n, nil)
}

// hidden are the names in a set that only an element that stays here has.
func (k *keeper) hidden(path []string, set *node) map[string]bool {
	if set == nil || set.rule.name == nil || k.own == nil {
		return nil
	}
	hidden := map[string]bool{}
	for _, it := range set.items {
		if k.stays(append(path, "*"), it.val) {
			hidden[set.rule.nameOf(it.val)] = true
		}
	}
	for _, it := range set.items {
		if len(hidden) > 0 && !k.stays(append(path, "*"), it.val) {
			delete(hidden, set.rule.nameOf(it.val))
		}
	}
	delete(hidden, "")
	return hidden
}

// holds reports that a part of n stays here.
func (k *keeper) holds(path []string, n *node) bool {
	switch {
	case k.own == nil:
		return false
	case n.isObject():
		return slices.ContainsFunc(n.items, func(it item) bool {
			below := append(path, it.name)
			return k.stays(below, it.val) || k.holds(below, it.val)
		})
	case n.isSet():
		return slices.ContainsFunc(n.items, func(it item) bool { return k.stays(append(path, "*"), it.val) })
	}
	return false
}

// writeObject is file with the shared values of merged. nil for merged: all of them are deleted, and what held them.
func (k *keeper) writeObject(path []string, file, merged *node) *node {
	return buildObject(file, merged, func(name string) *node {
		return k.write(append(path, name), file.get(name), merged.get(name))
	})
}

func plain(n *node) any {
	if n == nil {
		return nil
	}
	return n.any()
}

func (k *keeper) write(path []string, file, merged *node) *node {
	if file != nil && k.stays(path, file) || merged != nil && k.stays(path, merged) ||
		k.keeps != nil && k.keeps(path, plain(file), plain(merged)) {
		return file
	}
	switch {
	case none(merged):
		switch {
		case none(file):
			return file
		case file.isUnit():
			// Deleted elsewhere, with a value in it that is only here: half a unit works nowhere, so all of it stays.
			if k.holds(path, file) {
				return file
			}
			return nil
		case file.isObject():
			return k.writeObject(path, file, asObject(merged))
		case file.isSet():
			return k.writeSet(path, file, asSet(merged))
		}
		return nil
	case file.isObject() && merged.isObject():
		return k.writeObject(path, file, merged)
	case file.isSet() && merged.isSet():
		return k.writeSet(path, file, merged)
	case file != nil && (equal(file, merged) || k.holds(path, file)):
		return file
	}
	if v := k.sharedForm(path, merged, nil); !none(v) {
		return v
	}
	return file
}

// writeSet leaves what stays where it is. It has no part in the names, since the others may have one of the same name.
func (k *keeper) writeSet(path []string, file, merged *node) *node {
	below := append(path, "*")
	hidden := k.hidden(path, file)
	shared := &node{kind: '[', rule: file.rule}
	for _, it := range file.items {
		if !k.stays(below, it.val) {
			shared.items = append(shared.items, it)
		}
	}
	all := identify(shared, merged)
	f, m := all[0], all[1]
	vals := make([]*node, len(file.items))
	next := 0
	for i, it := range file.items {
		if k.stays(below, it.val) {
			vals[i] = it.val
			continue
		}
		vals[i] = m.by[f.ids[next]]
		next++
		if v := vals[i]; v != nil && (equal(v, it.val) || k.stays(below, v)) {
			vals[i] = it.val
		}
	}
	var more []item
	added := map[string]bool{}
	for _, id := range m.ids {
		v := m.by[id]
		if f.has(id) || added[id] || k.stays(below, v) || hidden[file.rule.nameOf(v)] {
			continue
		}
		added[id] = true
		more = append(more, item{val: v})
	}
	return filled(build(file, vals, more), file, merged)
}
