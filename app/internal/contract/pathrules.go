package contract

import (
	"path"
	"strings"
)

// Path rule lists for space namespaces, as gitignore-style patterns that match at any depth:
// state.md §10.3 (never synced) and §10.4 (protected). contracts/examples/state/PathRules.json holds
// the same lists; both conformance tests compare them.
var (
	NeverSyncedPatterns = []string{
		".env", ".env.*", "*.pem", "*.key", "*.p12", "*.pfx", "*.keystore", "*.jks",
		"id_rsa*", "id_ed25519*", "id_ecdsa*", "id_dsa*", ".npmrc", ".pypirc", ".netrc", ".git-credentials",
		".aws/", ".ssh/", ".gnupg/", ".docker/config.json", "credentials.json", "service-account*.json",
		".dev.vars", ".envrc", "*.tfvars", "*.tfstate", "*.tfstate.backup", ".terraform/", ".kube/", "kubeconfig*",
		"*.ppk", "*.p8", "*.mobileprovision", ".pgpass", ".my.cnf", ".yarnrc.yml", ".cargo/credentials*",
		".gem/credentials", ".htpasswd", ".vercel/", ".netlify/", "firebase-adminsdk*.json", "local.settings.json",
		"secrets.yml", "secrets.yaml", "secrets.json", ".git/hooks/",
	}
	NeverSyncedExceptions = []string{".env.example", ".env.sample", ".env.template"}
	ProtectedPatterns     = []string{
		".git/**", ".claude/**", ".mcp.json", ".envrc", ".vscode/**", ".idea/**", ".devcontainer/**", ".husky/**",
	}
	ProtectedExceptions = []string{
		".git/objects/**", ".git/refs/**", ".git/packed-refs", ".git/HEAD", ".git/index", ".git/logs/**",
		".git/ORIG_HEAD", ".git/FETCH_HEAD", ".git/MERGE_HEAD", ".claude/agent-memory/**",
	}
)

// PathRules is the shape of examples/state/PathRules.json (state.json PathRules).
type PathRules struct {
	NeverSynced           []string `json:"neverSynced"`
	NeverSyncedExceptions []string `json:"neverSyncedExceptions"`
	Protected             []string `json:"protected"`
	ProtectedExceptions   []string `json:"protectedExceptions"`
}

var (
	neverSynced       = compileRules(NeverSyncedPatterns, NeverSyncedExceptions, false)
	neverSyncedFolded = compileRules(NeverSyncedPatterns, NeverSyncedExceptions, true)
	protected         = compileRules(ProtectedPatterns, ProtectedExceptions, false)
	protectedFolded   = compileRules(ProtectedPatterns, ProtectedExceptions, true)
)

// IsNeverSynced reports whether a space path is on the never-synced list (state.md §10.3), as spelled.
func IsNeverSynced(p string) bool { return neverSynced.match(p) }

// IsProtected reports whether a space path is protected (state.md §10.4), as spelled.
func IsProtected(p string) bool { return protected.match(p) }

// IsNeverSyncedIn is IsNeverSynced in a namespace with the given caseInsensitive flag: a case-insensitive
// space compares fold(p) (state.md §5.3) with the folded list, so ".ENV" is ".env" (webdav.md §1).
func IsNeverSyncedIn(p string, caseInsensitive bool) bool {
	if caseInsensitive {
		return neverSyncedFolded.match(strings.ToLower(p))
	}
	return neverSynced.match(p)
}

// IsProtectedIn is IsProtected in a namespace with the given caseInsensitive flag: a case-insensitive space
// compares fold(p) with the folded list, so ".VSCODE/tasks.json" is protected and ".git/head" is not.
func IsProtectedIn(p string, caseInsensitive bool) bool {
	if caseInsensitive {
		return protectedFolded.match(strings.ToLower(p))
	}
	return protected.match(p)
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
