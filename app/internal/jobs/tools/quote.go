package tools

import (
	"errors"
	"regexp"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

var (
	// plainWord needs no quotes in a shell, and plainOnPC none in cmd.exe. Its own commands take what follows a / for a switch,
	// also in the middle of a word: rd /s /q runs/s would delete all of runs. And for a .cmd a = or a , ends a word.
	plainWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)
	plainOnPC = regexp.MustCompile(`^/?[A-Za-z0-9_.:\\@+-]+$`)
)

// IsPlainWord reports whether a word needs no quotes in a shell.
func IsPlainWord(word string) bool { return plainWord.MatchString(word) }

// errUnsafeWord is a word that cmd.exe, or a .cmd that hands it on, reads as more than a word, whatever stands around it.
var errUnsafeWord = errors.New("a word that no quotes make safe")

// Quote makes one line of the words that somebody typed behind --, for the shell of a device whose system is os, as its hello
// says it (jobs.md §14.6): one word is a line as it is, several are quoted one by one. An error is a word that no quotes make
// safe there, and nothing was sent.
func Quote(os string, words []string) (line string, err error) {
	if len(words) == 1 {
		return words[0], nil
	}
	quote := quoteForShell
	if os == string(contract.OSWindows) {
		quote = quoteForPC
	}
	out := make([]string, len(words))
	for i, w := range words {
		if out[i], err = quote(w, i == 0); err != nil {
			return "", err
		}
	}
	return strings.Join(out, " "), nil
}

func quoteForShell(w string, _ bool) (string, error) {
	if plainWord.MatchString(w) {
		return w, nil
	}
	return "'" + strings.ReplaceAll(w, "'", `'\''`) + "'", nil
}

// quoteForPC writes no ^: npm and every other .cmd read their line a second time, when the ^ are gone. program: the word names
// the program, and cmd.exe takes what follows a / there for a switch.
func quoteForPC(w string, program bool) (string, error) {
	if strings.ContainsAny(w, "\"%!^&|<>\r\n") {
		return "", errUnsafeWord
	}
	if program {
		w = strings.ReplaceAll(w, "/", `\`)
	}
	if plainOnPC.MatchString(w) {
		return w, nil
	}
	end := w[len(strings.TrimRight(w, `\`)):] // a \ in front of a quote would take it into the word
	return `"` + w + end + `"`, nil
}
