package cost

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
)

func testTurn(model string) string {
	return fmt.Sprintf(`{"timestamp":"2026-12-24T10:00:00.000Z","type":"turn_context","payload":{"turn_id":"t","cwd":"/w","model":%q}}`, model)
}

func testTier(tier string) string {
	return fmt.Sprintf(`{"type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"model":"gpt-6-luna","service_tier":%s}}}`, tier)
}

// testAnswer is Codex's record of one answer; without a model as 0.171.0 writes it.
func testAnswer(model string, input, cached, written, output int) string {
	if model != "" {
		model = fmt.Sprintf(`"model":%q,`, model)
	}
	return fmt.Sprintf(`{"type":"token_usage_record","payload":{"thread_id":"s","response_id":"r",%s"usage":{"input_tokens":%d,"cached_input_tokens":%d,"cache_write_input_tokens":%d,"output_tokens":%d,"reasoning_output_tokens":%d,"total_tokens":%d},"thread_token_usage":{"input_tokens":99999999,"output_tokens":99999999}}}`,
		model, input, cached, written, output, output/2, input+output)
}

// testMeta is the first line of a file: whose it is, what started it, and Codex's version.
func testMeta(id, source, version string) string {
	return fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cli_version":%q,"source":{"subagent":{"other":"x"}},"thread_source":%s}}`, id, version, source)
}

// testReview is what a session's file holds of one request of the model that reviews its commands.
func testReview(guardian string, input int) string {
	return fmt.Sprintf(`{"type":"event_msg","payload":{"type":"raw_response_completed","response_id":"r",%s"token_usage":{"input_tokens":%d,"cached_input_tokens":0,"cache_write_input_tokens":0,"output_tokens":0},"usage_metadata":null}}`, guardian, input)
}

func testCount(info string) string {
	return `{"type":"event_msg","payload":{"type":"token_count","info":` + info + `,"rate_limits":null}}`
}

func testSum(t *testing.T, want float64, known bool, lines ...string) {
	t.Helper()
	var m Meter
	for _, l := range lines {
		m.Line([]byte(l))
	}
	if got, ok := m.USD(); math.Abs(got-want) > 1e-9 || ok != known {
		t.Errorf("$%.6f known %v, want $%.6f %v", got, ok, want, known)
	}
}

func TestMeter(t *testing.T) {
	for name, c := range map[string]struct {
		want  float64
		known bool
		lines []string
	}{
		"nothing": {0, true, nil},
		// 50,000 new at 2, 40,000 cached at 0.10, 10,000 written at 2.50, 20,000 out at 10
		"each kind of token": {0.1 + 0.004 + 0.025 + 0.2, true, []string{testTurn("gpt-6.2-sol"), testAnswer("gpt-6.2-sol", 100_000, 40_000, 10_000, 20_000)}},
		// 100,000 at 8 and 1,000 at 40, then 100,000 at 0.10 and 1,000 at 0.50
		"another model from the second turn on": {0.84 + 0.0105, true, []string{testTurn("gpt-6.3-astra"), testAnswer("", 100_000, 0, 0, 1000), testTurn("gpt-6-luna"), testAnswer("", 100_000, 0, 0, 1000)}},
		// The request that compacts a session went to the turn's model, and 0.180.0 names the one that the person has just picked.
		"a compaction before a cheaper model": {0.84, false, []string{testTurn("gpt-6.3-astra"), testAnswer("gpt-6-luna", 100_000, 0, 0, 1000)}},
		"a compaction before a dearer model":  {0.84, false, []string{testTurn("gpt-6-luna"), testAnswer("gpt-6.3-astra", 100_000, 0, 0, 1000)}},
		"one model by two names":              {0.0105, true, []string{testTurn("gpt-6-luna-2026-11-02"), testAnswer("gpt-6-luna", 100_000, 0, 0, 1000)}},
		"a record before any turn":            {0.0105, true, []string{testAnswer("gpt-6-luna", 100_000, 0, 0, 1000)}},
		"a model with its date":               {0.0105, true, []string{testTurn("gpt-6-luna-2026-11-02"), testAnswer("", 100_000, 0, 0, 1000)}},
		// Two requests of 200,000 at 2 are not long. One of 272,001 costs 4 for each input token and 15 for output.
		"long is a request, not a session": {0.8 + 1.088004 + 0.015, true, []string{testTurn("gpt-6.2-sol"), testAnswer("", 200_000, 0, 0, 0), testAnswer("", 200_000, 0, 0, 0), testAnswer("", 272_001, 0, 0, 1000)}},
		"272,000 is not long":              {0.544, true, []string{testTurn("gpt-6.2-sol"), testAnswer("", 272_000, 0, 0, 0)}},
		// The compaction is a record with no token_count; the total after it began again. 300,000 at 1.
		"a compaction, and a total that got smaller": {0.3, true, []string{testTurn("gpt-6.1-terra"), testAnswer("", 100_000, 0, 0, 0), testCount(`{"total_token_usage":{"input_tokens":100000}}`),
			testAnswer("", 100_000, 0, 0, 0), testCount(`{"total_token_usage":{"input_tokens":5}}`), testCount("null"), testAnswer("", 100_000, 0, 0, 0)}},
		// The first total of a forked file holds the parent's 9,000,000.
		"a forked file": {0.1, true, []string{testTurn("gpt-6.1-terra"), testAnswer("", 100_000, 0, 0, 0), testCount(`{"total_token_usage":{"input_tokens":9100000}}`)}},
		"a fork of the old kind begins with the parent's lines": {0.1, true, []string{testMeta("f", "null", "0.180.0"), testMeta("s", "null", "0.180.0"), testTurn("gpt-6.3-astra"), testAnswer("", 100_000, 0, 0, 0),
			testTurn("gpt-6.1-terra"), strings.Replace(testAnswer("", 100_000, 0, 0, 0), `"thread_id":"s"`, `"thread_id":"f"`, 1)}},
		// 100,000 at 1 for the session, and 100,000 at 0.20 for the review of a command
		"a review of a command": {0.12, true, []string{testMeta("s", "null", "0.180.0"), testTurn("gpt-6.1-terra"), testAnswer("gpt-6.1-terra", 100_000, 0, 0, 0),
			testReview(`"guardian":{"parent_turn_id":"t","model":"gpt-5.6-luna"},`, 100_000), testReview("", 100_000)}},
		"the reviewer's own file, all in the session's": {0, true, []string{testMeta("s", `"guardian_review"`, "0.175.0"), testTurn("gpt-5.6-luna"), testAnswer("gpt-5.6-luna", 100_000, 0, 0, 0)}},
		"the reviewer's own file, nowhere else":         {0.02, true, []string{testMeta("s", `"guardian_review"`, "0.174.0"), testTurn("gpt-5.6-luna"), testAnswer("gpt-5.6-luna", 100_000, 0, 0, 0)}},
		// 100,000 at 1, then Fast at 2, then the speed that is nobody's wish at 1 again
		"the speed changes":          {0.1 + 0.2 + 0.1 + 0.1, true, []string{testTurn("gpt-6.1-terra"), testAnswer("", 100_000, 0, 0, 0), testTier(`"priority"`), testAnswer("", 100_000, 0, 0, 0), testTier(`"default"`), testAnswer("", 100_000, 0, 0, 0), testTier("null"), testAnswer("", 100_000, 0, 0, 0)}},
		"GPT-5.5 is faster for more": {1.25, true, []string{testTurn("gpt-5.5"), testTier(`"priority"`), testAnswer("", 100_000, 0, 0, 0)}},
		"Ultrafast":                  {1.2, true, []string{testTurn("gpt-6.1-sol"), testTier(`"ultrafast"`), testAnswer("", 100_000, 0, 0, 0)}},
		// 100,000 at 40 and 1,000 at 200. One such answer is enough for "not known".
		"a model that is not in the list": {4.2 + 0.1, false, []string{testTurn("gpt-9-nova"), testAnswer("", 100_000, 0, 0, 1000), testTurn("gpt-6.1-terra"), testAnswer("", 100_000, 0, 0, 0)}},
		"no model at all":                 {4, false, []string{testAnswer("", 100_000, 0, 0, 0)}},
		// 100,000 at 0.10, six times and once
		"a speed that is not in the list":       {0.06, false, []string{testTurn("gpt-6-luna"), testTier(`"warp"`), testAnswer("", 100_000, 0, 0, 0)}},
		"a speed that the model is not sold in": {0.01, true, []string{testTurn("gpt-6-luna"), testTier(`"ultrafast"`), testAnswer("", 100_000, 0, 0, 0)}},
		"lines that are none": {0.1, true, []string{testTurn("gpt-6.1-terra"), "", "null", "[]", `{"type":"token_usage_record"`, `{"type":"token_usage_record","payload":{}}`, `{"type":"token_usage_record","payload":{"usage":{"input_tokens":"many"}}}`,
			testAnswer("", 100_000, 0, 0, 0), testAnswer("", 100_000, 0, 0, 0)[:200], `{"type":"response_item","payload":{"type":"message","text":"a \"token_usage_record\" and a \"turn_context\"","model":"gpt-9-nova","usage":{"input_tokens":5}}}`}},
		"counts that cannot be": {0.0001, true, []string{testTurn("gpt-6.1-terra"), testAnswer("", 100, 2000, 0, -5), testAnswer("", -100, 0, 0, 0)}},
	} {
		t.Run(name, func(t *testing.T) { testSum(t, c.want, c.known, c.lines...) })
	}
}

// A session that moves takes the meter along as JSON: wherever it is cut, the sum is the same to the last digit.
func TestMeterMoves(t *testing.T) {
	lines := []string{testMeta("s", "null", "0.180.0"), testTurn("gpt-6.2-sol"), testAnswer("", 13_440, 7_936, 11, 62), testCount("null"), testMeta("t", "null", "0.180.0"), testReview(`"guardian":{"model":"gpt-5.6-luna"},`, 9_871), testTier(`"priority"`), testAnswer("gpt-6.3-astra", 300_001, 200_000, 77, 4_321), testTurn("gpt-9-nova"),
		testAnswer("", 7, 0, 0, 3), testTier(`"default"`), testTurn("gpt-5.6-luna"), testAnswer("", 13_551, 13_522, 0, 54), testAnswer("", 13_637, 13_600, 5, 9)}
	var whole Meter
	for _, l := range lines {
		whole.Line([]byte(l))
	}
	if whole.Sum == 0 || !whole.Rough {
		t.Fatal(whole)
	}
	for cut := range len(lines) + 1 {
		var here, there Meter
		for _, l := range lines[:cut] {
			here.Line([]byte(l))
		}
		raw, err := json.Marshal(here)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &there); err != nil {
			t.Fatal(err)
		}
		for _, l := range lines[cut:] {
			there.Line([]byte(l))
		}
		if there != whole {
			t.Errorf("cut at %d: %+v, whole %+v", cut, there, whole)
		}
	}
}

// What is not in the list must never cost less than something that is.
func TestDearest(t *testing.T) {
	for _, long := range []bool{false, true} {
		for _, tier := range []string{"", "priority", "ultrafast", "warp"} {
			top, known := rateOf("gpt-9-nova", tier, long)
			if known {
				t.Error("a model that nobody knows has a price")
			}
			for model := range prices {
				r, known := rateOf(model, tier, long)
				// GPT-5.5 has 272,000 tokens of room, so it never gets a long request
				if known && !(model == "gpt-5.5" && long) && (r.input > top.input || r.cached > top.cached || r.written > top.written || r.output > top.output) {
					t.Errorf("%s at %q costs %v, the dearest %v", model, tier, r, top)
				}
			}
		}
	}
}

// Prices of OpenAI's page, written off by hand: input, cached, written, output.
func TestPrices(t *testing.T) {
	for _, c := range []struct {
		model, tier string
		long        bool
		want        rate
	}{
		{"gpt-6.3-astra", "", false, rate{8, 0.40, 10, 40}},
		{"gpt-6.3-astra", "priority", true, rate{32, 1.60, 40, 120}},
		{"gpt-6-astra", "ultrafast", true, rate{120, 12, 150, 450}},
		{"gpt-6.1-sol", "ultrafast", false, rate{12, 0.60, 15, 60}},
		{"gpt-6-sol", "fast", false, rate{4, 0.40, 5, 20}},
		{"gpt-5.6-sol", "", true, rate{10, 1, 12.50, 45}},
		{"gpt-5.6-terra", "priority", true, rate{8, 0.80, 10, 36}},
		{"gpt-5.6-luna", "", false, rate{0.20, 0.02, 0.25, 1.20}},
		{"gpt-5.5", "priority", false, rate{12.50, 1.25, 12.50, 75}},
	} {
		got, known := rateOf(c.model, c.tier, c.long)
		near := func(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
		if !known || !near(got.input, c.want.input) || !near(got.cached, c.want.cached) || !near(got.written, c.want.written) || !near(got.output, c.want.output) {
			t.Errorf("%s: %v %v, want %v", strings.TrimSpace(c.model+" "+c.tier), got, known, c.want)
		}
	}
}
