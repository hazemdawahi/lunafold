package fakes

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The stand-in for the router's record keeper does what examples/data-moves/DataStories.json says, and so does the router
// itself (router/test/). The stories of the guard are the router's alone: this one has none.
func TestDataHubTellsTheStories(t *testing.T) {
	var all contract.DataStories
	for _, name := range []string{"DataStories.json", "DataStories.index.json"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "contracts", "examples", "data-moves", name))
		if err != nil {
			t.Fatal(err)
		}
		var some contract.DataStories
		if err := json.Unmarshal(b, &some); err != nil {
			t.Fatal(err)
		}
		all.Stories = append(all.Stories, some.Stories...)
	}
	if len(all.Stories) < 42 {
		t.Fatalf("%d stories", len(all.Stories))
	}
	for _, story := range all.Stories {
		t.Run(story.Name, func(t *testing.T) {
			h, want := NewDataHub(nil), map[string]contract.DataStoryRecord{}
			var marked, entries []string
			for i, s := range story.Steps {
				if s.Placed != "" {
					set, _ := h.Get("s", s.Placed)
					h.Holds(s.By, set)
				} else if p := s.Index + s.Back; p != "" {
					h.commit(s.By, kindOf(s.By), "s", p, dataEntry{*s.Entry, s.Is == ""})
					if s.Is == "" { // the router asks whether a file is marked, and nothing else
						entries = append(entries, p)
					}
				} else if got := sayStep(h, s); got != answerOf(*s.Answer) {
					t.Fatalf("step %d, %s %s %s: the answer is %+v, want %+v", i, s.By, s.Op, s.Path, got, answerOf(*s.Answer))
				}
				if s.Marked != nil {
					marked = s.Marked
				}
				for _, p := range entries {
					if got := h.Marked("s", p); got != slices.Contains(marked, p) {
						t.Fatalf("step %d: the entry of %s says data: %v", i, p, got)
					}
				}
				maps.Copy(want, s.Records)
				if got := len(h.All("s")); got != len(want) {
					t.Fatalf("step %d: %d records, want %d", i, got, len(want))
				}
				for p, r := range want {
					set, _ := h.Get("s", p)
					if got, want := asJSON(t, recordOf(set, h.Holders("s", p))), asJSON(t, r); got != want {
						t.Fatalf("step %d, %s:\n got %s\nwant %s", i, p, got, want)
					}
				}
			}
		})
	}
}

type storyAnswer struct {
	path    string
	version int64
	says    string
}

func answerOf(a contract.DataStoryAnswer) storyAnswer {
	return storyAnswer{a.Path, valueOr(a.Version, 0), a.Says}
}

func sayStep(h *DataHub, s contract.DataStoryStep) storyAnswer {
	c := contract.DataChange{SpaceID: "s", Op: s.Op, Path: s.Path, From: s.From, Kind: s.Kind, Base: *s.Base, ManifestID: s.Manifest}
	if c.Kind == "" {
		c.Kind = contract.DataFileSet
	}
	if c.Op == contract.DataPut || c.Op == contract.DataMove {
		size, files := int64(10), valueOr(s.Files, 1)
		c.Size, c.Files = &size, &files
	}
	if s.ConflictOf != "" {
		c.ConflictOf = &contract.ConflictOf{Path: s.ConflictOf, DeviceName: s.By, At: 1}
	}
	if s.Entry != nil {
		c.Entry = &contract.DataEntryRef{Version: *s.Entry, Same: s.Same}
	}
	set, err := h.Say(s.By, kindOf(s.By), c)
	says := string(contract.CodeOf(err))
	var e *contract.Error
	if errors.As(err, &e) && e.Details["older"] == true {
		says = "older"
	}
	return storyAnswer{set.Path, set.Version, says}
}

func kindOf(name string) contract.DeviceKind {
	if name == "mac" || name == "air" {
		return contract.DeviceLaptop
	}
	return contract.DeviceMachine
}

func recordOf(set contract.DataSet, held map[string]int64) contract.DataStoryRecord {
	r := contract.DataStoryRecord{Version: set.Version, Origin: set.Origin, Home: set.Home, GoneIn: set.GoneIn, Held: held}
	if set.ConflictOf != nil {
		r.ConflictOf = set.ConflictOf.Path
	}
	if set.DeletedAt != nil {
		r.Deleted, r.Entry = true, set.Entry
		return r
	}
	r.Manifest = set.ManifestID
	if set.Files != 1 {
		r.Files = &set.Files
	}
	return r
}

func valueOr(p *int64, or int64) int64 {
	if p == nil {
		return or
	}
	return *p
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
