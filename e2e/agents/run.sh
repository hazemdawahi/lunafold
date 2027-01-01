#!/usr/bin/env bash
# The published Claude Code and Codex with Lunafold's tools (tools.test.ts), on a machine of GitHub that is thrown away
# (.github/workflows/agent-tools.yml): the newest one of each, and the oldest that Lunafold names (package.json). No script
# of their packages runs. Nothing of this has an account, a key or a secret.
#   run.sh [-t "codex 0.171"]     what is given goes to vitest (not on Windows)
set -euo pipefail
if [ "${GITHUB_ACTIONS:-}" != true ]; then
  echo "This starts the real claude and codex: it runs on GitHub's machines only." >&2
  exit 2
fi
cd "$(dirname "$0")/../.."
windows=$([ "${RUNNER_OS:-}" = Windows ] && echo yes || echo no)
at=$RUNNER_TEMP/agents
if [ "$windows" = yes ]; then at=/c/lunafold-tests/day/agents; fi # where tests.ps1 lets every user read

for d in router e2e; do npm ci --prefix "$d" --no-audit --no-fund; done
npm ci --prefix setup --ignore-scripts --no-audit --no-fund
if [ "$windows" = yes ]; then pwsh ./tools/windows/tests.ps1 day-build; fi
for which in newest oldest; do
  mkdir -p "$at/$which"
  cp e2e/agents/package.json e2e/agents/package-lock.json "$at/$which/"
done
npm ci --prefix "$at/oldest" --ignore-scripts --no-audit --no-fund
npm install --prefix "$at/newest" --ignore-scripts --no-audit --no-fund @anthropic-ai/claude-code@latest @openai/codex@latest

if [ "$windows" = yes ]; then
  pwsh ./tools/windows/tests.ps1 agents
else
  offline() { "$@"; } # a Mac has no such thing: there only the agents' proxy refuses (tools.test.ts)
  if [ "$RUNNER_OS" = Linux ]; then
    offline() { # a network of its own, in which 127.0.0.1 is all there is
      sudo -E unshare --net bash -c 'ip link set lo up && exec sudo -E -u "$0" env PATH="$1" HOME="$2" "${@:3}"' "$(id -un)" "$PATH" "$HOME" "$@"
    }
    go -C app mod download
    # T3 Code starts Codex; its package is a small one that fetches the program at its first start
    npm install --prefix "$at/t3" --ignore-scripts --no-audit --no-fund t3@0.1.18
    mkdir -p "$at/t3/home"
    HOME=$at/t3/home timeout 300 node "$at/t3/node_modules/t3/bin/t3.mjs" --version
    export LUNAFOLD_REAL_T3=$at/t3
  fi
  export LUNAFOLD_E2E_STATE_DIR=$RUNNER_TEMP/lf # outside of this repository, which an agent would take for the project
  cd e2e
  export LUNAFOLD_REAL_AGENTS=$at/newest:$at/oldest LUNAFOLD_E2E_REQUIRE_SCENARIOS=1
  offline npx vitest run --config agents/vitest.config.ts "$@"
fi
