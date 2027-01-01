package values

import (
	"testing"
	"time"
)

func TestDaylinesTheSameTextOnBoth(t *testing.T) {
	o := newHome(t)
	pro, air := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air")
	pro.settled(t, "shop/.env", "KEY=s3cret-one\n")
	rounds(t, 1, pro, air)
	pro.clock.Advance(time.Hour)
	pro.edit(t, "shop/.env", "KEY=s3cret-b\n")
	pro.clock.Advance(time.Minute)
	air.edit(t, "shop/.env", "KEY=s3cret-b\n")
	pro.clock.Advance(time.Minute)
	rounds(t, 2, pro, air)
	pro.says(t, "both were edited to the same text", "")
	air.says(t, "both were edited to the same text, the later one", "")
	t.Logf("the hub has %+v", o.file("shop", ".env"))
	t.Logf("pro has seen %+v came %+v", pro.readSeen(), pro.cameHere())
}

func TestDaylinesAfterTheCopy(t *testing.T) {
	o := newHome(t)
	pro, air := o.add(t, "dev_pro", "MacBook-Pro"), o.add(t, "dev_air", "MacBook-Air")
	pro.settled(t, "shop/.env", "KEY=s3cret-one\n")
	rounds(t, 1, pro, air)
	pro.clock.Advance(time.Hour)
	air.edit(t, "shop/.env", "KEY=s3cret-b\n")
	pro.clock.Advance(time.Minute)
	rounds(t, 2, pro, air)
	pro.says(t, "before the copy", "")
	pro.edit(t, "shop/.env", "KEY=s3cret-b\n")
	pro.clock.Advance(time.Minute)
	rounds(t, 3, pro, air)
	pro.says(t, "after the copy, who copied", "")
	air.says(t, "after the copy, the other one", "")
	t.Logf("the hub has %+v", o.file("shop", ".env"))
	t.Logf("air has seen %+v came %+v", air.readSeen(), air.cameHere())
}
