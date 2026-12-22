package machinepower

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/machinepower/fakecloud"
)

// The commands, the sign-in options and the states here are those of power.md §5.4, word for word.
func TestTablesAreTheContracts(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "contracts", "power.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, text, _ := strings.Cut(string(raw), "\n### 5.4 Commands\n")
	text, _, _ = strings.Cut(text, "\n## 6. ")
	quoted := regexp.MustCompile("`([^`]+)`")
	fields := map[string]string{} // what Q and F stand for
	for _, m := range regexp.MustCompile(`(?m)^(aws|azure|gcp) +(\S+)$`).FindAllStringSubmatch(text, -1) {
		fields[m[1]] = m[2]
	}
	// command writes a command of the contract as this package does.
	command := func(provider, text string) string {
		words := strings.Fields(text)[1:]
		for i, w := range words {
			switch w {
			case "ID", "R", "Z", "P", "S":
				words[i] = "{" + w + "}"
			case "Q":
				words[i] = fields[provider]
			case "--format=F":
				words[i] = "--format=" + fields[provider]
			}
			for _, m := range []string{"=M", ":M"} {
				if before, ok := strings.CutSuffix(w, m); ok {
					words[i] = before + m[:1] + "{M}"
				}
			}
		}
		return strings.Join(words, " ")
	}
	columns := [][]contract.PowerAction{{contract.PowerRead, contract.PowerStart, contract.PowerStop}, {tagServer, listSignIns}}
	table, seen, words := -1, 0, map[string]map[string]string{}
	var names []string
	for line := range strings.Lines(text) {
		cells := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
		first := quoted.FindStringSubmatch(cells[0])
		switch {
		case !strings.HasPrefix(line, "| `"):
		case first[1] == "provider" || first[1] == "state":
			if table++; table == 2 {
				names = cells[1:]
			}
		case table < 2:
			p := contract.HostProvider(first[1])
			row, _ := contract.PowerProviderOf(p)
			for i, a := range columns[table] {
				want := ""
				if m := quoted.FindStringSubmatch(cells[i+1]); m != nil {
					if !strings.HasPrefix(m[1], row.Tool+" ") {
						t.Errorf("%s %s is not a command of %s: %s", p, a, row.Tool, m[1])
					}
					want = command(first[1], m[1])
				}
				if got := commands[p][a]; got != want {
					t.Errorf("%s %s: %q\nthe contract has %q", p, a, got, want)
				}
				seen++
			}
		default:
			for i, name := range names {
				for _, m := range quoted.FindAllStringSubmatch(cells[i+1], -1) {
					if words[strings.TrimSpace(name)] == nil {
						words[strings.TrimSpace(name)] = map[string]string{}
					}
					words[strings.TrimSpace(name)][m[1]] = first[1]
				}
			}
		}
	}
	if seen != 25 || len(words) != 5 {
		t.Fatalf("%d commands, states of %d providers", seen, len(words))
	}
	for name, p := range map[string]contract.HostProvider{"AWS": "aws", "Google Cloud": "gcp", "Azure (`VM ...`)": "azure", "Hetzner": "hetzner", "DigitalOcean": "digitalocean"} {
		got := map[string]string{}
		for word, state := range states[p] {
			got[strings.TrimPrefix(word, "VM ")] = string(state)
		}
		if !maps.Equal(got, words[name]) {
			t.Errorf("states of %s: %v\nthe contract has %v", name, got, words[name])
		}
	}
	for p := range commands {
		if o := signInOption[p]; o != "" && !strings.Contains(text, "`"+o+"`") {
			t.Errorf("%s: the contract has no option %s", p, o)
		}
	}
}

// saved reads a file of real outputs: "== name", "exit N", then lines "out| " and "err| ".
func saved(t *testing.T, tool string) map[string]fakecloud.Reply {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", tool+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]fakecloud.Reply{}
	for _, part := range strings.Split(string(raw), "\n== ")[1:] {
		var r fakecloud.Reply
		name, rest, _ := strings.Cut(part, "\n")
		for line := range strings.Lines(rest) {
			if code, ok := strings.CutPrefix(line, "exit "); ok {
				r.Exit, _ = strconv.Atoi(strings.TrimSpace(code))
			} else if text, ok := strings.CutPrefix(line, "out| "); ok {
				r.Stdout += text
			} else if text, ok := strings.CutPrefix(line, "err| "); ok {
				r.Stderr += text
			}
		}
		out[name] = r
	}
	return out
}

// What the real tools print gives the server's state, tag and addresses, or the class of the error and a message that
// starts with the tool's own words.
func TestRealOutputs(t *testing.T) {
	type want struct {
		class   contract.PowerClass
		message string // its start
	}
	servers := map[string]View{
		"aws":    {State: "running", Tag: "dev_01", Name: "i-0123456789abcdef0"}, // without a name: its id
		"gcloud": {State: "running", Tag: machine, Name: "build-box"},
		"az":     {State: "running", Tag: machine, Name: "build-box"},
		"hcloud": {State: "running", Tag: "dev_01", Name: "gpu-box"},
		"doctl":  {State: "running", Tag: "dev_01", Name: "gpu-box"},
	}
	addresses := map[string]string{
		"aws": "203.0.113.7/32", "gcloud": "10.0.0.2/32 203.0.113.7/32", "az": "203.0.113.7/32 10.0.0.4/32 10.0.0.5/32",
		"hcloud": "203.0.113.7/32", "doctl": "203.0.113.7/32 10.10.0.2/32",
	}
	for provider, errors := range map[string]map[string]want{
		"aws": {
			"no such server in the answer": {"not_found", ""},
			"no such server":               {"not_found", "An error occurred (InvalidInstanceID.NotFound) when calling the DescribeInstances operation"},
			"still stopping":               {"busy", "An error occurred (IncorrectInstanceState)"},
			"no room":                      {"no_capacity", "An error occurred (InsufficientInstanceCapacity)"},
			"stop protection":              {"protected", "An error occurred (OperationNotPermitted)"},
			"a wrong key":                  {"not_signed_in", "An error occurred (AuthFailure)"},
			"an old request":               {"not_signed_in", "An error occurred (RequestExpired)"},
			"not allowed":                  {"not_allowed", "An error occurred (UnauthorizedOperation)"},
			"no connection":                {"unreachable", "Could not connect to the endpoint URL"},
			"no such sign-in":              {"not_signed_in", "The config profile (nosuch) could not be found"},
			"no sign-in":                   {"not_signed_in", "Unable to locate credentials."},
			"a sign-in that ended":         {"not_signed_in", "Error loading SSO Token"},
		},
		"gcp": {
			"no such server":  {"not_found", "(gcloud.compute.instances.describe) Could not fetch resource: - The resource 'projects/"},
			"not allowed":     {"not_allowed", "(gcloud.compute.instances.describe) Could not fetch resource: - Required 'compute.instances.get'"},
			"a wrong token":   {"not_signed_in", "(gcloud.compute.instances.describe) Could not fetch resource: - Request had invalid"},
			"its own trouble": {"unreachable", "(gcloud.compute.instances.describe) Could not fetch resource: - The service is"},
			"no room":         {"no_capacity", "(gcloud.compute.instances.start) --- code: ZONE_RESOURCE_POOL_EXHAUSTED_WITH_DETAILS message: The zone"},
			"no GPU":          {"no_capacity", "(gcloud.compute.instances.start) --- code: ZONE_RESOURCE_POOL_EXHAUSTED message: A n1"},
			"a quota":         {"no_capacity", "(gcloud.compute.instances.start) - Quota 'NVIDIA_T4_GPUS' exceeded. Limit: 1.0"},
			"still busy":      {"busy", "(gcloud.compute.instances.start) HTTPError 400: The resource"},
			"a Local SSD":     {"would_erase", "(gcloud.compute.instances.stop) HTTPError 400: VM has a Local SSD"},
			"no sign-in":      {"not_signed_in", "(gcloud.compute.instances.start) You do not currently have an active account selected. Please run: $ gcloud auth login"},
			"no connection":   {"unreachable", "gcloud crashed (ConnectionError): HTTPSConnectionPool("},
		},
		"azure": {
			"not allowed":          {"not_allowed", "(AuthorizationFailed) The client 'x' with object id 'o' does not have authorization to perform"},
			"no such server":       {"not_found", "(ResourceNotFound) The Resource 'Microsoft.Compute/virtualMachines/build-box'"},
			"a sign-in that ended": {"not_signed_in", "(ExpiredAuthenticationToken) The access token expiry UTC time"},
			"its own trouble":      {"unreachable", "(InternalServerError) Encountered internal server error."},
			"still busy":           {"busy", "(OperationNotAllowed) Operation 'start' is not allowed on VM 'build-box' since another operation"},
			"a local system disk":  {"no_way", "(OperationNotAllowed) Operation 'deallocate' is not supported for VMs"},
			"a lock":               {"protected", "(ScopeLocked) The scope '/subscriptions/s' cannot perform write operation"},
			"a quota":              {"no_capacity", "(OperationNotAllowed) Operation could not be completed as it results in exceeding"},
			"no room":              {"no_capacity", "(AllocationFailed) Allocation failed."},
			"no sign-in":           {"not_signed_in", "Please run 'az login' to setup account."},
		},
		"hetzner": {
			"no such server":    {"not_found", "Server not found: 42"},
			"still busy":        {"busy", "server is locked (locked, corr-1)"},
			"no room":           {"no_capacity", "error during placement (resource_unavailable, corr-1)"},
			"not allowed":       {"not_allowed", "insufficient permissions (forbidden, corr-1)"},
			"a wrong token":     {"not_signed_in", "the token you are using is invalid"},
			"too many requests": {"unreachable", "limit of 3600 requests per hour reached"},
			"no connection":     {"unreachable", "Get \"http://127.0.0.1:25998/v1/servers/42\": dial tcp"},
			"no such sign-in":   {"not_signed_in", "no active context or token"},
		},
		"digitalocean": {
			"no such server": {"not_found", "GET http://127.0.0.1:25999/v2/droplets/42: 404 (request \"4d9d8375-3c56-4925-a3e7-eb137fed17e9\") The resource"},
			"still busy":     {"busy", "POST http://127.0.0.1:25999/v2/droplets/42/actions: 422 (request \"4d9d8375-3c56-4925-a3e7-eb137fed17e9\") Droplet already"},
			"not allowed":    {"not_allowed", "POST http://127.0.0.1:25999/v2/droplets/42/actions: 403 (request"},
			"a wrong token":  {"not_signed_in", "POST http://127.0.0.1:25999/v2/droplets/42/actions: 401 (request"},
			"no connection":  {"unreachable", "Post \"http://127.0.0.1:25998/v2/droplets/42/actions\": dial tcp"},
			"no sign-in":     {"not_signed_in", "Unable to initialize DigitalOcean API client: access token is required."},
		},
	} {
		p, r := plan(t, provider), New(Options{Redact: func(s string) string { return s }})
		row, _ := contract.PowerProviderOf(p.Provider)
		replies := saved(t, row.Tool)
		if len(replies) != len(errors)+1 {
			t.Fatalf("%s: saved %q", row.Tool, slices.Sorted(maps.Keys(replies)))
		}
		for name, reply := range replies {
			v, err := View{}, error(nil)
			if reply.Exit == 0 {
				v, err = parse(p, []byte(reply.Stdout))
			} else {
				err = r.refusal(p.Provider, reply.Stdout, reply.Stderr)
			}
			if name == "running" {
				var list []string
				for _, a := range v.Addresses {
					list = append(list, a.String())
				}
				w := servers[row.Tool]
				if err != nil || v.State != w.State || v.Tag != w.Tag || v.Name != w.Name || strings.Join(list, " ") != addresses[row.Tool] {
					t.Errorf("%s: %+v (%v), want %+v at %s", row.Tool, v, err, w, addresses[row.Tool])
				}
				continue
			}
			perr, _ := err.(contract.PowerError)
			w, known := errors[name]
			if !known || perr.Class != w.class || !strings.HasPrefix(perr.Message, w.message) || (w.message == "") != (perr.Message == "") {
				t.Errorf("%s, %s: %s %q\nwant %s %q", row.Tool, name, perr.Class, perr.Message, w.class, w.message)
			}
		}
	}
}

// What leaves this computer of a tool's words is one line, valid text and at most powerMessageMaxChars long.
func TestWords(t *testing.T) {
	r := New(Options{Redact: func(s string) string { return strings.ReplaceAll(s, "secret", "[redacted]") }})
	for stderr, want := range map[string]string{
		"[ERROR]: " + strings.Repeat("ä ", 400):                   strings.Repeat("ä ", contract.PowerMessageMaxChars/2),
		"[ERROR]: " + strings.Repeat("x", 296) + "secret":         strings.Repeat("x", 296) + "[red",
		"Traceback:\n  file\n\x1b[31mImportError: x\x07 \xff\n\n": "[31mImportError: x �",
		"ERROR: the first\nERROR: the secret  of\n\tthe last ":    "the [redacted] of the last",
		"": "",
	} {
		if err := r.refusal(contract.HostAWS, "output with a secret", stderr).(contract.PowerError); err.Message != want {
			t.Errorf("%q\ngives %q\nwant  %q", stderr, err.Message, want)
		}
	}
}
