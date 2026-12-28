package statustext

import (
	"slices"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

func TestKeepWords(t *testing.T) {
	kept := contract.KeepAnswer{State: contract.KeepKept}
	no := func(r contract.KeepReason, device string) contract.KeepAnswer {
		return contract.KeepAnswer{State: contract.KeepRefused, Reason: r, DeviceName: device}
	}
	for _, c := range []struct{ got, want string }{
		{KeepHere, "Keep on this computer only"},
		{SyncAgain, "Sync again"},
		{HubSilent, "Your hub does not answer. Try again."},
		{SameName, "Your workspace has a project of this name too."},
		{StaysHere, "This project stays on this computer only."},
		{StaysOn("MacBook Air"), "This project stays on MacBook Air only."},
		{Kept("personal", kept), "personal stays on this computer only."},
		{Kept("ml-training", contract.KeepAnswer{State: contract.KeepKept, HubCopy: true, Others: true}),
			"ml-training is on this computer only now. The copies on your other machines stay there and stop syncing. Your hub still has the old copy."},
		{Kept("ml-training", contract.KeepAnswer{State: contract.KeepKept, HubCopy: true}),
			"ml-training is on this computer only now. Your hub still has the old copy."},
		{Kept("ml-training", contract.KeepAnswer{State: contract.KeepStopping}), "Nothing of ml-training goes up any more. The rest follows by itself."},
		{Kept("ml-training", contract.KeepAnswer{State: contract.KeepStopping, Reason: contract.KeepReasonReview}), "A change in ml-training waits for your yes. Answer it first."},
		{PartOf("src", "api"), "src belongs to the repository api, so it cannot stay on this computer alone."},
		{SyncsAgain("infra"), "infra syncs again."},
		{MoreProjects(45), "45 more: lunafold projects"},
		{Kept("ml-training", no(contract.KeepReasonSession, "gpu-box")), "A session is working in ml-training on gpu-box. Stop it first."},
		{Kept("ml-training", no(contract.KeepReasonCommand, "gpu-box")), "A command is running in ml-training on gpu-box. Wait for it or stop it first."},
		{Kept("ml-training", no(contract.KeepReasonResults, "gpu-box")), "Results from gpu-box are still on their way to ml-training. Try again when they are here."},
		{Kept("ml-training", no(contract.KeepReasonReview, "")), "A change in ml-training waits for your yes. Answer it first."},
		{AskAgain("personal", ""), "personal goes to your hub and to all your computers. Sync again?"},
		{AskAgain("ml-training", "MacBook Air"), "ml-training goes to your hub and to all your computers but MacBook Air. Sync again?"},
		{NoProject("persnal", "~/dev"), "There is no project persnal in ~/dev."},
		{ManyProjects("site", []string{"shop/site", "blog/site"}), "2 projects are called site. Name one by its path: shop/site, blog/site."},
		{Place(contract.LocalProject{Place: contract.PlaceAll}), "All computers"},
		{Place(contract.LocalProject{Place: contract.PlaceAll, Servers: []string{"gpu-box"}}), "All computers + gpu-box"},
		{Place(contract.LocalProject{Place: contract.PlaceAll, Servers: []string{"a", "b"}}), "All computers + a + b"},
		{Place(contract.LocalProject{Place: contract.PlaceAll, Servers: []string{"a", "b", "c"}}), "All computers + 3 servers"},
		{Place(contract.LocalProject{Place: contract.PlaceHere}), "This computer only"},
		{Place(contract.LocalProject{Place: contract.PlaceElsewhere, DeviceName: "MacBook Air"}), "Only on MacBook Air"},
		{Place(contract.LocalProject{Place: contract.PlaceComing}), "On its way"},
		{Place(contract.LocalProject{Place: contract.PlaceHere, Stopping: true}), ""}, // the note alone says it
		{Place(contract.LocalProject{Place: contract.PlaceHere, SameName: true, Missing: true}), ""},
		{Place(contract.LocalProject{Place: contract.PlaceHere, SameName: true}), "This computer only"},
	} {
		if c.got != c.want {
			t.Errorf("got  %q\nwant %q", c.got, c.want)
		}
	}
	notes := PlaceNotes(contract.LocalProject{Name: "a", Stopping: true, Reason: contract.KeepReasonReview, HubCopy: true, SameName: true})
	if want := []string{"A change in a waits for your yes. Answer it first.", HubCopy, SameName}; !slices.Equal(notes, want) {
		t.Errorf("notes = %q", notes)
	}
	if notes = PlaceNotes(contract.LocalProject{Name: "a", Stopping: true}); !slices.Equal(notes, []string{"Nothing of a goes up any more. The rest follows by itself."}) {
		t.Errorf("notes = %q", notes)
	}
}
