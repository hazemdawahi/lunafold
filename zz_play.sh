#!/bin/bash
# play.sh <dir> <from> <to> <chunk> <seconds>: plays stories in chunks until the time is over, then prints what was red with its log
cd "$1/app" && go test -c -o /tmp/s.test ./internal/sync && cd internal/sync || exit 1
git --version; began=$SECONDS; : > /tmp/all.txt; at=$2
while [ $at -le $3 ] && [ $((SECONDS-began)) -lt $5 ]; do
  to=$((at+$4-1)); [ $to -gt $3 ] && to=$3
  STORY_SEEDS=$at-$to timeout 600 /tmp/s.test -test.run 'TestMeetGitStory' -test.v -test.parallel 14 -test.timeout 9m >> /tmp/all.txt 2>&1
  echo "CHUNK $at-$to ended $? at $((SECONDS-began)) s"
  at=$((to+1))
done
echo "GREEN $(grep -c '^    --- PASS: TestMeetGitStory/' /tmp/all.txt) RED $(grep -c '^    --- FAIL: TestMeetGitStory/' /tmp/all.txt) SKIP $(grep -c '^    --- SKIP: TestMeetGitStory/' /tmp/all.txt)"
grep '^STORY ' /tmp/all.txt | sort -k2n | cut -c1-500
grep -n -m5 '^panic\|DATA RACE\|^fatal error' /tmp/all.txt
echo; echo "=== ALL RED LOGS"
python3 - <<'PY'
import re
at, logs, red = "", {}, set()
for l in open("/tmp/all.txt", errors="replace"):
    m = re.match(r"=== (?:RUN|NAME|CONT|PAUSE)\s+(\S+)", l)
    if m: at = m.group(1).split("/")[-1]; continue
    if l.startswith("STORY "): continue
    m = re.match(r"\s+--- FAIL: TestMeetGitStory/(\d+)", l)
    if m: red.add(m.group(1)); continue
    if l.startswith("    --- "): continue
    logs.setdefault(at, []).append(l.rstrip("\n")[:1500])
for s in sorted(red, key=int):
    for l in logs.get(s, [])[:400]: print(f"S{s}| {l}")
PY
