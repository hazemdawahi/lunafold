"""Has the engine say what it decides at each path of a database, for one run."""
D="app/internal/sync/"
def ed(f,*rs):
    s=open(D+f).read()
    for a,b in rs:
        assert s.count(a)==1,(f,s.count(a),a)
        s=s.replace(a,b)
    open(D+f,"w").write(s)
ed("signed_in.go",
("	\"context\"\n","	\"context\"\n	\"fmt\"\n"),
("	plan := e.signed.plan(h, checks, last.now)\n","""	plan := e.signed.plan(h, checks, last.now)
	if _, part := dbOf(p); part <= dbWal || strings.HasSuffix(p, ".txt") {
		say := ""
		for _, c := range checks {
			say += fmt.Sprintf(" [stamp %d on %d by %s gone %v why %q]", c.K.Stamp, func() int64 { if c.Signed == nil { return -1 }; return c.Signed.Before }(), c.K.By, c.Entry == nil, c.Why)
		}
		for _, s := range plan.Steps {
			say += fmt.Sprintf(" do %d keep %v", s.Do, s.Keep)
		}
		e.log.Warn("XX use", "p", p, "is", h.Is, "k", k.Stamp, "gone", k.Gone, "rec", e.recs[p].observed(), "items", say, "send", plan.Send, "wait", plan.Wait, "now", last.now)
	}
"""),
("	e.againAt[p] = now\n","	e.againAt[p] = now\n	e.log.Warn(\"XX sendAgain\", \"p\", p)\n"),
("func (e *engine) halfWaits(db, why string) {\n","func (e *engine) halfWaits(db, why string) {\n	e.log.Warn(\"XX halfWaits\", \"db\", db, \"why\", why[:40])\n"))
ed("signed_out.go",
("	plan := e.signed.plan(h, items, true)\n","	plan := e.signed.plan(h, items, true)\n	e.log.Warn(\"XX 409\", \"p\", c.path, \"op\", c.op, \"k\", before.Stamp, \"there\", k.Stamp, \"steps\", fmt.Sprint(len(plan.Steps)), \"send\", plan.Send, \"again\", c.again)\n"),
("func (e *engine) takeStamp(p string, k known) {\n","func (e *engine) takeStamp(p string, k known) {\n	e.log.Warn(\"XX takeStamp\", \"p\", p, \"k\", k.Stamp)\n"))
ed("sqlite_land.go",
("	\"context\"\n","	\"context\"\n	\"fmt\"\n"),
("	if files, s.ready = e.whose(s); !s.ready {\n","	files, s.ready = e.whose(s)\n	e.log.Warn(\"XX whose\", \"db\", s.db, \"same\", s.same, \"sameW\", s.sameW, \"copies\", fmt.Sprint(s.copies), \"stays\", s.stays, \"ready\", s.ready, \"both\", s.both(), \"wal\", s.wal != nil, \"w\", s.w != nil)\n	if !s.ready {\n"),
("	cp = e.copyName(db, e.deviceName())\n","	cp = e.copyName(db, e.deviceName())\n	e.log.Warn(\"XX copySet\", \"db\", db, \"cp\", cp)\n"))
ed("upload.go",("		e.noteSending(batch)\n","		e.noteSending(batch)\n		for _, c := range req.Changes {\n			if c.Signed != nil {\n				e.log.Warn(\"XX signed\", \"p\", c.Path, \"op\", c.Op, \"stamp\", c.Signed.Stamp, \"on\", c.Signed.Before)\n			}\n		}\n"))
ed("sqlite.go",("func (e *engine) wholeSet(db string, s *dbChange) (out []change) {\n","func (e *engine) wholeSet(db string, s *dbChange) (out []change) {\n	defer func() { e.log.Warn(\"XX wholeSet\", \"db\", db, \"out\", len(out), \"theirs\", e.theirsWaits(db)) }()\n"))

f="app/internal/sync/storm_test.go"
s=open(f).read()
for a in ('w.trace = append(w.trace, d.name+" "+fmt.Sprintf(f, a...))','w.trace = append(w.trace, "the router "+what)'):
    assert s.count(a)==1
    s=s.replace(a,a+'\n\tfmt.Fprintln(os.Stderr, "XX STORY", w.trace[len(w.trace)-1])')
open(f,"w").write(s)
