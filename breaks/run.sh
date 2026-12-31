
#!/bin/bash
# On a machine that is thrown away: run.sh ready | build | again <times> <what> | on <break> <what>... ("-" is no break).
# <what> is one of the names below, with ":<words>" for some scenes of it. Up to $SIDE of them run side by side, each with ports and folders of its own.
cd "$(dirname "$0")/.." || exit 1
TOP=$PWD; SIDE=${SIDE:-3}; W=${RUNNER_TEMP:-/tmp}/jb; mkdir -p "$W"
export LUNAFOLD_E2E_REQUIRE_SCENARIOS=1
command -v timeout > /dev/null || timeout() { shift; "$@"; } # a Mac has none

ready() {
  make e2e/node_modules/.package-lock.json router/node_modules/.package-lock.json setup/node_modules/.package-lock.json > "$W/ready.log" 2>&1 || { tail -30 "$W/ready.log"; return 1; }
  make web-build > "$W/web.log" 2>&1 || grep "check-build:.*over" "$W/web.log"
  test -f router/web/dist/index.html
}
build() {
  rm -rf "$W/bin"; mkdir -p "$W/bin"
  (cd app && go build -tags lunafold_wire -o "$W/bin/lunafold" ./cmd/lunafold && go build -o "$W/bin/fake-acp-agent" ./cmd/fake-acp-agent)
}
one() { # <slot> <what> <log>
  local slot=$1 what=${2%%:*} words= config=vitest.config.ts file
  case $2 in *:*) words=${2#*:};; esac
  case $what in
    line|line-down|line-start|line-run|line-run-laptop|line-dead|frozen) config=vitest.chaos.config.ts; file=chaos/jobs-$what.test.ts;;
    start2) config=vitest.chaos.config.ts; file=chaos/jobs-line-start.test.ts; words="its connections end|gets lost once|both get lost";;
    dead2) config=vitest.chaos.config.ts; file=chaos/jobs-line-dead.test.ts; words="a command that";;
    heal) config=vitest.chaos.config.ts; file=chaos/jobs-heal.test.ts; words="plain files"
      sed 's/180_000, "dead"/720_000, "dead"/; s/}, 300_000);/}, 900_000);/' e2e/chaos/jobs-line-dead.test.ts > e2e/$file;;
    margin) file=test/margin.test.ts; words="is frozen|two commands of one name"; [ -f e2e/$file ] || python3 breaks/margin.py;;
    start3) config=vitest.chaos.config.ts; file=chaos/jobs-start3.test.ts; words="gets lost once"
      sed 's/new Job(agent, laptop, on, tag, tag, 5)/new Job(agent, laptop, on, tag, tag, 40)/' e2e/chaos/lib/jobs-line.ts > e2e/chaos/lib/jobs-line3.ts
      sed 's#lib/jobs-line.ts#lib/jobs-line3.ts#' e2e/chaos/jobs-line-start.test.ts > e2e/$file;;
    else) file=test/run-elsewhere.test.ts;;
    output) file=test/read-output.test.ts;;
    named) file=test/results-by-name.test.ts;;
    there) file=test/run-there.test.ts;;
    hour) config=real/vitest.config.ts; file=real/test/hour.test.ts;;
    service) clean_service; config=service/vitest.config.ts; file=service/service.test.ts;;
    go) (cd app && go test -count=1 -timeout 15m ./internal/jobs/... ./internal/runtime/starts ./internal/runtime/jobhost ./internal/runtime/wsclient ./internal/runtime/cli ./internal/runtime/daemon) > "$3" 2>&1; return;;
    hub) (cd router && npx vitest run test/jobs*.test.ts test/job-*.test.ts test/devices*.test.ts test/auth*.test.ts) > "$3" 2>&1; return;;
    *) file=$what;;
  esac
  mkdir -p "/tmp/jb$slot"
  ( cd e2e; export LUNAFOLD_E2E_PORT_BASE=$((17900 + slot * 1000)) LUNAFOLD_E2E_STATE_DIR=/tmp/jb$slot LUNAFOLD_E2E_BIN_DIR=${BIN:-$W/bin}
    timeout 1500 npx vitest run --config $config "$file" ${words:+-t "$words"} ) > "$3" 2>&1
}
tell() { # <what> <code> <seconds> <log>
  echo "== $1: $([ "$2" = 0 ] && echo green || echo "RED ($2)") in $3 s"
  sed 's/\x1b\[[0-9;]*m//g' "$4" | grep -E '^ +(✓|×|✗)|^--- FAIL|^FAIL|^panic| FAIL |^ *Tests |was behind for|\[margin\]|^ *(→|AssertionError|Error:)|waited|Timed out' | awk '!s[$0]++' | cut -c1-330 | head -${LINES_MAX:-26}
}
clean_service() { # its test puts a service into this user's home folder
  [ "$GITHUB_ACTIONS" = true ] || return 0
  if [ "$(uname)" = Darwin ]; then launchctl bootout "gui/$(id -u)/com.github.hazemdawahi.lunafold" 2> /dev/null; rm -f ~/Library/LaunchAgents/com.github.hazemdawahi.lunafold.plist
  else systemctl --user stop lunafold.service 2> /dev/null; rm -f ~/.config/systemd/user/lunafold.service; systemctl --user daemon-reload; fi
  rm -rf ~/.lunafold ~/count-* ~/finish-* ~/dev
}
case $1 in
  ready) ready;;
  build) build;;
  again) # again <times> <what>...: each of them that often one after the other, all of them side by side
    times=$2; shift 2; slot=0; pids=()
    for what in "$@"; do
      slot=$((slot + 1))
      ( red=0
        for i in $(seq "$times"); do
          t=$SECONDS; one "$slot" "$what" "$W/again-$slot-$i.log"; c=$?; [ $c = 0 ] || red=$((red + 1))
          tell "$what, time $i" $c $((SECONDS - t)) "$W/again-$slot-$i.log"
          [ $c = 0 ] || tail -n 60 "$W/again-$slot-$i.log" | cut -c1-300 | sed 's/^/    | /'
        done
        echo "=== $what: $((times - red)) of $times green"; [ $red = 0 ] ) > "$W/again-$slot.txt" &
      pids+=($!)
    done
    bad=0; for p in "${pids[@]}"; do wait "$p" || bad=1; done
    cat "$W"/again-?.txt; exit $bad;;
  pool) # pool "<break> <what>..." ...: breaks of the Go program, each with a program of its own, $SIDE tests side by side
    shift; build || exit 1; pids=()
    for spec in "$@"; do
      name=${spec%% *}; mkdir -p "$W/bin-$name"; cp "$W/bin/fake-acp-agent" "$W/bin-$name/"
      python3 breaks/breaks.py on "$name" > /dev/null && (cd app && go build -tags lunafold_wire -o "$W/bin-$name/lunafold" ./cmd/lunafold) || echo "DOES NOT BUILD: $name"
      git checkout -q -- app router
    done
    for spec in "$@"; do
      name=${spec%% *}; [ -x "$W/bin-$name/lunafold" ] || continue
      for what in ${spec#* }; do
        while [ "$(jobs -rp | wc -l)" -ge "$SIDE" ]; do sleep 1; done
        for slot in $(seq "$SIDE"); do mkdir "$W/slot$slot" 2> /dev/null && break; done
        ( log="$W/$name-$what.log"; t=$SECONDS; BIN=$W/bin-$name one "$slot" "$what" "$log"; c=$?; rmdir "$W/slot$slot"
          { echo "=== BREAK $name"; tell "$what" $c $((SECONDS - t)) "$log"; [ $c = 0 ] || sed 's/\x1b\[[0-9;]*m//g' "$log" | grep -A22 -E '^ FAIL ' | head -70 | cut -c1-260 | sed 's/^/    | /'; } > "$W/$name-$what.txt" ) &
        sleep 1
      done
    done
    wait
    for spec in "$@"; do for what in ${spec#* }; do cat "$W/${spec%% *}-$what.txt" 2> /dev/null; done; done;;
  units) # units "<break> <package>..." ...: the Go tests of these packages (below app/internal/), one break after the other
    shift; bad=0
    for spec in "$@"; do
      name=${spec%% *}; [ "$name" = - ] || python3 breaks/breaks.py on "$name" > /dev/null || { echo "NOT ON $name"; continue; }
      t=$SECONDS; (cd app && go test -count=1 -timeout 12m $(for p in ${spec#* }; do echo "./internal/$p"; done)) > "$W/units-$name.log" 2>&1; c=$?
      echo "=== UNITS $name: $([ $c = 0 ] && echo green || echo RED) in $((SECONDS - t)) s"
      grep -E '^(--- FAIL|    --- FAIL|FAIL|ok|panic)|declared and not used|undefined:' "$W/units-$name.log" | cut -c1-200 | head -30
      [ $c = 0 ] || grep -A6 -E '^--- FAIL' "$W/units-$name.log" | cut -c1-260 | head -40 | sed 's/^/    | /'
      git checkout -q -- app router
    done;;
  on)
    name=$2; shift 2
    [ "$name" = - ] || python3 breaks/breaks.py on "$name" || exit 1
    echo "=== BREAK $name"
    if build; then
      slot=0; n=0
      for what in "$@"; do
        slot=$((slot % SIDE + 1)); n=$((n + 1))
        while [ "$(jobs -rp | wc -l)" -ge "$SIDE" ]; do sleep 1; done
        for slot in $(seq "$SIDE"); do mkdir "$W/slot$slot" 2> /dev/null && break; done
        ( t=$SECONDS; one "$slot" "$what" "$W/$name-$n.log"; c=$?; rmdir "$W/slot$slot"; { tell "$what" $c $((SECONDS - t)) "$W/$name-$n.log"; } > "$W/$name-$n.txt" ) &
        sleep 1
      done
      wait; for i in $(seq "$n"); do cat "$W/$name-$i.txt"; done
    else echo "it does not build"; fi
    [ "$name" = - ] || git checkout -q -- app router;;
esac
