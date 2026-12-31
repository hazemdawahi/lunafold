package values

import (
	"strings"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/signing/signtest"
)

// A computer that is about to be removed signs a copy with a number that no clock reaches (values.md §12.2). It counts while
// that computer is on the list, and is 0 after that: the next copy of another computer is taken, and an older one than that is not.
const noClock = contract.StampClockMaxMs + 1

func TestANumberThatNoClockReachesOnAServer(t *testing.T) {
	s, shop := newStage(t), placeOf("shop", ".env")
	with := func(key string) string { return strings.Replace(stageFile, "s3cret-1", key, 1) }
	copied := func(by int, version int64, key string) *contract.Signed {
		return s.sealed(by, gpu, shop, version, strings.Replace(stageText, "s3cret-1", key, 1))
	}
	s.hands(copied(air, noClock, "s3cret-2"), "shop")
	s.is("a copy of a computer of the list", with("s3cret-2"))
	next := copied(mac, 10, "s3cret-3")
	s.hands(next, "shop")
	s.is("a lower number while that computer is on the list", with("s3cret-2"))
	s.Change(mac, s.without(air))
	s.hands(next, "shop")
	s.is("the same copy once it is off", with("s3cret-3"))
	s.hands(copied(mac, 9, "s3cret-old"), "shop")
	s.is("an older one behind it", with("s3cret-3"))
}

func TestANumberThatNoClockReachesOnAComputer(t *testing.T) {
	shop, with := placeOf("shop", ".env"), func(key string) string { return strings.Replace(stageText, "s3cret-1", key, 1) }
	// took is a computer that has the copy with that number, from mac, which goes. A third computer goes on.
	took := func(t *testing.T) (v *victim, next, old *contract.Signed) {
		v = newVictim(t)
		third, line := v.Machine(contract.KindComputer)
		second, err := v.M[mac].Newest()
		if err != nil {
			t.Fatal(err)
		}
		added := v.Change(mac, func(l *contract.MachineList) { l.Machines = append(l.Machines, line) })
		if err := third.Begin(signtest.Workspace, v.first, second, added); err != nil {
			t.Fatal(err)
		}
		by := len(v.M) - 1
		next, old = v.sealed(by, air, shop, 10, with("s3cret-3")), v.sealed(by, air, shop, 9, with("s3cret-old"))
		high := v.text(air, shop, noClock, with("s3cret-2"))
		high.Edited = 6 // before the next one's: only the number is a lie
		v.gives(v.signed(v.M[mac], high))
		v.takes()
		v.holds("a copy of a computer of the list", with("s3cret-2"))
		return v, next, old
	}
	goes := func(v *victim) {
		v.Change(air, v.without(mac))
		v.start() // it stands on the disk
	}
	t.Run("takes", func(t *testing.T) {
		v, next, old := took(t)
		v.gives(next)
		v.takes()
		v.holds("a lower number while that computer is on the list", with("s3cret-2"))
		goes(v)
		v.gives(next)
		v.takes()
		v.holds("the same copy once it is off", with("s3cret-3"))
		v.gives(old)
		v.takes()
		v.holds("an older one behind it", with("s3cret-3"))
	})
	t.Run("sends", func(t *testing.T) {
		v, _, _ := took(t)
		goes(v)
		from := time.Now().Truncate(time.Millisecond)
		v.hub.mine, v.hub.copy = contract.MyValuesResponse{}, nil
		v.edits(stageFile)
		v.sends()
		if len(v.hub.puts) == 0 {
			t.Error("the edit went nowhere")
		}
		for _, p := range v.hub.puts {
			for _, c := range p.Copies {
				if n := textOf(c.Signed).Version; n < from.UnixMilli() || n > time.Now().UnixMilli()+100 {
					t.Errorf("it sends version %d, not one of its clock", n)
				}
			}
		}
	})
}
