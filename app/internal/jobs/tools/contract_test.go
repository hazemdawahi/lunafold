package tools

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
)

// What an agent reads of us is a part of the contract: jobs.md has the words, and these are the same.
func TestTextsAreThoseOfTheContract(t *testing.T) {
	b, err := os.ReadFile("../../../../contracts/jobs.md")
	if err != nil {
		t.Fatal(err)
	}
	flat := func(text string) string {
		return strings.Join(strings.Fields(strings.ReplaceAll(text, "\n> ", "\n")), " ")
	}
	doc := flat(string(b))
	var list []struct{ Name, Description string }
	if err := json.Unmarshal([]byte(tools), &list); err != nil {
		t.Fatal(err)
	}
	for _, tool := range list {
		if !strings.Contains(doc, "| `"+tool.Name+"` | "+tool.Description+" |") {
			t.Errorf("%s: %s", tool.Name, tool.Description)
		}
	}
	job := contract.Job{JobRecord: contract.JobRecord{JobID: "job_01m9zknw9rng13fcgt7jp9hjkc", Command: "x"}, State: contract.JobRunning}
	lines := regexp.MustCompile(`(?m)^- job_.*$`)
	named := func(text, line string) string { return lines.ReplaceAllLiteralString(text, line) }
	for what, text := range map[string]string{
		"instructions":           kept + instructions,
		"for one without keeper": notKept,
		"a move":                 elsewhere,
		"no reason":              noReason,
		"three waits":            enough,
		"another session's":      strangers,
		"in front of a prompt":   named(store.Words{}.Block([]contract.Job{job}, nil), "- <jobId>: <state in words>. Command: \"<name>\""),
		"after a restart":        named(strings.Replace(store.Words{}.AfterRestart("<machine>", []contract.Job{job}), "machine restarted at 00:00", "<machine> restarted at <time>", 1), "- <jobId>: ran <how long>. Command: \"<name>\""),
	} {
		if !strings.Contains(doc, flat(text)) {
			t.Errorf("%s: the contract has other words than\n%s", what, text)
		}
	}
}
