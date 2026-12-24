// Package cost says what a session of Codex cost with an API key: Codex itself says it nowhere, and the daily limit of
// contracts/modes.md §11 has to count something (D-753). It reads the session's file and OpenAI's prices.
package cost

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"

	"golang.org/x/mod/semver"
)

// Meter adds up one session file. The zero value is ready, and as JSON it can wait in a checkpoint and go on elsewhere.
type Meter struct {
	Sum    float64 `json:"sum"`              // dollars
	Rough  bool    `json:"rough,omitempty"`  // part of Sum is rather too high: something has no price in the list, or it is one of two models
	Thread string  `json:"thread,omitempty"` // whose answers count: a forked file can begin with those of its parent
	Model  string  `json:"model,omitempty"`  // the turn's
	Tier   string  `json:"tier,omitempty"`
}

// usage is how Codex counts one answer. The reasoning is in Output, and Cached and Written are in Input.
type usage struct {
	Input   int64 `json:"input_tokens"`
	Cached  int64 `json:"cached_input_tokens"`
	Written int64 `json:"cache_write_input_tokens"`
	Output  int64 `json:"output_tokens"`
}

// wanted is what stands in the lines that count. Nearly every line has none of it, and some have megabytes.
var wanted = [][]byte{[]byte(`"session_meta"`), []byte(`"turn_context"`), []byte(`"thread_settings_applied"`), []byte(`"token_usage_record"`), []byte(`"raw_response_completed"`)}

// Line takes the complete lines of the file, each one once and in order. What it does not need or cannot read, it leaves out.
//
// It counts Codex's record of each answer, and not the totals in token_count: those leave out the request that compacts a
// session, and in a forked one they begin with what its parent used.
func (m *Meter) Line(raw []byte) {
	if !slices.ContainsFunc(wanted, func(w []byte) bool { return bytes.Contains(raw, w) }) {
		return
	}
	var line struct {
		Type    string
		Payload struct {
			Type     string
			ID       string
			Version  string `json:"cli_version"`
			Source   string `json:"thread_source"`
			Thread   string `json:"thread_id"`
			Model    string
			Usage    *usage
			Settings struct {
				Tier string `json:"service_tier"`
			} `json:"thread_settings"`
			Guardian *struct{ Model string }
			Tokens   *usage `json:"token_usage"`
		}
	}
	if json.Unmarshal(raw, &line) != nil {
		return
	}
	switch p := line.Payload; {
	case line.Type == "session_meta" && m.Thread == "": // the first one: a forked file can have its parent's, too
		m.Thread = p.ID
		// What reviews commands (the mode Auto review) has a file of its own. Since Codex 0.175.0 the session's file holds all
		// that it asks, too, and when two of them review at once the second one has no file. Before, its requests are nowhere.
		if p.Source == "guardian_review" && semver.Compare("v"+p.Version, "v0.175.0") >= 0 {
			m.Thread = "none"
		}
	case line.Type == "turn_context":
		m.Model = p.Model
	case line.Type == "event_msg" && p.Type == "thread_settings_applied":
		m.Tier = p.Settings.Tier
	case line.Type == "event_msg" && p.Type == "raw_response_completed" && p.Guardian != nil && p.Tokens != nil:
		m.Sum += m.cost(p.Guardian.Model, p.Tokens)
	case line.Type == "token_usage_record" && p.Usage != nil && (p.Thread == m.Thread || m.Thread == ""):
		// The two names differ for the request that compacts a session after the person picked another model: it went to the
		// turn's, and 0.180.0 names the new one. 0.171.0 names none.
		named, turn := m.cost(cmp.Or(p.Model, m.Model), p.Usage), m.cost(cmp.Or(m.Model, p.Model), p.Usage)
		m.Sum += max(named, turn)
		m.Rough = m.Rough || named != turn
	}
}

// cost is what one request to the model cost.
func (m *Meter) cost(model string, u *usage) float64 {
	r, known := rateOf(model, m.Tier, u.Input > longInput)
	m.Rough = m.Rough || !known
	cached, written, output := max(u.Cached, 0), max(u.Written, 0), max(u.Output, 0)
	fresh := max(u.Input-cached-written, 0)
	return (float64(fresh)*r.input + float64(cached)*r.cached + float64(written)*r.written + float64(output)*r.output) / 1e6
}

// USD is the sum so far. Without known, part of it is too high rather than too low.
func (m *Meter) USD() (total float64, known bool) { return m.Sum, !m.Rough }
