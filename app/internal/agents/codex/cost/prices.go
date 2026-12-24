package cost

import "regexp"

// OpenAI's prices in dollars for a million tokens, read on December 24, 2026 at
// https://developers.openai.com/api/docs/pricing. They are the models that Codex 0.171.0 to 0.180.0 offer.
//
// The page writes out each price at each speed. They all follow from the standard ones: a faster speed costs a multiple of
// all four, and a request over longInput costs twice as much for input of each kind and one and a half times for output.
var prices = map[string]price{
	"gpt-6.3-astra": {rate{8, 0.4, 10, 40}, 2, 0},
	"gpt-6.2-astra": {rate{8, 0.4, 10, 40}, 2, ultrafast},
	"gpt-6-astra":   {rate{10, 1, 12.5, 50}, 2, ultrafast},
	"gpt-6.2-sol":   {rate{2, 0.1, 2.5, 10}, 2, ultrafast},
	"gpt-6.1-sol":   {rate{2, 0.1, 2.5, 10}, 2, ultrafast},
	"gpt-6-sol":     {rate{2, 0.2, 2.5, 10}, 2, 0},
	"gpt-6.1-terra": {rate{1, 0.05, 1.25, 5}, 2, 0},
	"gpt-6-luna":    {rate{0.1, 0.01, 0.125, 0.5}, 2, 0},
	"gpt-5.6-sol":   {rate{5, 0.5, 6.25, 30}, 2, 0},
	"gpt-5.6-terra": {rate{2, 0.2, 2.5, 12}, 2, 0},
	"gpt-5.6-luna":  {rate{0.2, 0.02, 0.25, 1.2}, 2, 0},
	"gpt-5.5":       {rate{5, 0.5, 5, 30}, 2.5, 0}, // it takes nothing for a write into the cache beyond the input itself
}

// unknown is what a model costs that is not among them: as much as the dearest of the page in each of the four. That one is
// gpt-6.2-cyber, and the models that end in -pro take the whole price for input from the cache.
var unknown = price{rate{40, 40, 50, 200}, 2.5, ultrafast}

const (
	longInput = 272_000 // input tokens of one request, those from the cache included
	ultrafast = 6       // two models cost 3 until February 28, 2027: this is what they cost after it
)

type price struct {
	standard rate
	fast     float64 // times standard
	ultra    float64 // times standard; 0: not offered
}

type rate struct{ input, cached, written, output float64 }

// dated is the end of a name that means one fixed version of a model.
var dated = regexp.MustCompile(`-\d{4}-\d{2}-\d{2}$`)

// rateOf is what a request costs. What the list does not have costs what the dearest there does, and known is false.
func rateOf(model, tier string, long bool) (r rate, known bool) {
	p, known := prices[dated.ReplaceAllString(model, "")]
	if !known {
		p = unknown
	}
	times := 1.0
	switch tier {
	case "", "default", "flex": // for the first two Codex asks for no speed at all. Flex costs half on some models: too high is right here
	case "priority", "fast":
		times = p.fast
	case "ultrafast": // it stays in the settings when the person picks a model that is not sold in it, and Codex asks for none then
		times = max(p.ultra, 1)
	default:
		times, known = ultrafast, false
	}
	in, out := times, times
	if long {
		in, out = 2*times, 1.5*times
	}
	s := p.standard
	return rate{s.input * in, s.cached * in, s.written * in, s.output * out}, known
}
