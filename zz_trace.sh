#!/bin/bash
# zz_trace.sh: prints into giveListed, only in the checkout of the far machine
f=app/internal/sync/gitnames.go
sed -i 's|^	now, was := listGitIndex(j.data), &gitIndex{}|	println("ZZ listed", e.deviceID(), j.it.path, "top", top, ok)\n&|' $f
sed -i 's|^	st, holds, err := g.here(p, append(\[\]gitItem{it}, had...)...)|&\n	println("ZZ give", e.deviceID(), p, it.id, holds, err != nil, len(had))|' $f
grep -n "ZZ" $f
