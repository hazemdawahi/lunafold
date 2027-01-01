# The named tests of third_test.go alone, as the tree is, and then with two small repairs in watch.go.
cd "$(dirname "$0")" || exit 1
named() { THIRD_COST=$1 go test -count=1 -timeout 8m -v -run 'TestThird(AHub|Twins|Private|Without|Syncs|Cost)' . 2>&1 | grep 'third_test.go\|^ *--- \|^ok\|^FAIL\|^panic' | cut -c1-600; }
echo "== as it is"; named 1
echo "== 4,000 stories"
THIRD_SEEDS=4000 go test -count=1 -timeout 10m -run TestThirdStories . > s.txt 2>&1; echo "exit $?"; grep -v 'level=' s.txt | cut -c1-500 | head -60
echo "== repaired"
python3 - <<'PY'
s = open("watch.go").read()
a = "\t\tp, err := w.Computer.find(ctx, spaces[i], r.Project.Root, true)\n"
assert s.count(a) == 1
s = s.replace(a, "\t\tif f != nil {\n\t\t\tf.taken = f.at\n\t\t}\n" + a)
b = "d.rules, w.searched = rules, time.Time{}"
assert s.count(b) == 1
s = s.replace(b, "d.rules, reason = rules, true")
open("watch.go", "w").write(s)
PY
named ""
go test -count=1 -timeout 8m . 2>&1 | grep '^ *--- \|^ok\|^FAIL\|^panic' | head -40
exit 0
