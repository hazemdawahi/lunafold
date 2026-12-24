package agentstate

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"
)

// The forms that the detectors of state.md §14.3 know, as the makers write them.
var detectedForms = strings.Fields(`sk-ant-api03-{u93}AA sk-ant-oat01-{u93}AA oat01-{u60} sk-proj-{u156} sk-or-v1-{h64} sk_live_{b24}
	rk_live_{b99} ghp_{b36} gho_{l36} github_pat_{b22}_{b59} glpat-{b20} ya29.{u100} xoxb-{d12}-{d12}-{b24} dop_v1_{h64}
	lfd_{u43} lfa_{u43} fm2_{B600}= AKIA{A16} ASIA{A16} AIza{u35} sk-{b48} GOCSPX-{u28} npm_{b36} pypi-AgEIcHlwaS5vcmc{u60}
	hf_{l34} SG.{u22}.{u43} eyJ{u33}.eyJ{u60}.{u43}`)

func TestKeyShapeFindsAndHidesKeys(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for range 8 {
		for _, form := range detectedForms {
			for _, place := range append(keyPlaces, "import hf_hub_download, npm_package_version # %s") {
				key := makeKey(r, form)
				if strings.HasPrefix(form, "ya29") || strings.HasPrefix(form, "SG") {
					key = strings.TrimRight(key, "-_") + "a1"
				}
				line := fmt.Sprintf(place, key)
				if !HasKeyShape(line) {
					t.Fatalf("no key in %q", line)
				}
				if out := HideKeys(line); strings.Contains(out, key[4:]) || !strings.Contains(out, "...") ||
					strings.Count(out, "\n") != strings.Count(line, "\n") {
					t.Fatalf("%q became %q", line, out)
				}
			}
		}
	}
}

// Keys without a known beginning, by their name or their place.
func TestKeyShapeFindsWhatStandsBesideASecretName(t *testing.T) {
	r := rand.New(rand.NewSource(5))
	for _, form := range []string{"redis://:{b20}@cache/0", "postgres://app:9f/{b18}@db/x", "aws_secret_access_key = {b40}", "password: \"{b14}\"",
		"AccountKey={b86}==;EndpointSuffix=x", "Authorization: Bearer {b32}", "sk_test_{b24}", "whsec_{b32}", "xai-{b80}", "gsk_{b52}"} {
		line := makeKey(r, form)
		if out := HideKeys(line); !HasKeyShape(line) || !strings.Contains(out, "...") || len(out) > len(form) {
			t.Errorf("%q became %q", line, out)
		}
	}
}

func TestKeyShapeLeavesOrdinaryTextAlone(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	lines := []string{
		"from huggingface_hub import hf_hub_download", "npm_package_version", "sk-chase-dot", "pypi-attestations==0.0.1", "",
		`"integrity": "sha512-` + makeKey(r, "{B86}") + `==",`, "sha256-" + makeKey(r, "{B43}") + "=", "h1:" + makeKey(r, "{B43}") + "=",
		"commit " + makeKey(r, "{h40}"), makeKey(r, "{h64}"), makeKey(r, "{h8}-{h4}-{h4}-{h4}-{h12}"), "task-2024-01-01-long-name-of-a-job",
		"https://example.com/a:b@c", "http://localhost:8080/x", "sk-ant-api03", "npm_config_registry_of_the_team", "é%s\x00\xff",
	}
	for _, line := range lines {
		if HasKeyShape(line) {
			t.Errorf("a key in %q", line)
		}
		if out := HideKeys(line); out != line {
			t.Errorf("%q became %q", line, out)
		}
	}
}

func TestHideKeysOverSeveralLines(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	body := makeKey(r, "{B64}\n{B64}\n{B20}==")
	begin, end := "-----BEGIN RSA PRIVATE KEY-----", "-----END RSA PRIVATE KEY-----"
	ant := makeKey(r, "sk-ant-api03-{b93}AA")
	for _, c := range []struct{ name, in, want string }{
		{"whole", "a\n  " + begin + "\n" + body + "\n" + end + "\nb", "a\n  ...\n...\n...\n...\n-...\nb"},
		{"no end", "a\n" + begin + "\n" + body, "a\n...\n...\n...\n..."},
		{"no beginning", body + "\n" + end + "\nb " + ant, "...\n...\n...\n-...\nb ..."},
		{"an end alone behind a key", ant + "\n" + body + "\n" + end + "\nb", "...\n...\n...\n...\n-...\nb"},
		{"in one line of JSON", `{"k":"x\n` + begin + `\n` + strings.ReplaceAll(body, "\n", `\n`) + `\n` + end + `\n"}`, `{"k":"x\n...\n"}`},
		{"an address", "u = postgres://me:pw@db/x\nb", "u = postgres://...@db/x\nb"},
		{"two in a line", ant + "," + ant, "...,..."},
		{"once more, where nothing tells it", ant + "\nx " + ant[10:] + "\nkey: " + ant, "...\nx " + ant[10:] + "\nkey: ..."},
	} {
		if got := HideKeys(c.in); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// A key is found wherever it stands in a long text.
func TestHideKeysInALongText(t *testing.T) {
	r := rand.New(rand.NewSource(4))
	for _, form := range []string{"sk-ant-api03-{b93}AA", "eyJ{u33}.eyJ{u900}.{u43}", "AKIA{A16}", "://me:{b30}@"} {
		key := makeKey(r, form)
		for at := 7192; at <= 8202; at += 41 {
			out := HideKeys(strings.Repeat("x y.", at/4+1)[:at] + " " + key + " end")
			if len(out) > at+20 || !strings.HasSuffix(out, " end") {
				t.Fatalf("%s at %d stayed: %q", form, at, out[at-10:])
			}
		}
	}
}

// The text of a change has a line for each line of the file.
func TestHideKeysKeepsTheLines(t *testing.T) {
	pieces := []string{"-----BEGIN PRIVATE KEY-----", "-----END PRIVATE KEY-----", "-----BEGIN PGP PRIVATE KEY BLOCK-----", "\n", "\n", "\n", "\n-", "\n+", "\r\n", " ",
		"sk-ant-api03-A1b2C3d4E5f6G7h8I9j0", "password", "PASSWORD=", "token: ", "api_key", "Authorization: Bearer ", "Cookie: a=", "AKIAIOSFODNN7EXAMPLE",
		"aws_secret_access_key = ", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "{", "}", "\"", ":", ",", "redis://:pw12345678@h", "://u:p", "@", "echo ", " | sudo -S",
		"|", "---|---", "--token ", "A1b2C3d4E5f6G7h8I9j0", "\\n", "\t", "'", "=", "-"}
	r := rand.New(rand.NewSource(6))
	for range 3000 {
		var b strings.Builder
		for range r.Intn(50) {
			b.WriteString(pieces[r.Intn(len(pieces))])
		}
		if out := HideKeys(b.String()); strings.Count(out, "\n") != strings.Count(b.String(), "\n") {
			t.Fatalf("%q became %q", b.String(), out)
		}
	}
}

// A line of a packed script, as long as one file's text can be, with a beginning at every word.
func TestHideKeysOfALongLine(t *testing.T) {
	for _, word := range []string{"sk-a ", "://sk-a ", "eyJa.", "-----END A PRIVATE KEY", "npm_", "\\n"} {
		start := time.Now()
		HideKeys(strings.Repeat(word, 131072/len(word)))
		took := time.Since(start)
		t.Logf("%q: %v", word, took)
		if took > 2*time.Minute {
			t.Errorf("%q took %v", word, took)
		}
	}
}
