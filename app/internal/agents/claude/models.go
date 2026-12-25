package claude

import (
	"cmp"
	"context"
	"encoding/json"
	"os"
	"regexp"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The names of Claude's models (agents.md §3.13).

var _ contract.ModelNamer = (*Adapter)(nil)

// modelID is a model's id as its maker or a gateway writes it: "claude-opus-5-6", "claude-haiku-5-5-20261001",
// "claude-opus-5-6[1m]", "us.anthropic.claude-opus-5-6-v1:0", "anthropic/claude-opus-5.6".
var modelID = regexp.MustCompile(`^(?:.*[./])?claude-([a-z]+)-(\d{1,2})(?:[-.](\d{1,2}))?(?:[-@]\d{8})?(?:-v\d+(?::\d+)?)?(?:\[\w+\])?$`)

// modelWords is a model's name at the start of a description: "Opus 5.6 with 1M context".
var modelWords = regexp.MustCompile(`^(?:Claude )?([A-Z][a-z]+ \d{1,2}(?:\.\d{1,2})?)(?:$|[ ,(])`)

// nameOfModel is the name in an id of a known form, "" for any other word.
func nameOfModel(id string) string {
	m := modelID.FindStringSubmatch(id)
	if m == nil {
		return ""
	}
	name := strings.ToUpper(m[1][:1]) + m[1][1:] + " " + m[2]
	if m[3] != "" {
		name += "." + m[3]
	}
	return name
}

// ModelName implements contract.ModelNamer.
func (a *Adapter) ModelName(m contract.ListedModel) string {
	if m.Value != "default" {
		return cmp.Or(nameOfModel(m.Value), m.Name, m.Value)
	}
	of := nameOfModel(m.Description)
	if w := modelWords.FindStringSubmatch(m.Description); w != nil {
		of = w[1]
	}
	if of == "" {
		return "Default"
	}
	return "Default (" + of + ")"
}

// LastModel implements contract.ModelNamer: the model in the newest answer of the conversation itself.
func (a *Adapter) LastModel(ctx context.Context, sessionID string) (model string) {
	files, err := a.Locate(ctx, sessionID)
	if err != nil {
		return ""
	}
	f, err := os.Open(files.Transcript)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return ""
	}
	_ = eachLineBackward(f, st.Size(), func(line []byte) bool {
		var rec record
		if json.Unmarshal(line, &rec) != nil || rec.Type != "assistant" || rec.IsSidechain {
			return true
		}
		if m, _ := decodeMessage(rec.Message); m.Model != "<synthetic>" { // Claude Code wrote that one itself, for an error
			model = m.Model
		}
		return model == ""
	})
	return model
}
