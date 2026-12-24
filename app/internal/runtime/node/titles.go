package node

import "github.com/hazemdawahi/lunafold/app/internal/contract"

// redactTitle is msg with the title of its session redacted as the event of the same title is (stream.md §8.7): it is often
// the owner's first words.
func (n *Node) redactTitle(msg contract.Message) contract.Message {
	switch m := msg.(type) {
	case *contract.SessionRegisterMsg:
		if m.Session.Title != nil {
			out, title := *m, n.redactText(*m.Session.Title)
			out.Session.Title = &title
			return &out
		}
	case *contract.SessionStateMsg:
		if m.Snapshot == nil {
			return msg
		}
		if title, ok := m.Snapshot.Title.Get(); ok {
			out, snapshot := *m, *m.Snapshot
			snapshot.Title = contract.Some(n.redactText(title))
			out.Snapshot = &snapshot
			return &out
		}
	}
	return msg
}
