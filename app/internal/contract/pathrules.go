package contract

import (
	"path"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// Path rule lists for space namespaces, as gitignore-style patterns that match at any depth:
// state.md §10.3 (never synced) and §10.4 (protected). contracts/examples/state/PathRules.json holds
// the same lists; both conformance tests compare them.
var (
	// Behind the lists stands what the profiles of the agents name, the owner's sign-ins and an agent's files in a project: a
	// workspace can hold such a folder.
	NeverSyncedPatterns = append([]string{
		".env", ".env.*", ".env-*", ".env_*", ".flaskenv", "*.pem", "*.key", "*.p12", "*.pfx", "*.keystore", "*.jks",
		"id_rsa*", "id_ed25519*", "id_ecdsa*", "id_dsa*", ".npmrc", ".pypirc", ".netrc", ".git-credentials*",
		".aws/", ".ssh/", ".gnupg/", ".docker/config.json", "credentials.json", "service-account*.json",
		".dev.vars", ".envrc", "*.tfvars", "*.tfstate", "*.tfstate.backup", ".terraform/", ".kube/", "kubeconfig*",
		"*.ppk", "*.p8", "*.mobileprovision", ".pgpass", ".my.cnf", ".yarnrc.yml", ".cargo/credentials*",
		".gem/credentials", ".htpasswd", ".vercel/", ".netlify/", "firebase-adminsdk*.json", "local.settings.json",
		"secrets.yml", "secrets.yaml", "secrets.json", ".git/hooks/",
		".git/lunafold-keep-here", ".lunafold-keep-here", // the marks of a kept folder (keep-here.md §3)
		// Login files of tools (D-560): what each holds is in state.md §10.3. Those that an agent's profile names come from there.
		".credentials.json*", ".device-keys.json*",
		".claude*/.claude.json*", ".claude*/backups/.claude.json*", ".config/anthropic/credentials/", ".codex/.auth-*",
		".codex/secrets/", ".gemini/*-oauth-tokens*.json", ".gemini/antigravity*/*oauth*token*",
		".gemini/antigravity*/*-secrets.json", ".local/share/opencode/*auth.json", ".local/share/opencode/*.db*",
		".copilot/config.json", ".copilot/providers.json", ".copilot/mcp-oauth-config/", ".copilot/mcp-secrets/",
		".grok/auth.json*", ".grok/mcp_credentials.json", ".grok/.*.tmp",
		".kimi*/credentials/", ".kimi*/config.*", ".kimi/mcp-oauth/", ".lunafold/secrets/", ".lunafold/state/trust/",
		".lunafold/state/values/", "lunafold-recovery-code*", ".config/gh/hosts.yml",
		".config/git/credentials*", ".config/gcloud/", "application_default_credentials.json",
		".config/configstore/firebase-tools.json", "*-firebase-adminsdk-*.json", ".azure/msal_token_cache.*",
		".azure/service_principal_entries.*", ".azd/auth/", ".wrangler/config/", ".cloudflared/*.json", ".oci/config",
		".oci/sessions/", ".config/doctl/config.yaml", ".config/hcloud/cli.toml", "com.vercel.cli/auth.json",
		".config/netlify/config.json", "credentials.tfrc.json*",
		".config/cursor/auth.json", ".cursor/auth.json", ".factory/*auth.*", ".local/share/kilo/*auth.json",
		".local/share/kilo/*.db*", ".qwen/oauth_creds.json*", ".qwen/*-oauth-tokens*.json", ".config/github-copilot/apps.json",
		".config/github-copilot/hosts.json", ".config/glab-cli/config.yml", ".cache/huggingface/*token*", ".modal.toml",
		"rclone.conf", ".streamlit/secrets.toml", "client_secret.json", "client_secrets.json",
		"client_secret_*.apps.googleusercontent.com.json",
	}, ofAgents(func(p AgentProfile) []string { return p.Home.CredentialFiles })...)
	NeverSyncedExceptions = []string{
		".env.example", ".env.sample", ".env.template", ".env-example", ".env-sample", ".env-template", ".env_example", ".env_sample",
		".env_template", ".env-*.example", ".env-*.sample", ".env-*.template", ".env_*.example", ".env_*.sample", ".env_*.template",
	}
	ProtectedPatterns = append([]string{
		".git/**", ".envrc", ".vscode/**", ".idea/**", ".devcontainer/**", ".husky/**",
	}, ofAgents(func(p AgentProfile) []string { return p.ProjectFiles.Protect })...)
	ProtectedExceptions = []string{
		".git/objects/**", ".git/lfs/objects/**", ".git/refs/**", ".git/packed-refs", ".git/HEAD", ".git/index", ".git/logs/**",
		".git/ORIG_HEAD", ".git/FETCH_HEAD", ".git/MERGE_HEAD", ".git/CHERRY_PICK_HEAD", ".git/REVERT_HEAD",
		".git/REBASE_HEAD", ".git/AUTO_MERGE", ".git/MERGE_MODE", ".git/MERGE_MSG", ".git/SQUASH_MSG", ".git/COMMIT_EDITMSG",
		".claude/agent-memory/**",
	}
	// PrivatePatterns are names of secrets that other rules do not know. A file of a data folder that git ignores, with such a
	// name or in such a folder, stays on its device (data.md §2.1, row 7): git's line may be there to keep it private. Names that
	// are data as often are not among them, such as *.asc (maps), id.json and tokens.json. A folder named here is one that
	// holds nothing else; "Cookies" alone could be a dataset.
	PrivatePatterns = []string{
		"*.env", "*.env.*", "env.local", "env.development", "env.dev", "env.staging", "env.production", "env.prod",
		"token.json", "token.txt", ".token", "*_token", "*-token", "secret.json", "secret.yml", "secret.yaml", "secret.toml", "secret.txt",
		"secrets.*", "secrets/", ".secrets/", "creds.*", "credentials", "credentials.*", "*credentials.json", "auth.json",
		"client_secret*.json", "storagestate.json", "storage_state.json", "*.session", "*.session-journal",
		"cookies.txt", "cookies.json", "cookies.sqlite*", "cookies.db", "default/cookies*", "profile?*/cookies*", "network/cookies*",
		"default/login?data*", "profile?*/login?data*", "key3.db", "key4.db", "logins.json",
		"acme.json", "private_key*", "privkey*", "deploy_key*", "*_rsa", "*_ed25519", "*_ecdsa", "utc--*", "wallet.dat", "wallet.json",
		"*.kdbx", "*.gpg", "*.pgp", "wg[0-9]*.conf", "*.ovpn", "tailscaled.state*", "rclone.conf", ".s3cfg", ".boto",
		".huggingface/", ".kaggle/", "kaggle.json", ".storage/auth*", "gitea/conf/app.ini",
		".terraformrc", "terraform.rc", "*.kubeconfig", "accesskeys.csv", "*_accesskeys.csv",
	}
	PrivateExceptions = []string{"*.env.example", "*.env.sample", "*.env.template"}
	// gitRunsPatterns are the names in a folder of git by which it runs something or reads its settings elsewhere, and the short
	// names that a Windows disk gives them (CONFIG~1.WOR). git takes no "~" in the name of a branch.
	gitRunsPatterns = []string{"config", "config.worktree", "commondir", "gitdir", "info", "hooks", "sequencer", "rebase-merge", "rebase-apply", "rr-cache", "*~*"}
	// forceIncludedPatterns are the agents' own files in a project, which sync even when git ignores them (state.md §10.1
	// step 3, IgnoredAgentFiles), of every profile. Only devices need them, so PathRules.json does not have them.
	forceIncludedPatterns = ofAgents(func(p AgentProfile) []string { return p.ProjectFiles.ForceInclude })
)

// ofAgents is what every profile names there, each once, in a home folder relative to it.
func ofAgents(names func(AgentProfile) []string) (all []string) {
	for _, p := range AgentProfiles() {
		for _, name := range names(p) {
			if name = strings.TrimPrefix(name, "~/"); !slices.Contains(all, name) {
				all = append(all, name)
			}
		}
	}
	return all
}

// CopyEnding is what a conflict copy (state.md §8), a file manager, a browser, an editor or a person adds
// to the name of a copy, before its last extension or at its end (§10.3, D-561), matched without regard to
// case. The name it is a copy of is groups 1 and 2. The words are those of Finder and Explorer in the languages of
// examples/state/CopyNames.json. A number after a word without a space is only one that is written against it: with a
// space too, one name could be read in many ways, and a long one would take for ever.
const CopyEnding = `^(.+?)(?: \([^()]*\)|\(\d+\)|(?: [-–—] |[ ._-])(?:\d+|copy|kopie|copie|copia|cópia|kopia|kopi|kopya|kopyas[ıi]|копия|bak|backup|old|orig|save)|(?: [-–—] |[ ._-])?(?:の?コピー|的?副本|的?拷[贝貝]|複製|复制|복사본)\d*|(?:\.~\d+)?~)+(\.[^.]*)?$`

// CopyNames is examples/state/CopyNames.json: names of copies, and of files that are none, by language. Go and TypeScript run all.
type CopyNames struct {
	Cases []CopyName `json:"cases"`
}

// CopyName is one of them, and whether it is never synced.
type CopyName struct {
	From        string `json:"from"`
	Path        string `json:"path"`
	NeverSynced bool   `json:"neverSynced"`
}

// PathRules is the shape of examples/state/PathRules.json (state.json PathRules).
type PathRules struct {
	NeverSynced           []string `json:"neverSynced"`
	NeverSyncedExceptions []string `json:"neverSyncedExceptions"`
	CopyEnding            string   `json:"copyEnding"`
	Protected             []string `json:"protected"`
	ProtectedExceptions   []string `json:"protectedExceptions"`
	Private               []string `json:"private,omitempty"`
	PrivateExceptions     []string `json:"privateExceptions,omitempty"`
}

var (
	neverSynced       = compileRules(NeverSyncedPatterns, NeverSyncedExceptions, false)
	neverSyncedFolded = compileRules(NeverSyncedPatterns, NeverSyncedExceptions, true)
	copyEnding        = regexp.MustCompile("(?i)" + CopyEnding)
	protected         = compileRules(ProtectedPatterns, ProtectedExceptions, false)
	protectedFolded   = compileRules(ProtectedPatterns, ProtectedExceptions, true)
	private           = compileRules(PrivatePatterns, PrivateExceptions, true)
	gitRuns           = compileRules(gitRunsPatterns, nil, false)
	gitRunsFolded     = compileRules(gitRunsPatterns, nil, true)
	forced            = compileRules(forceIncludedPatterns, nil, false)
	forcedFolded      = compileRules(forceIncludedPatterns, nil, true)
)

// IgnoredAgentFiles: the agents' own files in a project sync although git ignores them (state.md §10.1 step 3). It is off, as
// FeatureAgentState is: what git ignores stays. The program sets it once, before anything reads a rule, and only a test turns it on.
var IgnoredAgentFiles = false

// IsForceIncluded reports whether a space path is an agent's own file in a project, or in a folder of one (state.md §10.1
// step 3), as spelled; with folded, p is a folded path or a disk key. Never without IgnoredAgentFiles.
func IsForceIncluded(p string, folded bool) bool {
	if !IgnoredAgentFiles {
		return false
	}
	if folded {
		return forcedFolded.match(p)
	}
	return forced.match(p)
}

// HoldsForceIncluded reports whether files of the folder p can be force-included while the folder itself is not: ".codex",
// of which only two files are. Never without IgnoredAgentFiles.
func HoldsForceIncluded(p string) bool {
	if !IgnoredAgentFiles {
		return false
	}
	name := strings.ToLower(path.Base(p))
	return slices.ContainsFunc(forcedFolded.patterns, func(pat []string) bool {
		return len(pat) > 1 && pat[1] != "**" && pat[0] == name
	})
}

// WithoutCopyEnding takes one round of conflict and copy endings off every name of p: the path p is
// a copy of. A path without any comes back as it is, unsplit: scans ask for every file.
func WithoutCopyEnding(p string) string {
	if !mayBeCopy(p) {
		return p
	}
	segs := strings.Split(p, "/")
	for i, s := range segs {
		if len(s) <= SegmentMaxBytes && mayBeCopy(s) { // a longer one is no name (a command an event names)
			segs[i] = copyEnding.ReplaceAllString(s, "${1}${2}")
		}
	}
	return strings.Join(segs, "/")
}

// mayBeCopy is false for a string that CopyEnding cannot match: every ending has a space, a "(" or a "~" in
// it, or starts with ".", "_" or "-" and a digit or a word's first letter, or is one of the words that need nothing before them.
func mayBeCopy(s string) bool {
	for i := range len(s) {
		switch s[i] {
		case ' ', '(', '~':
			return true
		case '.', '_', '-':
			if i+1 < len(s) && strings.IndexByte("0123456789bckosBCKOS\xd0", s[i+1]) >= 0 { // \xd0: the first byte of a Cyrillic к
				return true
			}
		case 0xe3, 0xe5, 0xe6, 0xe8, 0xeb: // the first bytes of these words
			for _, w := range [...]string{"コピー", "副本", "拷", "複製", "复制", "복사본"} {
				if strings.HasPrefix(s[i:], w) {
					return true
				}
			}
		}
	}
	return false
}

// GitFolder is the .git around a space path, with "/" at its end; "" when it is in none.
func GitFolder(p string) string {
	if i := strings.Index("/"+p, "/.git/"); i >= 0 {
		return p[:i+len(".git/")]
	}
	return ""
}

// IsNeverSynced reports whether a space path is on the never-synced list (state.md §10.3), as spelled.
func IsNeverSynced(p string) bool { return IsNeverSyncedFold(p, FoldNone) }

// IsProtected reports whether a space path is protected (state.md §10.4), as spelled.
func IsProtected(p string) bool { return protected.match(p) }

// IsPrivateData reports whether a space path has a name of PrivatePatterns, whatever its case and the disk, or is a backup of such
// a file (token.json.bak).
func IsPrivateData(p string) bool {
	for {
		if matchFold(private, private, p, FoldWide) {
			return true
		}
		was := p
		p = strings.TrimRight(p, "~")
		switch end := path.Ext(p); strings.ToLower(end) {
		case ".bak", ".backup", ".old", ".orig", ".save", ".tmp", ".0", ".1", ".2", ".3", ".4", ".5", ".6", ".7", ".8", ".9":
			p = p[:len(p)-len(end)]
		}
		if p == was {
			return false
		}
	}
}

// IsNeverSyncedIn is IsNeverSynced in a namespace with the given caseInsensitive flag: a case-insensitive
// space compares fold(p) (state.md §5.3) with the folded list, so ".ENV" is ".env" (webdav.md §1).
func IsNeverSyncedIn(p string, caseInsensitive bool) bool {
	if caseInsensitive {
		return IsNeverSyncedFold(p, FoldSpace)
	}
	return IsNeverSyncedFold(p, FoldNone)
}

// IsProtectedIn is IsProtected in a namespace with the given caseInsensitive flag: a case-insensitive space
// compares fold(p) with the folded list, so ".VSCODE/tasks.json" is protected and ".git/head" is not.
func IsProtectedIn(p string, caseInsensitive bool) bool {
	if caseInsensitive {
		return protectedFolded.match(strings.ToLower(p))
	}
	return protected.match(p)
}

// RuleFold is how a device compares a path with the never-synced and protected lists (state.md
// §5.3): as spelled, folded like a caseInsensitive space, or also under the fold of a local disk
// that folds names.
type RuleFold uint8

const (
	// FoldNone compares as spelled: a case-sensitive space on a case-sensitive disk.
	FoldNone RuleFold = iota
	// FoldSpace compares fold(p) of state.md §5.3, as the router does in a caseInsensitive space:
	// a caseInsensitive space on a case-sensitive disk.
	FoldSpace
	// FoldAPFS compares fold(p) and APFSKey(p) and matches when either does: a local disk that
	// folds names like APFS, which opens ".mcp.jſon" (long s) when asked for ".mcp.json".
	FoldAPFS
	// FoldWide compares fold(p) and WideKey(p) and matches when either does: a local disk that
	// folds names but is not APFS (HFS+, exFAT, FAT32, a network or unknown volume), which may also
	// ignore, map or end a name at code points APFS keeps (D-114).
	FoldWide
)

// IsNeverSyncedFold is IsNeverSynced compared under f. A copy counts as the name it is a copy of; an
// ending takes no name off the list (D-561).
func IsNeverSyncedFold(p string, f RuleFold) bool {
	p = aboveRefs(p, f)
	if matchFold(neverSynced, neverSyncedFolded, p, f) {
		return true
	}
	q := WithoutCopyEnding(p)
	return q != p && IsNeverSyncedFold(q, f)
}

// aboveRefs is p without what is below a folder refs in a ".git": the names of branches and tags, and of their logs. Such a file holds the id
// of a commit, whatever its name is, so the branch "kubeconfig-new" syncs (state.md §10.3, D-1209).
func aboveRefs(p string, f RuleFold) string {
	is := func(s, name string) bool { return s == name || f != FoldNone && strings.EqualFold(s, name) }
	for i, in := 0, false; ; {
		n := strings.IndexByte(p[i:], '/')
		if n < 0 {
			return p
		}
		s := p[i : i+n]
		if i += n; in && is(s, "refs") {
			return p[:i]
		}
		in = in || is(s, ".git")
		i++
	}
}

// IsProtectedFold is IsProtected compared under f.
func IsProtectedFold(p string, f RuleFold) bool { return matchFold(protected, protectedFolded, p, f) }

// IsProtectedInGit reports whether inner, a path in the repository of a submodule or in what git keeps about a linked worktree, is
// protected there, compared under f: where it would be in a ".git", and where anything on it has a name by which git runs something. A
// submodule can be named "x/refs/y", and its config is then in the place of a branch of the submodule "x".
func IsProtectedInGit(inner string, f RuleFold) bool {
	return IsProtectedFold(".git/"+inner, f) || matchFold(gitRuns, gitRunsFolded, strings.TrimPrefix(inner, "objects/info/"), f)
}

// IsNeverSyncedHere is IsNeverSynced for a path on this computer's own disk that no space's syncer
// checks (agent state, event redaction): on macOS and Windows, whose volumes fold names by default,
// it also matches under FoldAPFS and FoldWide, so ".ENV" and "credentialſ.json" are ".env" and
// "credentials.json" there. A path that neither folding nor the disk's key changes is matched once,
// and so is a path no pattern matches once folded. A copy counts as the name it is a copy of (D-561).
func IsNeverSyncedHere(p string) bool { return isNeverSyncedOn(runtime.GOOS, p) }

func isNeverSyncedOn(goos, p string) bool {
	if neverSyncedOn(goos, p) {
		return true
	}
	q := WithoutCopyEnding(p)
	return q != p && isNeverSyncedOn(goos, q)
}

func neverSyncedOn(goos, p string) bool {
	f := FoldNone
	switch goos {
	case "darwin":
		f = FoldAPFS
	case "windows":
		f, p = FoldWide, openedByWindows(p)
	}
	if f == FoldNone || neverSyncedLower && !foldChanges(p, f) {
		return neverSynced.match(p)
	}
	if NeedsDiskKey(p, f) && neverSyncedFolded.match(DiskKey(p, f)) {
		return true
	}
	m, seen := neverSyncedFolded.matchSeen(strings.ToLower(p))
	if m || neverSyncedLower && !seen {
		return m
	}
	// An exception fold(p) meets and p does not: ".env.EXAMPLE" stays never synced.
	return neverSynced.match(p)
}

// openedByWindows is p with "/" and the names that Windows opens for those in it: a name loses the
// dots and spaces at its end, and what follows a colon is a stream of the file, so "key.pem." and
// "key.pem::$DATA" are "key.pem" (https://learn.microsoft.com/windows/win32/fileio/naming-a-file).
func openedByWindows(p string) string {
	if !strings.ContainsAny(p, `\:`) && !strings.Contains(p, "./") && !strings.Contains(p, " /") &&
		!strings.HasSuffix(p, ".") && !strings.HasSuffix(p, " ") {
		return p
	}
	segs := strings.Split(strings.ReplaceAll(p, `\`, "/"), "/")
	for i, s := range segs {
		s, _, _ = strings.Cut(s, ":")
		if t := strings.TrimRight(s, ". "); t != "" {
			s = t
		}
		segs[i] = s
	}
	return strings.Join(segs, "/")
}

// neverSyncedLower: the never-synced patterns and exceptions are their own fold and use no "?",
// class or escape. So the folded list gives a path that folding leaves alone the answer the list as
// spelled gave, and a pattern that matches a path also matches its fold.
var neverSyncedLower = func() bool {
	for _, p := range append(slices.Clone(NeverSyncedPatterns), NeverSyncedExceptions...) {
		if strings.ToLower(p) != p || strings.ContainsAny(p, `?[\`) {
			return false
		}
	}
	return true
}()

// foldChanges reports whether fold(p) or DiskKey(p, f) can differ from p, for the f of a disk; it does
// not allocate.
func foldChanges(p string, f RuleFold) bool {
	for _, r := range p {
		switch {
		case r < utf8.RuneSelf:
			if 'A' <= r && r <= 'Z' {
				return true
			}
		case unicode.ToLower(r) != r || apfsASCII(r) || f == FoldWide && wideOnly(r):
			return true
		}
	}
	return false
}

func matchFold(spelled, folded rules, p string, f RuleFold) bool {
	if f == FoldNone {
		return spelled.match(p)
	}
	if NeedsDiskKey(p, f) && folded.match(DiskKey(p, f)) {
		return true
	}
	return folded.match(strings.ToLower(p))
}

// DiskKey is the name under which the disk of f compares p: APFSKey under FoldAPFS, WideKey under
// FoldWide, fold(p) under FoldSpace and p under FoldNone.
func DiskKey(p string, f RuleFold) string {
	switch f {
	case FoldAPFS:
		return APFSKey(p)
	case FoldWide:
		return WideKey(p)
	case FoldSpace:
		return strings.ToLower(p)
	}
	return p
}

// NeedsDiskKey reports whether p holds a code point that the disk of f opens as ASCII, ignores or
// ends a name at: ſ, ß, ẞ, the ﬀ–ﬆ ligatures, the Kelvin sign, U+037E, U+1FEF, ŉ (ʼn) and ẚ (aʾ),
// and under FoldWide also ı, U+F000–U+F02A and the code points HFS+ ignores. Only then can
// DiskKey(p) match an ASCII pattern that fold(p) does not: every other code point's APFS key is
// non-ASCII, or an ASCII letter followed by its combining marks.
func NeedsDiskKey(p string, f RuleFold) bool {
	if (f != FoldAPFS && f != FoldWide) || isASCII(p) {
		return false
	}
	for _, r := range p {
		if r >= utf8.RuneSelf && (apfsASCII(r) || f == FoldWide && wideOnly(r)) {
			return true
		}
	}
	return false
}

// apfsASCII: the non-ASCII code points whose APFS key holds ASCII other than as the base letter of
// a decomposed one (TestNeedsDiskKeyEveryCodePoint; APFS opens all but ŉ and ẚ as ASCII, D-112).
func apfsASCII(r rune) bool {
	switch {
	case r == 0xDF, r == 0x149, r == 0x17F, r == 0x1E9A, r == 0x1E9E, r == 0x212A, r == 0x37E, r == 0x1FEF,
		0xFB00 <= r && r <= 0xFB06:
		return true
	}
	return false
}

func wideOnly(r rune) bool { return r == 0x131 || 0xF000 <= r && r <= 0xF02A || hfsIgnorable(r) }

// hfsIgnorable: the code points HFS+ leaves out when it compares names (measured on macOS 27).
func hfsIgnorable(r rune) bool {
	return 0x200C <= r && r <= 0x200F || 0x202A <= r && r <= 0x202E || 0x206A <= r && r <= 0x206F || r == 0xFEFF
}

// sfmASCII are the characters exFAT and FAT32 volumes store for U+F020–U+F029.
const sfmASCII = "\"*:<>?\\| ."

// WideKey is a key that joins at least the names a folding volume other than APFS joins, as
// measured on macOS 27 (D-114): HFS+ ignores U+200C–U+200F, U+202A–U+202E, U+206A–U+206F and U+FEFF
// (".mcp.j"+ZWNJ+"son" is ".mcp.json"); exFAT and FAT32 store U+F001–U+F01F as the control
// characters, U+F020–U+F029 as `"*:<>?\|`, space and "." (U+F029+"mcp"+U+F029+"json" is
// ".mcp.json"), and end a name at U+F000 or U+F02A. WideKey drops, maps and cuts like that, maps ı
// to i as upcase tables of other volumes may, and then takes APFSKey, whose full case folding joins
// whatever the case tables of HFS+, exFAT and FAT32 join.
func WideKey(p string) string {
	if isASCII(p) {
		return strings.ToLower(p)
	}
	var b strings.Builder
	b.Grow(len(p))
	cut := false
	for _, r := range p {
		switch {
		case r == '/':
			cut = false
		case cut || hfsIgnorable(r):
			continue
		case r == 0xF000 || r == 0xF02A:
			cut = true
			continue
		case 0xF001 <= r && r <= 0xF01F:
			r -= 0xF000
		case 0xF020 <= r && r <= 0xF029:
			r = rune(sfmASCII[r-0xF020])
		case r == 0x131:
			r = 'i'
		}
		b.WriteRune(r)
	}
	return APFSKey(b.String())
}

// apfsCaser is Unicode full case folding (CaseFolding.txt statuses C and F, not Turkic). Unlike
// other Casers, the one cases.Fold returns is stateless and safe for concurrent use (its doc).
var apfsCaser = cases.Fold()

// APFSKey is the name under which a case-insensitive APFS volume compares p, as measured on macOS
// 27 (DECISIONS D-112): the NFD of the full case folding of p's NFD. ".MCP.JSON", ".mcp.jſon" (long
// s) and ".mcp.json" have one key, as do ".git/conﬁg" (fi ligature) and ".git/config", "Straße" and
// "STRASSE", σ and ς, and the NFC and NFD spellings of a name. "İ" keys as "i" with a combining dot,
// not as "i"; "ı" and fullwidth letters stay apart, and default-ignorable code points (ZWJ, ZWNJ, …)
// are kept, as APFS keeps them.
func APFSKey(p string) string {
	if isASCII(p) {
		return strings.ToLower(p)
	}
	f := apfsCaser.String(norm.NFD.String(p))
	// x/text leaves Cherokee small and capital letters apart; APFS folds them together.
	f = strings.Map(unicode.ToLower, f)
	return norm.NFD.String(f)
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// rules is a pattern list and its exceptions, split into segments once.
type rules struct{ patterns, exceptions [][]string }

func compileRules(patterns, exceptions []string, fold bool) rules {
	split := func(list []string) [][]string {
		out := make([][]string, len(list))
		for i, pat := range list {
			if fold {
				pat = strings.ToLower(pat)
			}
			out[i] = strings.Split(strings.TrimSuffix(pat, "/"), "/")
		}
		return out
	}
	return rules{split(patterns), split(exceptions)}
}

// match is true when, at some segment, a pattern matches a prefix of the segments from there (a match covers
// the entry and everything below it) and no exception matches from the same segment. "**" matches any number
// of segments; other segments use path.Match. It does not allocate: scanners call it for every file.
func (r rules) match(p string) bool {
	for rest, done := p, false; !done; rest, done = nextSegment(rest) {
		if anyPrefix(r.patterns, rest) && !anyPrefix(r.exceptions, rest) {
			return true
		}
	}
	return false
}

// matchSeen is match that also reports whether a pattern matched at some segment, excepted or not.
func (r rules) matchSeen(p string) (match, seen bool) {
	for rest, done := p, false; !done; rest, done = nextSegment(rest) {
		if anyPrefix(r.patterns, rest) {
			if !anyPrefix(r.exceptions, rest) {
				return true, true
			}
			seen = true
		}
	}
	return false, seen
}

func anyPrefix(patterns [][]string, rest string) bool {
	for _, pat := range patterns {
		if matchPrefix(pat, rest, false) {
			return true
		}
	}
	return false
}

// matchPrefix reports whether pat matches the leading segments of rest; done means no segment is left.
func matchPrefix(pat []string, rest string, done bool) bool {
	if len(pat) == 0 {
		return true
	}
	if pat[0] == "**" {
		for {
			if matchPrefix(pat[1:], rest, done) {
				return true
			}
			if done {
				return false
			}
			rest, done = nextSegment(rest)
		}
	}
	if done {
		return false
	}
	if c := pat[0][0]; c != '*' && (rest == "" || rest[0] != c) {
		return false // no segment here starts with "?" or a class, so its first byte is the name's
	}
	seg, _, _ := strings.Cut(rest, "/")
	if ok, _ := path.Match(pat[0], seg); !ok {
		return false
	}
	rest, done = nextSegment(rest)
	return matchPrefix(pat[1:], rest, done)
}

// nextSegment drops the first segment of rest; done reports that none is left.
func nextSegment(rest string) (string, bool) {
	_, after, found := strings.Cut(rest, "/")
	return after, !found
}
