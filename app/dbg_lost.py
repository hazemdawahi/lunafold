p='internal/sync/signed_in.go'
s=open(p).read()
a="	n := len(checks)\n	again := n > 0"
assert s.count(a)==1
s=s.replace(a,'''	if strings.HasSuffix(p, "/index") && inGit(p) {
		out := fmt.Sprintf("DBG %s %s now %v op %s lost %d k %s %d saw %d is %d send %v", e.deviceName(), p, last.now, last.op, len(e.lost), k.By, k.Stamp, k.Saw, h.Is, plan.Send)
		for i, c := range checks {
			out += fmt.Sprintf(" | %s %q v%d", c.K.By, c.Why, list[i].seq)
			if c.Signed != nil {
				out += fmt.Sprintf(" %s %d before %d", c.Signed.By, c.Signed.Stamp, c.Signed.Before)
			}
		}
		for _, st := range plan.Steps {
			out += fmt.Sprintf(" -> %d %d", st.Do, st.In.K.Stamp)
		}
		fmt.Println(out, "not", len(plan.Not))
	}
'''+a)
if '"fmt"' not in s: s=s.replace('import (\n','import (\n\t"fmt"\n',1)
if '"strings"' not in s: s=s.replace('import (\n','import (\n\t"strings"\n',1)
open(p,'w').write(s)
