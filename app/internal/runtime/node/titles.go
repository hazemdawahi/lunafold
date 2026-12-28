package node

import (
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// redactTitle is msg with the title of its session redacted as the event of the same title is (stream.md §8.7): it is often
// the owner's first words. One of an old conversation shows no key that the conversation itself went up without (D-878).
func (n *Node) redactTitle(msg contract.Message) contract.Message {
	switch m := msg.(type) {
	case *contract.SessionRegisterMsg:
		if m.Session.Title != nil {
			out, title := *m, n.cleanTitle(*m.Session.Title)
			out.Session.Title = &title
			return &out
		}
	case *contract.SessionStateMsg:
		if m.Snapshot == nil {
			return msg
		}
		if title, ok := m.Snapshot.Title.Get(); ok {
			out, snapshot := *m, *m.Snapshot
			snapshot.Title = contract.Some(n.cleanTitle(title))
			out.Snapshot = &snapshot
			return &out
		}
	}
	return msg
}

func (n *Node) cleanTitle(s string) string {
	s = n.redactText(s)
	// A title is a prompt's beginning, cut (agents.md §3.5), maybe in the middle of a secret: then no exact match finds it.
	if open := n.Tokenizer.OpenSecret(s); open >= contract.TitleSecretMinBytes {
		s = strings.TrimSpace(s[:len(s)-open])
	}
	if f := n.cfg.Components.ReplaceKeys; f != nil {
		s, _ = f(s)
	}
	return s
}
