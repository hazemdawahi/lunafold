package node

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func realTokenizer(p contract.PathProfile, secrets ...string) (contract.Tokenizer, error) {
	return agentstate.NewTokenizer(p, secrets...)
}

// folderTokenizer is a PC's tokenizer: it knows the folders of the sessions.
type folderTokenizer struct {
	contract.Tokenizer
	folders []string
}

func (t *folderTokenizer) AddFolder(cwd string) { t.folders = append(t.folders, cwd) }

// A session's folder is given on once, and a new table has every folder before the first text meets it.
func TestTheFoldersOfSessionsStayKnown(t *testing.T) {
	var built []*folderTokenizer
	tok, err := newTokenizer(func(p contract.PathProfile, secrets ...string) (contract.Tokenizer, error) {
		real, err := realTokenizer(p, secrets...)
		built = append(built, &folderTokenizer{Tokenizer: real})
		return built[len(built)-1], err
	}, contract.PathProfile{Home: here("/home/luna")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"/a", "/b", "/a"} {
		tok.AddFolder(f)
	}
	if err := tok.SetSecrets([]string{"s3cret-value-1"}); err != nil {
		t.Fatal(err)
	}
	tok.AddFolder("/b")
	tok.AddFolder("/c")
	if len(built) != 2 || !slices.Equal(built[0].folders, []string{"/a", "/b"}) || !slices.Equal(built[1].folders, []string{"/a", "/b", "/c"}) {
		t.Errorf("%d tables, with %+v", len(built), built)
	}
}

// values.md §6.7: the list grows while transcripts go up. Each upload has one list from its first line to its last, no line
// is torn, and a value that was in the list once stays there, also with another path profile.
func TestTheSecretsChangeDuringAnUpload(t *testing.T) {
	tok, err := newTokenizer(realTokenizer, contract.PathProfile{Home: here("/home/luna")}, []string{"device-token-1"})
	if err != nil {
		t.Fatal(err)
	}
	const lines, value = 2000, "s3cret-value-1"
	var in strings.Builder
	for i := range lines {
		fmt.Fprintf(&in, `{"n":%d,"text":"device-token-1 and %s in /home/luna/dev"}`+"\n", i, value)
	}
	var uploads sync.WaitGroup
	for range 4 {
		uploads.Go(func() {
			for range 10 {
				out, err := tok.TokenizeFile("sessions/s/transcript.jsonl", []byte(in.String()))
				if err != nil {
					t.Error(err)
				}
				if n := bytes.Count(out, []byte(value)); n != 0 && n != lines {
					t.Errorf("%d of %d lines still have the value", n, lines)
				}
				if bytes.Contains(out, []byte("device-token-1")) || bytes.Count(out, []byte("\n")) != lines || bytes.Count(out, []byte(`{"n":`)) != lines {
					t.Error("a line is torn, or the device's own token went out")
				}
			}
		})
	}
	for i := range 50 {
		if err := tok.SetSecrets([]string{value, fmt.Sprintf("another-value-%d", i)}); err != nil {
			t.Fatal(err)
		}
		if err := tok.SetProfile(contract.PathProfile{Home: here("/home/luna"), TmpRoot: here("/tmp/luna")}); err != nil {
			t.Fatal(err)
		}
	}
	uploads.Wait()
	if err := tok.SetSecrets(nil); err != nil { // every value was taken back
		t.Fatal(err)
	}
	if got := tok.RedactOwnSecrets("device-token-1 " + value + " another-value-0"); strings.Contains(got, "token-1") || strings.Contains(got, "value") {
		t.Errorf("a value that was given once goes out: %s", got)
	}
	if n := tok.OpenSecret("the key is s3cret-va"); n != len("s3cret-va") {
		t.Errorf("%d bytes could be the beginning of a value", n)
	}
}
