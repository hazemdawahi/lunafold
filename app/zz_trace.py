import re,glob
for f in glob.glob('*.go'):
    if f.endswith('_test.go') or f=='zz_trace.go': continue
    t=open(f).read(); o=t
    t=re.sub(r'^(\t+)e\.refetch\[([^=\n]*)\] = .*$',lambda m:f'{m.group(1)}traceAsk({m.group(2)})\n{m.group(0)}',t,flags=re.M)
    if f=='signed_in.go':
        t=t.replace('''	plan := e.signed.plan(h, checks, last.now)
''','''	plan := e.signed.plan(h, checks, last.now)
	if traceOn && (strings.HasSuffix(p, "-wal") || strings.Contains(p, "outputs")) {
		text := ""
		for _, c := range checks {
			text += fmt.Sprintf(" {stamp %d before %d why %q entry %v by %s}", c.K.Stamp, c.Signed.Before, c.Why, c.Entry != nil, c.By.Name)
		}
		for _, s := range plan.Steps {
			text += fmt.Sprintf(" do %v stamp %d", s.Do, s.In.K.Stamp)
		}
		fmt.Printf("TRACE %p %s usePath now %v absent %v op %v here %v k %+v:%s send %v rec %v result %v\\n", e, p, last.now, last.absent, last.op, h.Is, k, text, plan.Send, e.recs[p] != nil, e.isResult(p))
	}
''')
    if f=='results.go':
        t=t.replace('''	seq, rest, err := e.commitResults(contract.WithUpload(ctx, false), batch)
''','''	seq, rest, err := e.commitResults(contract.WithUpload(ctx, false), batch)
	if traceOn {
		fmt.Printf("TRACE commitResults of %d: seq %d, rest %d, err %v (%s)\\n", len(batch), seq, len(rest), err, contract.CodeOf(err))
		for _, c := range batch {
			fmt.Printf("TRACE   %s rec %+v folder %+v base %+v\\n", c.path, e.recs[c.path], e.recs[parentOf(c.path)], c.base)
		}
	}
''',1)
        t=t.replace('''	case r.comes(): // another''','''	case r.comes() && traceSays("comes", p, r): // another''',1)
        t=t.replace('''		l.Waits = true // another device''','''		traceSays("came since", f.path, r)
		l.Waits = true // another device''',1)
        t=t.replace('''		l.Waits = true
	} else {
		l.stays(f.path, f.st, contract.JobResultUnreadable)''','''		traceSays("moves", f.path, nil)
		l.Waits = true
	} else {
		l.stays(f.path, f.st, contract.JobResultUnreadable)''',1)
        t=t.replace('''	items := conflictItems(err)
	for _, ci := range items {
''','''	items := conflictItems(err)
	for _, ci := range items {
		if traceOn {
			fmt.Printf("TRACE conflict %s, the hub has %+v, known %+v, on top %+v\\n", ci.Path, ci.Current, e.recs[ci.Path], e.onTop[ci.Path])
		}
''',1)
    if t!=o:
        if 'fmt.' in t and '"fmt"' not in t: t=t.replace('import (','import (\n\t"fmt"',1)
        open(f,'w').write(t)
open('zz_trace.go','w').write('''package sync

import (
	"fmt"
	"os"
	"runtime"
	"strings"
)

var traceOn = os.Getenv("LUNAFOLD_TRACE") != ""

func traceSays(what, p string, r *record) bool {
	if traceOn {
		fmt.Printf("TRACE %s %s %+v\\n", what, p, r)
	}
	return true
}

func traceAsk(p string) {
	if !traceOn || !strings.HasSuffix(p, "-wal") && !strings.Contains(p, "outputs") {
		return
	}
	pcs := make([]uintptr, 6)
	text := ""
	fr := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs)])
	for {
		f, more := fr.Next()
		text += fmt.Sprintf(" %s:%d", f.Function[strings.LastIndex(f.Function, ".")+1:], f.Line)
		if !more {
			break
		}
	}
	fmt.Println("TRACE asks", p, text)
}
''')
