package agentstate

import (
	"runtime"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// state.md §15.2: after file:// a path is percent-encoded, on both sides.
func TestTokenizeFileAddresses(t *testing.T) {
	profile := func(home, tmp, space string) *Tokenizer {
		tok, err := MacTokenizer(contract.PathProfile{Home: home, ClaudeConfigDir: home + "/.claude", TmpRoot: tmp,
			Spaces: map[string]string{"spc_a": space}})
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	mac := profile("/Users/sam", "/private/tmp/claude-501", "/Users/sam/Größe 100% (neu)")
	other := profile("/home/luna", "/tmp/claude-1000", "/work/my app")
	for _, c := range []struct{ in, token, there string }{
		{"file:///Users/sam/Gr%C3%B6%C3%9Fe%20100%25%20(neu)/a%20b", "file://@@LF_SPACE:spc_a@@/a%20b", "file:///work/my%20app/a%20b"},
		{"file:///Users/sam/Gr%C3%B6%C3%9Fe%20100%25%20(neu)", "file://@@LF_SPACE:spc_a@@", "file:///work/my%20app"},
		{"/Users/sam/Größe 100% (neu)/a", "@@LF_SPACE:spc_a@@/a", "/work/my app/a"},
		// not written as an address: only the home folder, which looks the same either way, is replaced
		{"file:///Users/sam/Größe 100% (neu)/a", "file://@@LF_HOME@@/Größe 100% (neu)/a", "file:///home/luna/Größe 100% (neu)/a"},
		{"file:///Users/sam/.claude", "file://@@LF_CLAUDE_CONFIG@@", "file:///home/luna/.claude"},
		{"file://host/Users/sam", "file://host/Users/sam", "file://host/Users/sam"},
	} {
		got := mac.TokenizeString(c.in)
		if got != c.token {
			t.Errorf("TokenizeString(%q) = %q, want %q", c.in, got, c.token)
		}
		if back := mac.DetokenizeString(got); back != c.in {
			t.Errorf("round trip of %q = %q", c.in, back)
		}
		if there := other.DetokenizeString(got); there != c.there {
			t.Errorf("on the other device %q is %q, want %q", c.in, there, c.there)
		}
		if again := other.TokenizeString(c.there); again != got {
			t.Errorf("back from the other device %q = %q, want %q", c.there, again, got)
		}
	}
}

// A backslash is a letter of a name on a Mac, and no separator in an address.
func TestURLPath(t *testing.T) {
	if got := urlPath(`/a b/ü/"#%<>?\` + "`{}~"); got != "/a%20b/%C3%BC/%22%23%25%3C%3E%3F%5C%60%7B%7D~" {
		t.Error(got)
	}
}

// A disk can have a folder's name in the other Unicode form than the settings: it is the same folder.
func TestFolderNamesInBothUnicodeForms(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("NTFS keeps a name as it was written")
	}
	const composed, split = "/Users/sam/Gr\u00f6\u00dfe", "/Users/sam/Gro\u0308\u00dfe"
	for _, root := range []string{composed, split} {
		tok, err := NewTokenizer(contract.PathProfile{Home: "/Users/sam", Spaces: map[string]string{"spc_app": root}})
		if err != nil {
			t.Fatal(err)
		}
		for _, cwd := range []string{composed + "/a", split + "/a"} {
			if id, rel, ok := LinkedOf(map[string]string{"spc_app": root}, cwd); !ok || id != "spc_app" || rel != "a" {
				t.Fatalf("%q in %q: %q %q %v", cwd, root, id, rel, ok)
			}
			logical := tok.TokenizeString("cd " + cwd)
			if want := "cd " + contract.PathTokenSpace("spc_app") + "/a"; logical != want {
				t.Fatalf("%q became %q", cwd, logical)
			}
			if got := tok.DetokenizeString(logical); got != "cd "+root+"/a" {
				t.Fatalf("back as %q", got)
			}
		}
	}
}
