package jobs

import (
	"slices"
	"strings"
)

// Words splits a command as a shell does: its words, with their quotes still on them, and the operators between them. The
// redirection of errors into the output, 2>&1, is one word. So two commands that differ only in their spaces have the same
// words (jobs.md §3.1).
func Words(command string) []string {
	var words []string
	start := -1 // of the word that is open
	end := func(at int) {
		if start >= 0 {
			words = append(words, command[start:at])
		}
		start = -1
	}
	for i := 0; i < len(command); {
		rest := command[i:]
		if op := operator(rest, start < 0); op != "" {
			end(i)
			words = append(words, op)
			i += len(op)
		} else if rest[0] == ' ' || rest[0] == '\t' {
			end(i)
			i++
		} else {
			if start < 0 {
				start = i
			}
			i += together(rest)
		}
	}
	end(len(command))
	return words
}

var operators = []string{"&&", "||", "|&", ";;", ">>", "<<", "&", "|", ";", "<", ">", "(", ")", "\n"} // the longer ones first

func operator(s string, newWord bool) string {
	const errorsToo = "2>&1"
	if newWord && strings.HasPrefix(s, errorsToo) && (len(s) == len(errorsToo) || strings.IndexByte(" \t\n;&|)", s[len(errorsToo)]) >= 0) {
		return errorsToo
	}
	for _, op := range operators {
		if strings.HasPrefix(s, op) {
			return op
		}
	}
	return ""
}

// together is how many bytes at the beginning of s are one piece: an escaped character, a quoted text, else one byte.
func together(s string) int {
	switch quote := s[0]; quote {
	case '\\':
		return min(2, len(s))
	case '\'':
		if i := strings.IndexByte(s[1:], quote); i >= 0 {
			return i + 2
		}
		return len(s)
	case '"', '`':
		for i := 1; i < len(s); i++ {
			if s[i] == quote {
				return i + 1
			}
			if s[i] == '\\' {
				i++
			}
		}
		return len(s)
	}
	return 1
}

// CutFilter takes a last `| tail …`, `| head …`, `| grep …` or `| tee …` off a command. The command's exit code is then the
// one of that filter, whatever came before it (jobs.md §3.1, §5).
func CutFilter(words []string) (rest []string, filter string) {
	pipe := -1
	for i, w := range words {
		switch w {
		case "|":
			pipe = i
		case "&&", "||", "|&", ";", ";;", "&", "(", ")", "\n":
			pipe = -1
		}
	}
	if pipe < 0 || pipe+1 == len(words) || !slices.Contains([]string{"tail", "head", "grep", "tee"}, words[pipe+1]) {
		return words, ""
	}
	return words[:pipe], words[pipe+1]
}
