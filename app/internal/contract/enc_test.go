package contract

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"
)

// encName is step 1 of enc (state.md §16): every UTF-16 code unit outside [A-Za-z0-9] becomes "-".
func encName(input string) []byte {
	units := utf16.Encode([]rune(input))
	out := make([]byte, len(units))
	for i, u := range units {
		switch {
		case u >= 'a' && u <= 'z', u >= 'A' && u <= 'Z', u >= '0' && u <= '9':
			out[i] = byte(u)
		default:
			out[i] = '-'
		}
	}
	return out
}

// encRef is a reference implementation of enc used only to keep the normative vectors in
// examples/state/EncVectors.json self-consistent; A2 implements its own and tests it against them.
func encRef(input string) string {
	name := encName(input)
	if len(name) <= 200 {
		return string(name)
	}
	var h int32
	for _, u := range utf16.Encode([]rune(input)) {
		h = h*31 + int32(u)
	}
	abs := int64(h)
	if abs < 0 {
		abs = -abs
	}
	return string(name[:200]) + "-" + strconv.FormatInt(abs, 36)
}

func encLinuxFallbackRef(input string) string {
	sum := sha256.Sum256([]byte(input))
	return string(encName(input)[:126]) + "-" + hex.EncodeToString(sum[:])[:16]
}

func TestEncVectors(t *testing.T) {
	var v EncVectors
	readJSON(t, filepath.Join(contractsDir, "examples", "state", "EncVectors.json"), &v)
	want := map[string]bool{"short": true, "long-ascii-250": true, "e-acute-nfc": true, "e-acute-nfd": true,
		"emoji-non-bmp": true, "hash-min-int32": true}
	for _, vec := range v.Vectors {
		delete(want, vec.Name)
		if got := encRef(vec.Input); got != vec.Output {
			t.Errorf("%s: enc = %q, want %q", vec.Name, got, vec.Output)
		}
		if len(vec.Output) > 143 {
			if got := encLinuxFallbackRef(vec.Input); got != vec.LinuxFallback {
				t.Errorf("%s: linux fallback = %q, want %q", vec.Name, got, vec.LinuxFallback)
			}
		} else if vec.LinuxFallback != "" {
			t.Errorf("%s: linuxFallback given for a short output", vec.Name)
		}
	}
	if len(want) != 0 {
		t.Errorf("missing vectors: %v", want)
	}
}

// TestPathRules: the constants equal examples/state/PathRules.json; the same cases run in TS.
func TestPathRules(t *testing.T) {
	var r PathRules
	readJSON(t, filepath.Join(contractsDir, "examples", "state", "PathRules.json"), &r)
	got := PathRules{NeverSyncedPatterns, NeverSyncedExceptions, CopyEnding, ProtectedPatterns, ProtectedExceptions, PrivatePatterns, PrivateExceptions}
	if !reflect.DeepEqual(got, r) {
		t.Errorf("constants differ from PathRules.json:\n%v\n%v", got, r)
	}
	for _, c := range []struct {
		path             string
		neverSynced, pro bool
	}{
		{".env", true, false}, {"app/.env.local", true, false}, {".env.example", false, false},
		// The name of a branch or a tag is no name of a file (D-1209); every other name in a .git is.
		{".git/refs/heads/kubeconfig-new", false, false}, {"proj/.git/logs/refs/heads/server.key", false, false},
		{"proj/.git/refs/tags/secrets.json (1)", false, false}, {"proj/.git/refs/heads/id_rsa/refs/x", false, false},
		{".git/modules/lib/refs/heads/.aws/x", false, true}, {"proj/.git/id_rsa", true, true}, {"proj/.git/hooks/refs/x", true, true},
		{"proj/.git.pem/refs/x", true, false}, {".ssh/.git/refs/heads/main", true, false}, {"refs/heads/id_rsa", true, false},
		{"sub/.aws/config", true, false}, {"x/.git/hooks/pre-commit", true, true}, {"notes/task-sk.md", false, false},
		{".git/config", false, true}, {"lib/.git/objects/ab/cdef", false, false}, {".git/HEAD", false, false},
		{"lib/.git/lfs/objects/ab/cd/ef", false, false}, {".git/lfs/config", false, true},
		{".git/COMMIT_EDITMSG", false, false}, {"app/.git/MERGE_MSG", false, false}, {".git/CHERRY_PICK_HEAD", false, false},
		{".git/info/attributes", false, true}, {".git/rebase-merge/git-rebase-todo", false, true},
		{".claude/settings.json", false, true}, {".claude/memory/notes.md", false, true},
		{"pkg/.claude/agents/x/memory/m.md", false, true}, {".claude/skills/memory/SKILL.md", false, true},
		{".claude/agent-memory/reviewer/MEMORY.md", false, false}, {".mcp.json", false, true},
		{"src/.vscode/tasks.json", false, true}, {"CLAUDE.md", false, false},
		{"sam/.claude/.credentials.json", true, true}, {"box/.credentials.json", true, false},
		// Login files of tools (D-560), and beside them the files that people do keep in a project.
		{"homes/claude-work/.credentials.json", true, false}, {"homes/claude-work/.credentials.json.tmp.cc52acc9", true, false},
		{".claude.json", false, false}, {".claude-work/.claude.json.tmp.2942327.410b0df6512e", true, false},
		{".claude/.claude.json", true, true}, {".claude/backups/.claude.json.backup.1766000000000", true, true},
		{".claude/backups/notes.md", false, true}, {"homes/claude-work/.device-keys.json", true, false},
		{".config/anthropic/credentials/default.json", true, false}, {".config/anthropic/configs/default.json", false, false},
		{"app/.codex/auth.json", true, true}, {"app/.codex/config.toml", false, true},
		{".codex/.auth-Xy12Zw", true, true}, {".codex/secrets/codex_auth.age", true, true},
		{"locales/en/auth.json", false, false}, {".gf/auth.json", false, false},
		{".gemini/oauth_creds.json", true, true}, {".gemini/mcp-oauth-tokens.json", true, true},
		{".gemini/mcp-oauth-tokens-v2.json", true, true},
		{".gemini/antigravity-cli/antigravity-oauth-token", true, true}, {"src/antigravity-oauth-token.ts", false, false},
		{".gemini/antigravity/mcp_oauth_tokens.json", true, true}, {".gemini/antigravity-cli/byok-secrets.json", true, true},
		{".gemini/antigravity-cli/settings.json", false, true},
		{".gemini/settings.json", false, true}, {".local/share/opencode/mcp-auth.json", true, false},
		{".local/share/opencode/opencode.db-wal", true, false}, {".agents/default/opencode/auth.json", false, true},
		{".copilot/config.json", true, false}, {".copilot/settings.json", false, false},
		{".copilot/mcp-oauth-config/x.json", true, false}, {".copilot/mcp-secrets/index.json", true, false},
		{".copilot/mcp-config.json", false, false},
		{".grok/mcp_credentials.json", true, false}, {".grok/auth.json.corrupt.1766000000000", true, false},
		{".grok/.4242.0.tmp", true, false}, {".grok/config.toml", false, false}, {".kimi-code/credentials/mcp/x.json", true, false},
		{".kimi/config.toml", true, false}, {".kimi-code/local.toml", false, false}, {".kimi-code/mcp.json", false, false},
		{".kimi/skills/x/SKILL.md", false, false}, {".lunafold/secrets/device-token", true, false},
		{"home/.lunafold/state/trust/key", true, false}, {".lunafold/state/values/key", true, false}, {".lunafold/state/jobs.json", false, false},
		{"lunafold-recovery-code.txt", true, false}, {"Downloads/lunafold-recovery-code (1).txt", true, false},
		{"lunafold-recovery-code copy.txt", true, false}, {"docs/recovery-code.txt", false, false},
		{".lunafold/machine-setup.sh", false, false}, {"dotfiles/.config/gh/hosts.yml", true, false},
		{"dotfiles/.config/gh/config.yml", false, false}, {".config/git/credentials.lock", true, false},
		{".config/git/ignore", false, false}, {".config/gcloud/credentials.db", true, false},
		{"infra/gcloud/deploy.sh", false, false}, {"shop-firebase-adminsdk-a1b2c-0123456789.json", true, false},
		{".config/configstore/firebase-tools.json", true, false}, {"firebase.json", false, false},
		{".azure/msal_token_cache.json", true, false}, {".azure/pipelines/ci.yml", false, false},
		{".azd/auth/msal/cache.bin", true, false}, {".wrangler/config/default.toml", true, false},
		{".wrangler/deploy/config.json", false, false}, {".oci/sessions/DEFAULT/token", true, false},
		{".cloudflared/00000000-0000-4000-8000-000000000000.json", true, false}, {".cloudflared/config.yml", false, false},
		{".oci/Dockerfile", false, false}, {".terraform.d/credentials.tfrc.json", true, false},
		{".terraform.d/plugin-cache/.gitignore", false, false},
		{".local/share/com.vercel.cli/auth.json", true, false}, {".local/share/com.vercel.cli/config.json", false, false},
		{".config/netlify/config.json", true, false}, {"docs/netlify/config.json", false, false},
		{".config/cursor/auth.json", true, false}, {".cursor/auth.json", true, false}, {".cursor/mcp.json", false, false},
		{".factory/auth.v2.file", true, false}, {".factory/mcp-oauth.v2.file", true, false}, {".factory/droids/auth.md", false, false},
		{".local/share/kilo/mcp-auth.json", true, false}, {".local/share/kilo/kilo.db-wal", true, false}, {".kilo/auth.json", false, false},
		{".qwen/oauth_creds.json.tmp.4242.x", true, false}, {".qwen/mcp-oauth-tokens.json", true, false}, {".qwen/settings.json", false, false},
		{".config/github-copilot/apps.json", true, false}, {".config/github-copilot/hosts.json", true, false}, {"src/apps.json", false, false},
		{".config/glab-cli/config.yml", true, false}, {".config/glab-cli/aliases.yml", false, false},
		{".cache/huggingface/token", true, false}, {".cache/huggingface/stored_tokens", true, false},
		{".cache/huggingface/hub/x/tokenizer.json", false, false}, {".modal.toml", true, false}, {"modal.toml", false, false},
		{"backup/rclone.conf", true, false}, {"backup/rclone.conf.example", false, false},
		{".streamlit/secrets.toml", true, false}, {".streamlit/config.toml", false, false},
		{"client_secret_1-a.apps.googleusercontent.com.json", true, false}, {"client_secrets.json", true, false},
		{"fixtures/client_secret_basic.json", false, false}, {"fixtures/client_secret.example.json", false, false},
		// A copy counts as the name it is a copy of (D-561).
		{".env (conflict from MacBook 2026-12-21 101010)", true, false},
		{"app/.env (conflict from MacBook 2026-12-21 101010 2).local", true, false},
		{".aws (conflict from MacBook 2026-12-21 101010)/credentials", true, false},
		{".codex/auth (1).json", true, true}, {"credentials - Copy (2).json", true, false}, {".npmrc copy 2", true, false},
		{"credentials - old.json", true, false}, {"credentials - guide.json", false, false},
		{"secrets 2.yml", true, false}, {"credentials.json.bak", true, false}, {".npmrc (1).old", true, false},
		{".npmrc~", true, false}, {"server.key.~3~", true, false}, {"notes.md~", false, false}, {"~/notes.md", false, false},
		{"credentials(1).json", true, false}, {"credentials-2.json", true, false}, {"credentials.json.1", true, false},
		{"server.key.save.1", true, false}, {"infra/terraform.tfstate.1700000000.backup", true, false},
		{".npmrc.2026-12-21_101010.bak", true, false}, {".env-old", true, false}, {".aws_backup/config", true, false},
		{".env-1.example", false, false}, {"locales/en/auth-2.json", false, false}, {"releases/v1.2.3-save.md", false, false},
		{".env (conflict from MacBook 2026-12-21 101010).example", false, false},
		{"report (conflict from MacBook 2026-12-21 101010).xlsx", false, false},
		{"credentials guide.json", false, false}, {"secrets of the forest.yml", false, false},
		{"environment copy.ts", false, false},
	} {
		if IsNeverSynced(c.path) != c.neverSynced || IsProtected(c.path) != c.pro {
			t.Errorf("%s: neverSynced %v protected %v", c.path, IsNeverSynced(c.path), IsProtected(c.path))
		}
		if up := strings.ToUpper(c.path); IsNeverSyncedIn(up, true) != c.neverSynced {
			t.Errorf("%s in a case-insensitive space: neverSynced %v", up, !c.neverSynced)
		}
	}
}
