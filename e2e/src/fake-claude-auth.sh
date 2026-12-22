# `claude auth` of the stand-ins for the claude CLI (never the real one). A stand-in holds this text and calls
# `fake_claude_auth` with what follows `auth`: e2e/src/stubs.ts and machine/test/imagetest/docker_test.go write it into
# theirs.
#
# It answers as Claude Code does (agents.md §3.6, §3.10) and signs in to nothing: the code to paste is `fake-code`, and
# the login is a file with a made-up text and its end date where Claude Code keeps its own. A credential in the
# environment comes first, as in Claude Code. The end is a fixed day, so a test can name it, and a test that writes
# another one into the file has a login that ends then.
fake_claude_auth() {
  login=${CLAUDE_CONFIG_DIR:-$HOME/.claude}/.credentials.json
  case ${1:-} in
    login)
      echo 'Opening browser to sign in…'
      echo "If the browser didn't open, visit: https://claude.ai/oauth/authorize?fake=1"
      printf 'Paste code here if prompted > '
      code=''
      IFS= read -r code || true
      if [ "$code" != fake-code ]; then
        echo 'Login failed: Invalid code. Please make sure the full code was copied' >&2
        return 1
      fi
      (umask 077 && mkdir -p "${login%/*}" &&
        echo '{"fake":"login-of-the-claude-stand-in","loginExpiresAt":"2099-12-31T00:00:00.000Z"}' > "$login.tmp.$$") || return 1
      mv -f "$login.tmp.$$" "$login" || return 1
      echo 'Login successful.'
      ;;
    status)
      end=$(sed -n 's/.*"loginExpiresAt":"\([^"]*\)".*/\1/p' "$login" 2> /dev/null) || true
      if [ -n "${CLAUDE_CODE_OAUTH_TOKEN:-}" ]; then
        echo '{"loggedIn":true,"authMethod":"oauth_token","apiProvider":"firstParty"}'
      elif [ -n "${ANTHROPIC_API_KEY:-}" ]; then
        echo '{"loggedIn":true,"authMethod":"api_key","apiProvider":"firstParty"}'
      elif [ -n "$end" ] && expr "$(date -u +%Y-%m-%dT%H:%M:%S)" '<' "$end" > /dev/null; then
        echo '{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","loginExpiresAt":"'"$end"'"}'
      else
        echo '{"loggedIn":false,"authMethod":"none","apiProvider":"firstParty"}'
        return 1
      fi
      ;;
    logout)
      rm -f "$login"
      echo 'Successfully logged out from your Anthropic account.'
      ;;
    *)
      echo "the claude stand-in refuses: auth $*" >&2
      return 3
      ;;
  esac
}
