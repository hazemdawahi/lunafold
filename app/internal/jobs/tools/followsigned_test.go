package tools

import (
	"context"
	"math/rand/v2"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/signed/signedtest"
)

const devMini = "dev_mini"

// signedLine is a hub in the wrong hands between two computers and My PC, which reads a real output and signs what it says of it.
type signedLine struct {
	*liar
	p     *printed
	wrong func() string
	lied  bool // in this look
	gave  []contract.SignedAnswer
	kept  *contract.Signed
}

func newSignedLine(p *printed) *signedLine {
	l := &liar{list: signedtest.New(signedtest.Computer(devSelf, "MacBook Air"), signedtest.Computer(devMini, "Mac mini"), signedtest.Computer(devPC, "My PC"))}
	l.pc = l.list.Book(devPC)
	return &signedLine{liar: l, p: p}
}

func (s *signedLine) job() contract.JobRef {
	j := contract.JobRef{JobID: s.p.id, SpaceID: realSpace, Cwd: "model", Name: "python train.py", StartedAt: time.Now().UnixMilli() - 1000}
	if s.p.over {
		j.EndedAt, j.EndSeq = num(time.Now().UnixMilli()), num(90)
	}
	return j
}

func (s *signedLine) Jobs(context.Context) (contract.JobsResponse, error) {
	return contract.JobsResponse{Reports: []contract.Signed{s.report(devPC, contract.ReportText{At: time.Now().UnixMilli(), Jobs: []contract.JobRef{s.job()}})}}, nil
}

// ends is what the machine sends when the command has ended.
func (s *signedLine) ends(t *testing.T) {
	out, err := s.p.store.Read(t.Context(), s.p.id, contract.JobRead{Max: contract.JobEndKeepBytes})
	if err != nil {
		t.Fatal(err)
	}
	r := s.report(devPC, contract.ReportText{At: time.Now().UnixMilli(), Jobs: []contract.JobRef{s.job()}, End: &contract.JobKeptEnd{From: out.From, Size: out.Size, Text: out.Text}})
	s.kept = &r
}

func (s *signedLine) JobOutput(_ context.Context, _, id, ask string, part contract.JobRead, wait time.Duration) (contract.SignedAnswer, error) {
	wrong := s.wrong()
	if wrong == "the hub is away" {
		return contract.SignedAnswer{}, contract.NewError(contract.CodeUnavailable, "")
	}
	if wrong == "the machine is away" && s.kept != nil {
		return contract.SignedAnswer{Kept: s.kept}, nil
	}
	q := contract.AnswerText{Ask: ask, Of: contract.OfRead, Job: id, Find: part.Find}
	if part.From != nil {
		q.From = num(*part.From)
	} else {
		q.Tail = num(int64(part.Max))
	}
	lie := true
	switch {
	case wrong == "another byte was asked" && q.From != nil:
		q.From = num(max(0, *q.From+int64(s.p.rnd.IntN(400))-200))
		lie = *q.From != *part.From
	case wrong == "the end was asked" && q.From != nil:
		q.From, q.Tail = nil, num(contract.JobToolChars)
	case wrong == "for another question":
		q.Ask = signed.NewAsk()
	case wrong == "for another command":
		q.Job = contract.NewID(contract.IDPrefixJob, time.Now())
	default:
		lie = false
	}
	// From here on it is My PC (jobhost.Host.read).
	read := contract.JobRead{Max: contract.JobReadMaxBytes}
	if q.From != nil {
		read = contract.JobRead{From: q.From, Max: contract.JobToolChars, Follow: true}
	} else {
		read.Max = int(min(max(*q.Tail, 1), contract.JobReadMaxBytes))
	}
	if s.p.over || q.From == nil || int64(s.p.raw.Len()) > *q.From {
		wait = 0
	}
	time.Sleep(wait)
	out, err := s.p.store.Read(context.Background(), s.p.id, read)
	if err != nil {
		s.p.t.Fatal(err)
	}
	q.At = time.Now().UnixMilli()
	job := s.job()
	job.JobID = q.Job
	a, err := signed.Answer(s.pc, q, &contract.JobReadResult{Job: job, From: out.From, To: out.To, Size: out.Size, Text: out.Text, Gone: out.Gone}, nil)
	if err != nil {
		s.p.t.Fatal(err)
	}
	old := s.gave
	s.gave = append(s.gave, a)
	changed := *a.Answer
	switch {
	case wrong == "the answer is lost":
		return contract.SignedAnswer{}, context.DeadlineExceeded
	case wrong == "an old answer" && len(old) > 0: // also one that the other computer got
		a, lie = old[s.p.rnd.IntN(len(old))], true
	case wrong == "a letter was changed" && strings.Contains(changed.Text, "e"):
		changed.Text = strings.Replace(changed.Text, "e", "x", 1+s.p.rnd.IntN(3))
		a, lie = contract.SignedAnswer{Answer: &changed}, true
	case wrong == "a line was left out" && strings.Count(changed.Text, `\n`) > 1:
		first := strings.Index(changed.Text, `\n`)
		next := first + 2 + strings.Index(changed.Text[first+2:], `\n`)
		changed.Text = changed.Text[:first] + changed.Text[next:]
		a, lie = contract.SignedAnswer{Answer: &changed}, true
	case wrong == "no signature":
		changed.Sig = ""
		a, lie = contract.SignedAnswer{Answer: &changed}, true
	}
	s.lied = s.lied || lie
	return a, nil
}

var goneOf = regexp.MustCompile(`Bytes (\d+) to (\d+) are gone: My PC keeps the beginning and the newest part\.`)

// over takes the reader behind a hole that the answer names. Only bytes that are gone may be left out.
func (r *reader) over(answer, raw string) {
	r.t.Helper()
	gone, part := goneOf.FindStringSubmatch(answer), partOf.FindStringSubmatch(answer)
	if gone == nil || part == nil {
		return
	}
	if from, _ := strconv.ParseInt(part[1], 10, 64); from > r.at {
		if strings.Trim(raw[r.at:from], "\x00") != "" {
			r.t.Fatalf("bytes %d to %d were left out, and there is something in them: %.300s", r.at, from, answer)
		}
		r.text, r.at = r.text+raw[r.at:from], from
	}
}

// hole prints text up to the end of a block of the disk, and then a middle that the keeper gave back. It returns what of text is left.
func (p *printed) hole(text []byte) []byte {
	const block = 4096
	n := block - p.raw.Len()%block
	if n > len(text) {
		return text
	}
	whole := n
	for whole > 0 && whole < len(text) && !utf8.RuneStart(text[whole]) {
		whole--
	}
	p.print(string(text[:whole]) + strings.Repeat("z", n-whole))
	from := int64(p.raw.Len())
	if err := os.Truncate(p.file, from+256*block); err != nil {
		p.t.Fatal(err)
	}
	p.raw.WriteString(strings.Repeat("\x00", 256*block))
	p.print("z")
	f, err := os.Open(p.file)
	if err != nil {
		p.t.Fatal(err)
	}
	defer f.Close()
	if gone := jobs.Gone(f); gone == nil || gone.From != from || gone.To != from+256*block {
		p.t.Fatalf("this disk gives no middle back: %+v", gone)
	}
	return text[whole:]
}

// Two computers follow one output through a hub that loses, repeats, swaps and changes answers, asks for other bytes, and gives the kept
// end although the machine is there. Each of them has each byte once and in its place; nothing of a lie is shown, and nothing that is
// honest is refused. A part begins in a line, in a letter and at the output's end as it comes, and some outputs were cut at their limit.
func TestTwoFollowThroughAHubThatLies(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("an output is emptied at its limit there")
	}
	const pieces, seeds = 6, 40
	alphabet := []rune("abcdefghijklmnopqrstuvwxyz     0123456789.,=\"\\<>&äß漢字🙂\t")
	faults := []string{"the hub is away", "the machine is away", "the answer is lost", "an old answer", "another byte was asked", "the end was asked",
		"for another question", "for another command", "a letter was changed", "a line was left out", "no signature"}
	var cuts atomic.Int64
	t.Cleanup(func() {
		if t.Logf("%d outputs were cut", cuts.Load()); cuts.Load() < pieces {
			t.Error("too few outputs were cut")
		}
	})
	for piece := range pieces {
		t.Run(strconv.Itoa(piece), func(t *testing.T) {
			t.Parallel()
			p := newPrinted(t, nil)
			for seed := range seeds {
				synctest.Test(t, func(t *testing.T) {
					rnd := rand.New(rand.NewPCG(uint64(piece), uint64(seed)))
					p.begin()
					p.rnd = rnd
					hub := newSignedLine(p)
					hub.wrong = func() string {
						if rnd.IntN(2) > 0 {
							return ""
						}
						return faults[rnd.IntN(len(faults))]
					}
					var plan []byte
					for range 1 + rnd.IntN(80) {
						n := rnd.IntN(200)
						if rnd.IntN(40) == 0 {
							n = rnd.IntN(30000)
						}
						line := make([]rune, n)
						for i := range line {
							line[i] = alphabet[rnd.IntN(len(alphabet))]
						}
						plan = append(plan, string(line)+"\n"...)
					}
					if rnd.IntN(2) == 0 {
						plan = plan[:len(plan)-1]
					}
					cut := -1
					if seed%4 == 0 {
						cut = rnd.IntN(len(plan))
					}
					open := func(me string) *There {
						return thereOf(t, p.world, func(o *ThereOptions) { o.Hub = NewSigned(hub, hub.list.Book(me)) })
					}
					type one struct {
						me    string
						there *There
						r     *reader
						again bool
					}
					both := []*one{{me: devSelf, r: &reader{t: t}, again: true}, {me: devMini, r: &reader{t: t}, again: true}}
					for _, o := range both {
						o.there = open(o.me)
					}
					size := func() int64 { return int64(p.raw.Len()) }
					for looks := 0; !p.over || both[0].r.at < size() || both[1].r.at < size(); looks++ {
						if looks > 5000 {
							t.Fatalf("seed %d/%d: %d and %d of %d bytes after %d looks", piece, seed, both[0].r.at, both[1].r.at, size(), looks)
						}
						if len(plan) > 0 && rnd.IntN(2) == 0 {
							n := min(1+rnd.IntN(1+rnd.IntN(20000)), len(plan))
							if cut >= 0 && cut < n { // here the keeper gave a middle back, which begins and ends in a line
								before := len(plan)
								if plan = p.hole(plan); len(plan) < before {
									cuts.Add(1)
								}
								cut, n = -1, min(n, len(plan))
							}
							p.print(string(plan[:n]))
							plan = plan[n:]
							if cut -= n; cut < 0 {
								cut = -1
							}
						}
						if !p.over && len(plan) == 0 {
							p.over = true
							hub.ends(t)
						}
						o := both[rnd.IntN(2)]
						if o.r.at >= size() && p.over {
							continue
						}
						ask := JobsAsk{ID: p.id, Wait: true}
						if o.again || rnd.IntN(20) == 0 {
							o.there, ask.From = open(o.me), num(o.r.at)
						}
						hub.lied = false
						answer, err := o.there.Jobs(t.Context(), ask)
						if err != nil {
							t.Fatal(err)
						}
						raw := p.raw.String()
						if forged := strings.Contains(answer, "did not come from My PC as it was"); forged && !hub.lied {
							t.Fatalf("seed %d/%d, look %d: an honest answer was refused: %.300s", piece, seed, looks, answer)
						} else if forged && partOf.MatchString(answer) {
							t.Fatalf("seed %d/%d, look %d: a lie is shown: %.300s", piece, seed, looks, answer)
						}
						if strings.Contains(answer, wasEmptied) || strings.Contains(answer, "do not fit together") {
							t.Fatalf("seed %d/%d, look %d: nothing was emptied: %.300s", piece, seed, looks, answer)
						}
						o.r.over(answer, raw)
						heard := o.r.hears(answer, raw, ask.From != nil)
						o.again = ask.From != nil && !heard
						if o.r.text != raw[:o.r.at] {
							i := 0
							for i < len(o.r.text) && o.r.text[i] == raw[i] {
								i++
							}
							t.Fatalf("seed %d/%d, look %d: another output from byte %d on: %.80q, want %.80q\n%.300s", piece, seed, looks, i, o.r.text[i:], raw[i:], answer)
						}
					}
				})
			}
		})
	}
}

// The output is emptied while two follow it through that hub. Each hears it once, and then has all of what stands there now.
func TestTwoHearOnceThatItWasEmptied(t *testing.T) {
	p := newPrinted(t, nil)
	for seed := range 60 {
		synctest.Test(t, func(t *testing.T) {
			rnd := rand.New(rand.NewPCG(7, uint64(seed)))
			p.begin()
			p.rnd = rnd
			hub := newSignedLine(p)
			hub.wrong = func() string { return "" }
			p.print(strings.Repeat("the old output\n", 19)) // both stand behind a whole line, and no line of the new output begins at that byte
			var there [2]*There
			var r [2]*reader
			heard := [2]int{}
			for i, me := range []string{devSelf, devMini} {
				there[i], r[i] = thereOf(t, p.world, func(o *ThereOptions) { o.Hub = NewSigned(hub, hub.list.Book(me)) }), &reader{t: t}
				r[i].hears(lookAt(t, there[i], JobsAsk{ID: p.id, Wait: true, From: num(0)}), p.raw.String(), true)
			}
			p.empty()
			p.print("ERROR 1\n" + strings.Repeat("new\n", rnd.IntN(200)))
			faults := []string{"an old answer", "another byte was asked", "the end was asked", "a letter was changed", "a line was left out", "the answer is lost"}
			hub.wrong = func() string {
				if rnd.IntN(3) > 0 {
					return ""
				}
				return faults[rnd.IntN(len(faults))]
			}
			for looks := 0; heard[0] == 0 || heard[1] == 0 || r[0].at < int64(p.raw.Len()) || r[1].at < int64(p.raw.Len()); looks++ {
				if looks > 200 {
					t.Fatalf("seed %d: heard %v, at %d and %d of %d", seed, heard, r[0].at, r[1].at, p.raw.Len())
				}
				if rnd.IntN(4) == 0 {
					p.print("mor\n")
				}
				i := rnd.IntN(2)
				answer := lookAt(t, there[i], JobsAsk{ID: p.id, Wait: true})
				if strings.Contains(answer, wasEmptied) {
					heard[i]++
				} else if heard[i] == 0 && partOf.MatchString(answer) {
					t.Fatalf("seed %d: something new is shown before he hears that it begins anew: %.300s", seed, answer)
				}
				if r[i].hears(answer, p.raw.String(), false); heard[i] > 0 && r[i].text != p.raw.String()[:r[i].at] {
					t.Fatalf("seed %d: %.200q, want %.200q", seed, r[i].text, p.raw.String())
				}
			}
			if heard != [2]int{1, 1} {
				t.Fatalf("seed %d: they heard it %v times", seed, heard)
			}
		})
	}
}

// A page of any bytes, as a program can print them, reaches the reader through the signature as the machine read it.
func TestASignedAnswerKeepsEachByte(t *testing.T) {
	l, _ := newLiar()
	id := contract.NewID(contract.IDPrefixJob, time.Now())
	for name, text := range map[string]string{
		"control characters": strings.Repeat("\x1b", contract.JobReadMaxBytes), "quotes": strings.Repeat(`"\`, contract.JobReadMaxBytes/2),
		"html": strings.Repeat("<&>", contract.JobReadMaxBytes/3), "line separators": strings.Repeat("\u2028", contract.JobReadMaxBytes/3),
	} {
		q := contract.AnswerText{Ask: signed.NewAsk(), Of: contract.OfRead, Job: id, Tail: num(contract.JobReadMaxBytes), At: 1}
		size := int64(len(text))
		a, err := signed.Answer(l.pc, q, &contract.JobReadResult{Job: jobOf(id), To: size, Size: size, Text: text}, nil)
		if err != nil {
			t.Fatal(err)
		}
		var r contract.JobReadResult
		if _, err := (signed.Question{Machine: devPC, AnswerText: q}).Read(t.Context(), l.list.Book(devSelf), a.Answer, &r); err != nil || r.Text != text {
			t.Errorf("%s: %v, %d bytes of %d", name, err, len(r.Text), len(text))
		}
		raw, err := contract.Marshal(a)
		if err != nil || len(raw) > contract.WsMessageMaxBytes-1024 {
			t.Errorf("%s: the frame has %d bytes, %v", name, len(raw), err)
		}
	}
}
