# Third look at D-1768: which version a build from source gives itself. Every folder here is made up.
R=$(pwd); D=$(mktemp -d); export HOME=$D/home GIT_CONFIG_NOSYSTEM=1; mkdir -p $HOME
git config --global user.name t; git config --global user.email t@example.com; git config --global init.defaultBranch main; git config --global protocol.file.allow always
ask() { (cd / && node -e 'import(process.argv[1]).then(m=>console.log(m.sourceVersion(process.argv[2])))' "$R/setup/scripts/source-version.mjs" "$1"); }
say() { got=$(ask "$2"); if [ "$got" = "$3" ]; then echo "ok   $1: $got"; else echo "RED  $1: $got, wanted $3"; fi; }
tree() { mkdir -p "$1/setup"; echo "{\"version\":\"${2:-0.1.0}\"}" > "$1/setup/package.json"; }
c() { git -C $D/o commit -q --allow-empty -m "$1"; }
tree $D/o; git -C $D/o init -q; git -C $D/o add .; c one; git -C $D/o tag v0.1.3; c two; git -C $D/o tag v0.4.0-rc.1; c three
say "a clone" $D/o 0.4.0-rc.1
git clone -q $D/o $D/full; say "git clone" $D/full 0.4.0-rc.1
git clone -q --no-tags $D/o $D/notags; say "a clone without tags" $D/notags 0.1.0
git clone -q --depth 1 file://$D/o $D/shallow; say "a shallow clone" $D/shallow 0.1.0
git -C $D/shallow fetch -q --unshallow --tags; say "the same after fetch --unshallow --tags" $D/shallow 0.4.0-rc.1
c four; git -C $D/o tag v0.4.0-rc.2; git -C $D/full pull -q; say "git pull brings the newer tag" $D/full 0.4.0-rc.2
git -C $D/notags pull -q; say "git pull in a clone with --no-tags" $D/notags 0.1.0
tree $D/zip; say "a zip" $D/zip 0.1.0
git -C $D init -q; git -C $D commit -q --allow-empty -m x; git -C $D tag v9.9.9; say "a zip in a folder that is a repository of its own with v9.9.9" $D/zip 0.1.0; rm -rf $D/.git
c five; git -C $D/o tag v2-test; say "the nearest tag is no version (v2-test)" $D/o 0.4.0-rc.2; git -C $D/o tag -d v2-test > /dev/null
git -C $D/o tag v1.2; say "the nearest tag is no version (v1.2)" $D/o 0.4.0-rc.2; git -C $D/o tag -d v1.2 > /dev/null
c six; git -C $D/o tag v0.4.0-rc.9; git -C $D/o tag v0.4.0-rc.10; say "rc.9 and rc.10 on one commit" $D/o 0.4.0-rc.10
git -C $D/o tag -a v0.4.0 -m x; say "the final one on the same commit" $D/o 0.4.0
c seven; git -C $D/o checkout -q -b side v0.1.3; say "older code" $D/o 0.1.3
git -C $D/o checkout -q main; tree $D/o 0.5.0; say "package.json is ahead" $D/o 0.5.0; tree $D/o 0.1.0
(export PATH=$(dirname $(command -v node)):$D/nobin; mkdir -p $D/nobin; n=$(command -v node); mkdir -p $D/only; ln -s $n $D/only/node; PATH=$D/only; say "no git here" $D/o 0.1.0)
echo "--- this repository"; git -C $R tag | tail -3; echo "its own version: $(HOME=$D/home ask $R)"
rm -rf $D

echo "--- install.sh: lf_newer"
S=$(mktemp -d); { sed -n '/^lf_digits() {/,/^}/p;/^lf_version_number() {/,/^}/p;/^lf_newer() {/,/^}/p' deploy/install.sh; } > $S/new.sh
sed '/^lf_newer() {/,$d' $S/new.sh > $S/old.sh
cat >> $S/old.sh <<'O'
lf_newer() {
  newer=$(lf_version_number "$1") && older=$(lf_version_number "$2") || return 1
  [ "$newer" -gt "$older" ] || { [ "$newer" -eq "$older" ] && [ "$1" = "${1%%-*}" ] && [ "$2" != "${2%%-*}" ]; }
}
O
cat > $S/all.sh <<'O'
set -eu
V='0.1.3 0.4.0 0.4.1 0.10.0 1.0.0 0.4.0-rc.1 0.4.0-rc.2 0.4.0-rc.9 0.4.0-rc.10 0.4.0-rc.08 0.4.0-rc1 0.4.0-rc 0.4.0-beta.1 0.4.0-beta.2 0.4.0-1 0.4.0-2 0.4.0-rc.1.2 0.4.0-rc.1-x 0.4.1-rc.1 test latest 0.4 0.4.0.1 v0.4.0 0.4.0-'
for a in $V; do for b in $V; do if lf_newer "$a" "$b"; then echo "$a $b yes"; else echo "$a $b no"; fi; done; done
O
for sh in "dash" "bash --posix" "bash" "busybox sh" "sh"; do for w in new old; do cat $S/$w.sh $S/all.sh > $S/run.sh; $sh $S/run.sh > "$S/$w-$sh.txt" 2> "$S/err-$w-$sh.txt" || echo "RED $sh $w ended with $?"; [ -s "$S/err-$w-$sh.txt" ] && head -3 "$S/err-$w-$sh.txt"; done; done
md5sum $S/new-*.txt $S/old-*.txt; wc -l < "$S/new-dash.txt"
echo "what changed its meaning against before:"; diff "$S/old-dash.txt" "$S/new-dash.txt" | grep '^>' | awk '{print $2,$3,$4}' | sort | uniq | head -80
shellcheck --version > /dev/null 2>&1 && shellcheck -s sh $S/new.sh | head -20
rm -rf $S
