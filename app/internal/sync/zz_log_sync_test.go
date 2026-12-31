//go:build zzlog

package sync

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	gosync "sync"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var (
	zzMu   gosync.Mutex
	zzLogs = map[*cluster][]func(p string) string{}
)

func zzNote(c *cluster, line func(p string) string) {
	zzMu.Lock()
	defer zzMu.Unlock()
	zzLogs[c] = append(zzLogs[c], line)
}

func zzStepNote(w *world, a act) { zzNote(w.c, func(string) string { return "STEP " + a.String() }) }

func (s *testStorage) Commit(ctx context.Context, ns string, req contract.CommitRequest) (contract.CommitResult, error) {
	res, err := s.zzCommit(ctx, ns, req)
	zzNote(s.c, func(p string) string {
		var b strings.Builder
		for i, ch := range req.Changes {
			if inOrAt(p, ch.Path) || inOrAt(ch.Path, p) || ch.From != "" && inOrAt(p, ch.From) || ch.MovedFrom != "" && inOrAt(p, ch.MovedFrom) {
				fmt.Fprintf(&b, " %s %s", ch.Op, ch.Path)
				if ch.From+ch.MovedFrom != "" {
					fmt.Fprintf(&b, " from %s%s", ch.From, ch.MovedFrom)
				}
				if ch.Base != nil {
					fmt.Fprintf(&b, " base %+v", *ch.Base)
				}
				if i < len(res.Results) {
					fmt.Fprintf(&b, " -> %+v", res.Results[i])
				}
				b.WriteString(";")
			}
		}
		if b.Len() == 0 {
			return ""
		}
		return fmt.Sprintf("  %s (%d changes) seq %d err %v:%s", s.id, len(req.Changes), res.Seq, err, b.String())
	})
	return res, err
}

func init() {
	at := regexp.MustCompile(` (?:is back|edits met) at ([^,]+), and`)
	zzPrint = func(w *world) {
		zzMu.Lock()
		defer zzMu.Unlock()
		seen := 0
		for _, bad := range w.wrong {
			m := at.FindStringSubmatch(bad)
			if m == nil || seen == 1 {
				continue
			}
			seen++
			var b strings.Builder
			for _, f := range zzLogs[w.c] {
				if line := f(m[1]); line != "" {
					b.WriteString(line[:min(len(line), 700)] + "\n")
				}
			}
			fmt.Printf("LOG of %s\n%sENDLOG\n", m[1], b.String())
		}
	}
}
