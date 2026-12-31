package engine

import (
	"reflect"
	"testing"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

type homeSyncer struct {
	*fakes.Syncer
	home []contract.HomeFiles
}

func (s homeSyncer) AtHome(_, folder string) []contract.HomeFiles {
	if folder != "" {
		return nil
	}
	return append([]contract.HomeFiles(nil), s.home...)
}

// The status names what never leaves this computer, but not what the owner left out himself, and not what has a warning already.
func TestTheStatusNamesWhatStaysHere(t *testing.T) {
	entry := func(why contract.HomeWhy) contract.HomeFiles {
		return contract.HomeFiles{Why: why, Count: 1, Files: []string{"shop/" + string(why)}}
	}
	for _, c := range []struct{ home, want []contract.HomeFiles }{
		{[]contract.HomeFiles{entry(contract.HomePrivate), entry(contract.HomeLink), entry(contract.HomeElsewhere), entry(contract.HomeLeft), entry(contract.HomeServer), entry(contract.HomeIgnored)},
			[]contract.HomeFiles{entry(contract.HomePrivate), entry(contract.HomeLink), entry(contract.HomeLeft), entry(contract.HomeServer)}},
		{nil, nil},
	} {
		h := newHarness(t, func(d *Deps) { d.Syncer = homeSyncer{d.Syncer.(*fakes.Syncer), c.home} })
		if st := h.e.SpaceStatus(); len(st) != 1 || len(st[0].Stays) != len(c.want) || len(c.want) > 0 && !reflect.DeepEqual(st[0].Stays, c.want) {
			t.Errorf("%+v, want %+v", st, c.want)
		}
	}
}
