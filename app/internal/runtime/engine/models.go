package engine

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The names of models (agents.md §3.13). An agent lists its models in the config option of the category `model`. A page shows
// each one by the name that the agent's adapter gives it, and as the current one the model that answered last.

// noteOptionsLocked takes the agent's config options into the snapshot, with the names of its models.
func (s *session) noteOptionsLocked(options []contract.AcpSessionConfigOption) {
	if chosenModel(options) != chosenModel(s.options) {
		s.answered = "" // the choice is newer than the last reply
	}
	s.options = options
	s.nameModelsLocked()
}

func (s *session) nameModelsLocked() {
	options := s.options
	if n, ok := s.ag.itself().(contract.ModelNamer); ok {
		options = slices.Clone(options)
		for i, o := range options {
			options[i] = nameModels(n, o, s.answered)
		}
	}
	s.snapshot.ConfigOptions = contract.Some(options)
}

// noteAnswer takes the model of the reply that just ended.
func (s *session) noteAnswer() {
	n, ok := s.ag.itself().(contract.ModelNamer)
	if !ok {
		return
	}
	last := n.LastModel(s.ctx, s.id)
	s.mu.Lock()
	defer s.mu.Unlock()
	if last != "" && s.options != nil {
		s.answered = last
		s.nameModelsLocked()
	}
}

type modelOption struct {
	Category, CurrentValue string
	Options                []json.RawMessage
}

// readModelOption is false for an option that is not the one of the models.
func readModelOption(raw json.RawMessage) (o modelOption, ok bool) {
	err := json.Unmarshal(raw, &o)
	return o, err == nil && o.Category == "model"
}

func chosenModel(options []contract.AcpSessionConfigOption) string {
	for _, raw := range options {
		if o, ok := readModelOption(raw); ok {
			return o.CurrentValue
		}
	}
	return ""
}

// nameModels gives the rows of the option for the model their names, and leaves any other option as it is. answered is the id
// of the model that answered since the current row was chosen, or "".
func nameModels(n contract.ModelNamer, raw json.RawMessage, answered string) json.RawMessage {
	o, ok := readModelOption(raw)
	if !ok {
		return raw
	}
	last, same := "", "" // the name of that model, and the first row that has it
	if answered != "" {
		last = n.ModelName(contract.ListedModel{Value: answered})
	}
	rows, current := slices.Clone(o.Options), o.CurrentValue
	for i, r := range rows {
		var m contract.ListedModel
		if json.Unmarshal(r, &m) != nil || m.Value == "" {
			return raw // rows in groups: no agent whose models are known sends them
		}
		name := n.ModelName(m)
		if name == last {
			same = cmp.Or(same, m.Value)
		}
		switch {
		case last == "" || m.Value != current:
		case m.Value == "default":
			name, last = "Default ("+last+")", ""
		case name == last || strings.HasPrefix(last, name+" "): // the same model, and its version is in last
			name, last = last, ""
		}
		rows[i] = withFields(r, map[string]any{"name": name})
	}
	if last != "" { // it answered in another model than the chosen one
		if same == "" {
			row, _ := contract.Marshal(map[string]string{"value": answered, "name": last})
			rows, same = append(rows, row), answered
		}
		current = same
	}
	return withFields(raw, map[string]any{"currentValue": current, "options": rows})
}

// withFields is a JSON object with these fields in place of its own.
func withFields(raw json.RawMessage, fields map[string]any) json.RawMessage {
	m := map[string]json.RawMessage{}
	_ = json.Unmarshal(raw, &m)
	for k, v := range fields {
		m[k], _ = contract.Marshal(v)
	}
	out, _ := contract.Marshal(m)
	return out
}
