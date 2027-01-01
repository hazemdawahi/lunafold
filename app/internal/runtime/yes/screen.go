package yes

import (
	"strings"
	"unicode"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// Screen is one thing that the person sees, on the page or in the terminal.
type Screen struct {
	Title   string
	Lines   []string
	Asked   string   // who asked, and when
	Buttons []string // for Show
}

// need is what a button asks for before it counts (trust.md §13.2).
type need string

const (
	needClick    need = "click"
	needPassword need = "password" // the field: the password of the yes key, a new one, or the recovery code
	needPasskey  need = "passkey"
	needMake     need = "make"
)

type button struct {
	text string
	need need
}

func newButton(text string, n need) button { return button{text, n} }

type screen struct {
	Screen
	buttons []button
	code    string // the recovery code, to keep
	field   string // the words over the field; "": "Password for your yes on this computer"
	twice   bool   // the field is asked for twice
	stop    bool   // the second button only stops
	// press makes what the browser hands to the passkey.
	press func(button int) (any, error)
	// check looks at an answer that is more than a click. again: its words are shown and the question stays.
	check func(reply) error
}

// reply is what came back. The words of a secret go nowhere but into check.
type reply struct {
	button        int
	secret, twice string
	passkey       *contract.PasskeyYes
	made          *madeKey
}

// again is said to the person, who can try once more.
type again string

func (a again) Error() string { return string(a) }

func (s *screen) fieldWords() string {
	if s.field != "" {
		return s.field
	}
	return "Password for your yes on this computer"
}

func (s *screen) clean() {
	s.Title, s.Asked = clean(s.Title), clean(s.Asked)
	lines := make([]string, len(s.Lines))
	for i, l := range s.Lines {
		lines[i] = clean(l)
	}
	s.Lines = lines
	for i := range s.buttons {
		s.buttons[i].text = clean(s.buttons[i].text)
	}
}

// clean takes out what could move the cursor of a terminal or turn the order of the letters.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsGraphic(r) {
			return r
		}
		return '?'
	}, s)
}
