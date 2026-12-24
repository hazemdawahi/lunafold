// Package progress counts how far a job is from the lines that its program prints (DECISIONS.md D-851). It knows a total only
// when the program says it before the work, and an output that it does not know has no count: never a guess.
// Not switched on: nothing calls it yet.
package progress

import (
	"hash/maphash"
	"slices"
	"strings"
)

// Count is how far a job is: 0 <= Done <= Total, Total >= 1.
type Count struct {
	Done, Total int64
	Tests       bool // tests of a known runner; else steps, or a percentage
}

// Counter reads the lines of one output, in order. It keeps no text.
type Counter struct {
	run         runner // the test runner that said its total; 0 with none, and when its results are over
	done, total int64  // of the last run
	over        bool   // pytest prints its report: no more results
	blind       bool   // a line of pytest ended without a percentage: results can stand where nobody can count them
	plan        int64  // a TAP plan whose first result has not come yet
	loose       bool   // TAP results came without a plan, so theirs comes at the end
	off         bool   // a runner that says no total: a number in its output is one of a test

	lines  int64  // how many came
	forms  []form // of a program that is no known runner, the oldest first
	most   int    // so many of them are remembered
	epochs bool   // the program names its epochs and not how many: whatever else it counts can be a part of one

	next    change // what the open line says, as long as it stands
	openLen int
	openSum uint64
}

// New makes a Counter that remembers so many forms of a line.
func New(forms int) *Counter { return &Counter{most: forms} }

type runner uint8

const (
	pytest runner = iota + 1
	playwright
	playwrightNames // its reporter prints a line for each test: a dot is none
	cargo
	tap
)

// form is a line that comes again with another number: "Epoch 1/300 loss 0.7", "Epoch 2/300 loss 0.6".
type form struct {
	key, tail   uint64 // the words in front of the number, and those behind it
	done, total int64
	outer       bool  // epochs or frames: what else is counted is a part of one
	sure        bool  // needs no second line, and begins anew when it goes back
	moved       bool  // it came again with more done
	gone        bool  // it went back: a loop inside the work
	first, last int64 // the lines in which it came
	pause       int64 // the most lines from one to the next
}

// change is what one line says.
type change struct {
	kind  kind
	run   runner
	total int64
	add   int64 // so many results more
	least int64 // at least so many in all
	most  int64 // at most so many in all, 0 when the line does not say
	form  form
}

type kind uint8

const (
	nothing kind = iota
	other        // a line without a count
	header       // a run with a total begins
	result
	report // pytest has no more results
	end    // and its report is over
	plan
	loose
	noTotal
	epoch
	share
)

// Line takes the next line, without its end, without control codes and with its secrets replaced.
func (c *Counter) Line(text string) {
	c.settle(text)
	c.apply(c.read(text), true)
}

// Open takes a last line that has no end yet. The next call gives the same line again, longer or whole, or what the program
// wrote over it, as progress bars do.
func (c *Counter) Open(text string) {
	c.settle(text)
	c.next, c.openLen, c.openSum = c.read(text), len(text), maphash.String(seed, text)
}

// Count is how far the job is; ok is false when nobody can tell.
func (c *Counter) Count() (n Count, ok bool) {
	now := *c
	now.forms = slices.Clone(c.forms)
	now.apply(c.next, false)
	if n, ok = now.loop(); !ok && now.done > 0 && (now.run != 0 || now.done == now.total) {
		return Count{now.done, now.total, true}, true
	}
	return n, ok
}

var seed = maphash.MakeSeed()

// settle ends the open line: text is the same one grown, which says it all again, or the program wrote over it.
func (c *Counter) settle(text string) {
	if n := c.openLen; n > 0 && (len(text) < n || maphash.String(seed, text[:n]) != c.openSum) {
		c.apply(c.next, true)
	}
	c.next, c.openLen = change{}, 0
}

// apply takes what a line says. One that has not ended can still get its percentage.
func (c *Counter) apply(ch change, ended bool) {
	if ch.kind != nothing {
		c.lines++
	}
	switch ch.kind {
	case header:
		c.run, c.done, c.total, c.plan = ch.run, min(ch.add, ch.total), ch.total, 0
		c.over, c.blind, c.off, c.epochs, c.forms = false, false, false, false, nil
	case result:
		if c.run == pytest && ch.most == 0 {
			c.blind = c.blind || ended
			if c.blind {
				return
			}
		}
		if c.over {
			return
		}
		if ch.run != 0 {
			c.run = ch.run
		}
		c.done = min(max(c.done+ch.add, ch.least), c.total)
		if ch.most > 0 {
			c.done = min(c.done, ch.most)
		}
	case report:
		c.over = true
	case end:
		c.run = 0
	case plan:
		if !c.loose {
			c.plan = ch.total
		}
		c.loose = false
	case loose:
		c.loose = true
	case noTotal:
		c.off, c.epochs, c.forms = true, false, nil
	case epoch:
		c.epochs = true
	case share:
		c.share(ch.form)
	}
	if c.run != pytest && c.done == c.total {
		c.run = 0 // what comes now is no result
	}
}

func (c *Counter) share(f form) {
	i := slices.IndexFunc(c.forms, func(old form) bool { return old.key == f.key && old.total == f.total })
	if i < 0 { // a build and a crawler find more to do on their way: [13/48], [60/211]
		i = slices.IndexFunc(c.forms, func(old form) bool {
			return old.key == f.key && !old.gone && old.tail == f.tail && old.total < f.total && old.done <= f.done
		})
	}
	if i < 0 {
		if len(c.forms) < c.most || c.forget() {
			f.moved, f.first, f.last, f.pause = f.sure, c.lines, c.lines, 1
			c.forms = append(c.forms, f)
		}
		return
	}
	old := &c.forms[i]
	if old.gone = old.gone || f.done < old.done && !old.sure; old.gone {
		return
	}
	old.moved = old.moved || f.sure || f.done > old.done && (f.outer || f.tail == old.tail)
	old.sure = old.sure || f.sure
	old.pause = max(old.pause, c.lines-old.last)
	old.last, old.done, old.total, old.tail = c.lines, f.done, f.total, f.tail
}

// loop finds the outermost loop that goes on as it did before: it came within twice its longest pause. One that stopped coming
// can be around what came after it, as a training is around its tests: then nobody can tell how far the work is.
func (c *Counter) loop() (n Count, ok bool) {
	named := c.epochs || slices.ContainsFunc(c.forms, func(f form) bool { return f.outer && !f.gone })
	for _, f := range c.forms {
		switch {
		case f.gone:
		case f.moved && c.lines-f.last < 2*f.pause:
			if named && !f.outer {
				continue
			}
			n, ok = Count{Done: f.done, Total: f.total}, true
			if f.done < f.total {
				return n, true
			}
		case !c.left(f):
			return Count{}, false
		}
	}
	return n, ok
}

// left tells whether the work of a form that stopped coming is over, or was given up: it is away ten times as long as it ran.
// One that came once was no loop, but "image 1/20" can be one whose first round still runs.
func (c *Counter) left(f form) bool {
	return f.done == f.total || (f.moved || f.done > 1) && c.lines-f.last > 10*(f.last-f.first)
}

// forget makes room for one form more.
func (c *Counter) forget() bool {
	i := slices.IndexFunc(c.forms, c.left)
	if i < 0 {
		i = slices.IndexFunc(c.forms, func(f form) bool { return f.gone })
	}
	if i >= 0 {
		c.forms = slices.Delete(c.forms, i, i+1)
	}
	return i >= 0
}

func (c *Counter) read(line string) change {
	text := strings.TrimSpace(line)
	if text == "" {
		return change{}
	}
	if line[0] != ' ' && line[0] != '\t' { // TAP puts spaces in front of the tests inside a test
		if ch := c.begin(text); ch.kind != nothing {
			return ch
		}
	}
	switch c.run {
	case pytest:
		return pytestResult(text, c.total)
	case playwright, playwrightNames:
		return playwrightResult(text, c.total, c.run == playwright)
	case cargo:
		return cargoResult(text, c.total)
	case tap:
		return change{kind: other}
	}
	switch {
	case c.off:
		return change{kind: other}
	case saysNoTotal(text):
		return change{kind: noTotal}
	}
	return shareOf(text)
}

// begin finds the line with which a runner says how many tests there are, and all of TAP, whose plan is one.
func (c *Counter) begin(text string) change {
	switch text[0] {
	case 'c':
		// pytest: "collected 10 items / 2 deselected / 8 selected"
		rest, ok := strings.CutPrefix(strings.TrimPrefix(text, "collecting ... "), "collected ")
		if !ok {
			break
		}
		parts := strings.Split(rest, " / ")
		n, unit := number(parts[0])
		if unit != " items" && unit != " item" {
			break
		}
		for _, p := range parts[1:] {
			if k, what := number(p); what == " selected" {
				n = k
			}
		}
		return begins(pytest, n)
	case 'R':
		if rest, ok := strings.CutPrefix(text, "Running "); ok {
			if n, unit := number(rest); strings.HasPrefix(unit, " tests using ") || strings.HasPrefix(unit, " test using ") {
				return begins(playwright, n)
			}
		}
	case 'r':
		if rest, ok := strings.CutPrefix(text, "running "); ok {
			if n, unit := number(rest); unit == " tests" || unit == " test" {
				return begins(cargo, n)
			}
		}
	case '1':
		if rest, ok := strings.CutPrefix(text, "1.."); ok && c.run == 0 {
			if n, rest := number(rest); n > 0 && rest == "" {
				return change{kind: plan, total: n}
			}
		}
	case 'o', 'n':
		rest, ok := strings.CutPrefix(strings.TrimPrefix(text, "not "), "ok")
		if !ok || rest != "" && (len(rest) < 2 || rest[0] != ' ' || rest[1] != '-' && !digit(rest[1])) {
			break
		}
		switch {
		case c.run == tap:
			return change{kind: result, add: 1}
		case c.run != 0:
		case c.plan > 0:
			return change{kind: header, run: tap, total: c.plan, add: 1}
		default:
			return change{kind: loose}
		}
	}
	return change{}
}

func begins(run runner, total int64) change {
	if total < 1 {
		return change{}
	}
	return change{kind: header, run: run, total: total}
}

// saysNoTotal finds go test, also with -v and -json, vitest, jest, and node --test: they say how many tests there were.
func saysNoTotal(text string) bool {
	for _, start := range [...]string{"=== RUN ", "--- PASS: ", "--- FAIL: ", "--- SKIP: ", "ok  \t", "FAIL\t", "?   \t", "RUN  v", "PASS ", "FAIL ", "TAP version "} {
		if strings.HasPrefix(text, start) {
			return true
		}
	}
	return text[0] == '{' && strings.Contains(text, `"Action":"`)
}

// pytestResult reads "tests/test_a.py ..F.   [ 60%]" and "tests/test_a.py::test_b PASSED [ 61%]". The percentage is that of
// the tests with a result, without what is behind its point. It puts right what the letters cannot say.
func pytestResult(text string, total int64) change {
	if strings.HasPrefix(text, "===") {
		if strings.Contains(text, " in ") { // "=== 9 passed, 1 failed in 0.12s ==="
			return change{kind: end}
		}
		return change{kind: report}
	}
	ch := change{kind: result}
	if strings.HasSuffix(text, "%]") {
		if p, start, ok := percentBefore(text, len(text)-2); ok {
			if before := strings.TrimRight(text[:start], " "); strings.HasSuffix(before, "[") {
				ch.least, ch.most = (p*total+99)/100, max(1, ((p+1)*total+99)/100-1)
				text = strings.TrimRight(before[:len(before)-1], " ")
			}
		}
	}
	if _, test, ok := strings.Cut(text, "::"); ok {
		for _, word := range [...]string{" PASSED", " FAILED", " SKIPPED", " XFAIL", " XPASS", " ERROR"} {
			if _, rest, ok := strings.Cut(test, word); ok && (rest == "" || rest[0] == ' ') {
				ch.add = 1
				break
			}
		}
		return ch
	}
	if i := strings.IndexByte(text, ' '); i > 0 && strings.IndexByte(text[:i], '.') > 0 {
		text = text[i+1:]
	}
	if strings.Trim(text, pytestDots) == "" {
		for i := range len(text) { // an E behind another letter can be the end of the same test
			if i == 0 || text[i] != 'E' {
				ch.add++
			}
		}
	}
	return ch
}

const pytestDots = ".FEsxX"

// playwrightResult reads the reporters list ("✓   5 a.spec.ts:2:1 › name (24ms)"), line ("[5/10] name") and dot ("··F·"),
// where a test can print between the dots. A test that is tried again counts with its first try in a list and with its last
// one in dots.
func playwrightResult(text string, total int64, dots bool) change {
	if rest, ok := strings.CutPrefix(text, "["); ok {
		if n, rest := number(rest); strings.HasPrefix(rest, "/") {
			if of, rest := number(rest[1:]); of == total && strings.HasPrefix(rest, "]") {
				return change{kind: result, run: playwrightNames, least: n}
			}
		}
		return change{kind: other}
	}
	for _, mark := range [...]string{"✓ ", "✘ ", "- "} {
		if rest, ok := strings.CutPrefix(text, mark); ok {
			n, rest := number(strings.TrimLeft(rest, " "))
			if n < 1 || !strings.HasPrefix(rest, " ") || strings.Contains(rest, "(retry #") {
				return change{kind: other}
			}
			return change{kind: result, run: playwrightNames, add: 1}
		}
	}
	if !dots {
		return change{kind: other}
	}
	ch := change{kind: result}
	if strings.Trim(text, "·F×T°±") == "" {
		for _, r := range text {
			if r != '×' {
				ch.add++
			}
		}
		return ch
	}
	inner := strings.TrimLeft(text, "·")
	ch.add = int64(len(text)-len(strings.TrimRight(inner, "·"))) / int64(len("·"))
	return ch
}

// cargoResult reads "test a::b ... ok", also where the test printed into the line, and cargo test -q: "..i.. 87/300".
func cargoResult(text string, total int64) change {
	if strings.HasPrefix(text, "test ") && strings.Contains(text, " ... ") {
		return change{kind: result, add: 1}
	}
	rest := strings.TrimLeft(text, ".iF")
	if rest == "" {
		return change{kind: result, add: int64(len(text))}
	}
	if len(rest) < len(text) && rest[0] == ' ' {
		if n, rest := number(rest[1:]); strings.HasPrefix(rest, "/") {
			if of, rest := number(rest[1:]); of == total && rest == "" {
				return change{kind: result, least: n, most: n}
			}
		}
	}
	return change{kind: other}
}

// shareOf reads a line of a program that is no known runner: "Epoch 12/300", "12 of 300", "62%".
func shareOf(text string) change {
	if title := strings.Trim(text, " :-=*#"); len(title) > 6 && strings.EqualFold(title[:6], "epoch ") {
		if n, rest := number(title[6:]); n >= 0 && rest == "" {
			return change{kind: epoch}
		}
	}
	// pytest -q has no header, and its percentage is one of the tests.
	if strings.HasSuffix(text, "%]") {
		if p, start, ok := percentBefore(text, len(text)-2); ok {
			dots, _ := strings.CutSuffix(strings.TrimRight(text[:start], " "), "[")
			dots = strings.TrimRight(dots, " ")
			if dots != "" && strings.Trim(dots, pytestDots) == "" {
				return change{kind: share, form: form{key: brackets, done: p, total: 100, sure: true}}
			}
		}
	}
	at, ok := pairIn(text)
	if !ok {
		if at, ok = percentIn(text); !ok {
			return change{kind: other}
		}
	}
	before, after := text[:at.start], text[at.end:]
	w, behind := wordsOf(before), firstWord(after)
	switch {
	case w.part:
		return change{kind: epoch}
	case w.never || never[behind]:
	case measures[w.last] && (at.percent || w.beside): // "Accuracy: 9600/10000"
	case w.measure && units[behind]: // "GPU 0: 11/24 GB"
	case w.last != "" && !w.beside && numbered(before): // "Train: 0 [50/1251"
	case at.percent && before == "" && wordsOf(clause(after)).measure: // "23% of the cpu"
	case at.percent && before != "" && after == "" && !w.works(): // "accuracy is 62%"
	default:
		return change{kind: share, form: formOf(at, w, before, after)}
	}
	return change{kind: other}
}

func formOf(at place, w words, before, after string) form {
	f := form{key: w.sum, done: at.done, total: at.total, outer: w.outer}
	inBrackets := strings.HasSuffix(strings.TrimRight(before, " "), "[") && strings.HasPrefix(strings.TrimLeft(after, " "), "]")
	switch {
	case at.percent && inBrackets:
		f.key = brackets
	case !inBrackets:
		f.tail = tailOf(after)
	}
	// "Epoch 2/3" alone, or with steps behind it, comes while the second one runs. A bar counts those that are done.
	if w.outer && f.done > 0 && strings.IndexByte(before, '%') < 0 {
		if _, steps := pairIn(after); steps || tailOf(after) == sumStart {
			f.done--
		}
	}
	return f
}

// place is where a line says how far the work is.
type place struct {
	start, end  int
	done, total int64
	percent     bool
}

// pairIn finds the first "12/300" or "12 of 300" that is no part of a date, a path, a version or a longer number.
func pairIn(text string) (place, bool) {
	slash, slashOK := pairWith(text, "/")
	of, ofOK := pairWith(text, " of ")
	if ofOK && (!slashOK || of.start < slash.start) {
		return of, true
	}
	return slash, slashOK
}

func pairWith(text, sign string) (place, bool) {
	for from := 0; ; {
		i := strings.Index(text[from:], sign)
		if i < 0 {
			return place{}, false
		}
		i += from
		from = i + len(sign)
		x, y := i, from
		if sign == "/" && x > 0 && text[x-1] == ' ' {
			x--
		}
		if sign == "/" && y < len(text) && text[y] == ' ' {
			y++
		}
		start := x
		for start > 0 && x-start <= digitsMax && digit(text[start-1]) {
			start--
		}
		done, _ := number(text[start:x])
		total, rest := number(text[y:])
		end := len(text) - len(rest)
		if done < 0 || total < 2 || done > total || !alone(text[:start], rest) || date(text[start:x], text[y:end], rest) {
			continue
		}
		return place{start: start, end: end, done: done, total: total}, true
	}
}

// alone tells whether a number between these two is a whole one, and no part of a word, a path, a version or an address.
func alone(before, after string) bool {
	if n := len(before); n > 0 {
		switch b := before[n-1]; {
		case digit(b) || letter(b) || strings.IndexByte("./\\-+_,", b) >= 0:
			return false
		case b == ':' && n > 1 && digit(before[n-2]):
			return false
		}
	}
	if after == "" {
		return true
	}
	switch a := after[0]; {
	case digit(a) || letter(a) || strings.IndexByte("/\\-_%", a) >= 0:
		return false
	case a == '.' || a == ',' || a == ':':
		return len(after) == 1 || !digit(after[1])
	}
	return true
}

// date tells whether a pair is the date in front of a time: "24/12 10:00:01".
func date(x, y, rest string) bool {
	return len(x) == 2 && len(y) == 2 && x <= "31" && y <= "31" &&
		len(rest) > 5 && (rest[0] == ' ' || rest[0] == 'T') && digit(rest[1]) && digit(rest[2]) && rest[3] == ':' && digit(rest[4])
}

// percentIn finds "62%" at the start or the end of a line, alone in brackets or in front of a bar ("name: 62%|###  |").
func percentIn(text string) (place, bool) {
	for from := 0; ; {
		i := strings.IndexByte(text[from:], '%')
		if i < 0 {
			return place{}, false
		}
		i += from
		from = i + 1
		p, start, ok := percentBefore(text, i)
		if !ok || !alone(text[:start], text[from:]) {
			continue
		}
		before, after := strings.TrimRight(text[:start], " \t"), text[from:]
		if before == "" || after == "" || strings.HasPrefix(after, "|") || strings.HasSuffix(before, "[") && strings.HasPrefix(after, "]") {
			return place{start: start, end: from, done: p, total: 100, percent: true}, true
		}
	}
}

// percentBefore reads the number that ends at i, "62" or "62.5", as a whole one.
func percentBefore(text string, i int) (p int64, start int, ok bool) {
	start = i
	for start > 0 && i-start <= digitsMax && (digit(text[start-1]) || text[start-1] == '.') {
		start--
	}
	p, rest := number(text[start:i])
	return p, start, p >= 0 && p <= 100 && (rest == "" || rest[0] == '.' && strings.Count(rest, ".") == 1)
}

// numbered tells whether the bracket at the end of a text stands behind a number that has no total: "Train: 0 [".
func numbered(before string) bool {
	head, ok := strings.CutSuffix(strings.TrimRight(before, " "), "[")
	head = strings.TrimRight(head, " ")
	name := strings.TrimRight(head, "0123456789")
	return ok && len(name) < len(head) && alone(name, "")
}

// words is what stands in front of a number.
type words struct {
	sum     uint64 // of all letters
	last    string
	beside  bool // no other number is between the last word and this one
	outer   bool // it names an epoch or a frame
	part    bool // that has a number of its own, without a total: this one counts something inside of it
	measure bool // one of them names a measure
	never   bool // one of them says that this is no progress
}

func wordsOf(text string) words {
	w := words{sum: sumStart}
	for i := 0; i < len(text); {
		start := i
		if digit(text[i]) {
			for i < len(text) && (digit(text[i]) || text[i] == '.') {
				i++
			}
			w.beside = false
			w.part = w.part || w.outer && (i == len(text) || text[i] != '%') // "Epochs: 10%|#  | 1/10" is one of all
			continue
		}
		if !letter(text[i]) {
			i++
			continue
		}
		for ; i < len(text) && letter(text[i]); i++ {
			w.sum = sum(w.sum, text[i])
		}
		w.last, w.beside = low(text[start:i]), true
		w.measure, w.never = w.measure || measures[w.last], w.never || never[w.last]
		switch w.last {
		case "epoch", "epochs", "fold", "folds", "frame", "frames", "fra":
			w.outer = true
		}
	}
	return w
}

func firstWord(text string) string {
	text = strings.TrimLeft(text, " ")
	i := 0
	for i < len(text) && letter(text[i]) {
		i++
	}
	return low(text[:i])
}

// clause is a text up to its first comma, bracket or the like.
func clause(text string) string {
	if i := strings.IndexAny(text, ",;:.|([{"); i >= 0 {
		return text[:i]
	}
	return text
}

// low is a word in small letters, "" when it is longer than each that this package knows.
func low(word string) string {
	if len(word) > 12 {
		return ""
	}
	return strings.ToLower(word)
}

func set(text string) map[string]bool {
	m := map[string]bool{}
	for _, word := range strings.Fields(text) {
		m[word] = true
	}
	return m
}

var (
	// measures say how good or how full something is, not how far.
	measures = set(`acc accuracy auc battery confidence correct coverage cpu disk f failed failing gpu hit hits idle iou load loss
		map mem memory missing passed passing precision probability ram rate ratio recall remaining score solved swap usage used using
		util utilization vram won`)
	units = set("b kb mb gb tb kib mib gib tib")
	works = set("complete completed done download downloaded finished processed progress rendered upload uploaded")
	// never: how often something was tried, or how long it did not get better.
	never = set("attempt attempts best improvement patience retries retry retrying tries try waiting")
)

// works tells whether a percentage alone behind these words is one of the work: "Rendering 62%", "Upload: 62%".
func (w words) works() bool {
	return w.beside && !w.measure && (works[w.last] || len(w.last) > 5 && strings.HasSuffix(w.last, "ing"))
}

// tailOf sums the letters behind a number, without what is in brackets: bars and times stand there, and they change.
func tailOf(text string) uint64 {
	s, depth := uint64(sumStart), 0
	for i := range len(text) {
		switch b := text[i]; {
		case b == '[':
			depth++
		case b == ']':
			depth = max(depth-1, 0)
		case depth == 0 && letter(b):
			s = sum(s, b)
		}
	}
	return s
}

// The sum is FNV-1a. brackets is the key of a percentage in brackets, whatever stands around it.
const (
	sumStart = 14695981039346656037
	brackets = 1
)

func sum(s uint64, b byte) uint64 { return (s ^ uint64(b|0x20)) * 1099511628211 }

func digit(b byte) bool  { return b >= '0' && b <= '9' }
func letter(b byte) bool { return b|0x20 >= 'a' && b|0x20 <= 'z' }

const digitsMax = 9

// number reads the digits at the start of a text: -1 with none and with more than digitsMax.
func number(text string) (n int64, rest string) {
	i := 0
	for ; i < len(text) && digit(text[i]); i++ {
		if i == digitsMax {
			return -1, text
		}
		n = n*10 + int64(text[i]-'0')
	}
	if i == 0 {
		return -1, text
	}
	return n, text[i:]
}
