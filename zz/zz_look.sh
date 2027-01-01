#!/bin/bash
# zz_look.sh <seed> ...: each three times, with what stands in the three files after each step
f=app/internal/sync/meet_git_story_test.go
sed -i 's|^	s := meetSnap{.*|&\n	w.look(d, s.files)|; s|^			st := d.s.Status()\[0\]$|			w.look(d, filesNow(d))\n&|' $f
cat >> $f <<'X'

func (w *meetGit) look(d *device, files map[string]string) {
	line := "LOOK " + d.name
	for p, text := range files {
		if strings.HasSuffix(p, ".txt") && !strings.HasPrefix(p, "proj/f") && !strings.HasPrefix(p, "cl/") {
			line += fmt.Sprintf(" | %s=%q", p, text)
		}
	}
	for text := range w.alive {
		if d.hasKept(text) {
			line += fmt.Sprintf(" KEPT %q", text)
		}
	}
	w.say("%s", line)
}
X
grep -c LOOK $f
for s in "$@"; do bash zz_play.sh $s $s $s; git -C . status --short | head -3; done
