package contract

import "strings"

// ProjectReady says that a machine makes a session's project ready before its first message goes to the agent
// (environment.md §10). False takes the whole of it away: the wait, its lines, the item of group setup, the agent's PATH and
// the note.
const ProjectReady = true

// GitAuthor is who commits on a computer: git's own user.name and user.email. A machine commits under it (agents.md §5).
type GitAuthor struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Valid reports whether both are there, on one line each and at most GitAuthorMaxBytes long.
func (a GitAuthor) Valid() bool {
	for _, s := range []string{a.Name, a.Email} {
		if s == "" || len(s) > GitAuthorMaxBytes || strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f }) {
			return false
		}
	}
	return true
}
