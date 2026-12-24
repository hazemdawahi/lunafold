package needs

import (
	"go/version"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/projectenv/machine"
)

// Fits says whether a version ("22.24.0", without a v) is one that the project asks for, and whether asked could be read at
// all. An empty asked fits everything, and an early version (22.0.0-rc.1) fits nothing. Names (lts/*, lts/jod, node, latest)
// are not read here: package tools knows the list of releases. For Go, asked is the least version, as in go.mod.
func Fits(lang Language, asked, v string) (fits, read bool) {
	asked = strings.TrimSpace(asked)
	if len(asked) > machine.ProjectAskedMaxBytes {
		return false, false
	}
	if lang == Go {
		if asked == "" {
			return true, true
		}
		asked, v = "go"+asked, "go"+v
		read = version.IsValid(asked)
		return read && version.IsValid(v) && version.Compare(v, asked) >= 0, read
	}
	clauses := nodeClauses
	if lang == Python {
		clauses = pythonClauses
	}
	m := release.FindStringSubmatch(v)
	at, _, _ := edges(m)
	fit := false
	for _, part := range strings.Split(asked, "||") {
		all, ok := clauses(strings.TrimSpace(part))
		if !ok {
			return false, false
		}
		fit = fit || m != nil && !slices.ContainsFunc(all, func(s span) bool { return !s.has(at) })
	}
	return fit, true
}

// point is a released version.
type point [3]int

func (p point) before(q point) bool { return slices.Compare(p[:], q[:]) < 0 }

// next is the first version after all that begin like p up to its part i.
func (p point) next(i int) (n point) {
	copy(n[:], p[:i+1])
	n[i]++
	return n
}

var never = point{math.MaxInt}

// span is every version from one up to, not with, the other; not turns it round.
type span struct {
	from, to point
	not      bool
}

func (s span) has(p point) bool { return (!p.before(s.from) && p.before(s.to)) != s.not }

const number = `(0|[1-9][0-9]{0,8})`

var release = regexp.MustCompile(`^` + number + `\.` + number + `\.` + number + `$`)

// edges reads the parts m[1], m[2] and m[3] of a version: the first version that begins so, the first one after them, and
// how many parts are given. An empty part, x and * end it.
func edges(m []string) (low, high point, given int) {
	for i := 1; i < len(m) && i <= 3; i++ {
		n, err := strconv.Atoi(m[i])
		if err != nil {
			break
		}
		low[i-1] = n
		given = i
	}
	if given == 0 {
		return low, never, 0
	}
	return low, low.next(given - 1), given
}

// compare is what an operator makes of a version that is given with so many parts.
func compare(op string, low, high point, given int) span {
	switch op {
	case ">=":
		return span{from: low, to: never}
	case ">":
		return span{from: high, to: never}
	case "<":
		return span{to: low}
	case "<=":
		return span{to: high}
	case "!=":
		return span{from: low, to: high, not: true}
	case "^": // up to the next change of the first part that is not 0
		i := 0
		for i < given-1 && low[i] == 0 {
			i++
		}
		high = low.next(i)
	case "~", "~>":
		high = low.next(min(1, max(given-1, 0)))
	case "~=":
		high = low.next(max(given-2, 0))
	}
	if given == 0 {
		high = never
	}
	return span{from: low, to: high}
}

// npm's grammar (docs.npmjs.com, "semver"). An early version in a range (1.2.0-rc.1) stands just before its release, so for
// releases nothing lies between the two.
const nodeVersion = `[v=\s]*` + `(0|[1-9][0-9]{0,8}|[xX*])(?:\.(0|[1-9][0-9]{0,8}|[xX*])(?:\.(0|[1-9][0-9]{0,8}|[xX*])(-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?)?)?`

var (
	nodeHyphen = regexp.MustCompile(`^(\S+)\s+-\s+(\S+)$`)
	nodeGap    = regexp.MustCompile(`([<>=~^])\s+`)
	nodeOne    = regexp.MustCompile(`^(<=|>=|<|>|~>|~|\^)?` + nodeVersion + `$`)
)

func nodeClauses(s string) (all []span, ok bool) {
	parts, ops := []string(nil), []string{">=", "<="}
	if m := nodeHyphen.FindStringSubmatch(s); m != nil {
		parts = m[1:]
	} else {
		parts, ops = strings.Fields(nodeGap.ReplaceAllString(s, "$1")), nil
	}
	for i, p := range parts {
		m := nodeOne.FindStringSubmatch(p)
		if m == nil || ops != nil && m[1] != "" {
			return nil, false
		}
		op := m[1]
		if ops != nil {
			op = ops[i]
		}
		low, high, given := edges(m[1:])
		if m[5] != "" && given == 3 {
			high = low
		}
		all = append(all, compare(op, low, high, given))
	}
	return all, true
}

// Python's grammar (packaging.python.org, "Version specifiers"), with Poetry's ^ and ~ and a bare version.
var pythonOne = regexp.MustCompile(`^(>=|<=|==|!=|~=|<|>|\^|~)?\s*` + number + `(?:\.` + number + `)?(?:\.` + number + `)?(\.\*)?((?:a|b|rc)[0-9]+)?$`)

func pythonClauses(s string) (all []span, ok bool) {
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p == "" || p == "*" {
			continue
		}
		m := pythonOne.FindStringSubmatch(p)
		if m == nil {
			return nil, false
		}
		op, star, early := m[1], m[5] != "", m[6] != ""
		low, high, given := edges(m[1:5])
		switch {
		case star && (early || given == 3 || op != "" && op != "==" && op != "!="), op == "~=" && given < 2:
			return nil, false
		case early:
			high = low
		case !star && op != "": // 3.12 is 3.12.0
			high = low.next(2)
		}
		all = append(all, compare(op, low, high, given))
	}
	return all, true
}
