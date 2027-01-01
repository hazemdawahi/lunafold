# each repair taken out alone: its tests have to be red
import subprocess,sys,json
M=[
("E the list of the code with the same number","sync/signed_in.go"," n != e.listN || dropped {"," n != e.listN {","TestTheListOfTheCodeTakesThePlace"),
("A it saw nothing later","sync/signedrules.go","c.Until, c.Saw, c.K.Saw = until, min(c.Saw, until), min(c.K.Saw, until)","c.Until = until","TestAFinderWritesOver|TestSignedRulesTable"),
("C1 a copy first","sync/signedrules.go","			next.Keep = true // a lost","			next.Keep = false // a lost","TestAFinderEmptiesTheFolder|TestSignedRulesTable"),
("9 sign first","sync/signed_lost.go","e.laptop() && len(contract.LostSince(lists[:came+1], me, read)) > 0","came < -5","TestALostComputerAndWhat|TestALostComputerAndNames|ThatBreaksEarly"),
("B2 the newest list of the code","sync/signed_lost.go","l.By == contract.ByRecovery && l.N <= e.keeps.tip.N","l.N <= e.keeps.tip.N","TestAListThatIsThrownAway"),
("D1 had","signing/book.go"," && chain[cut].N > k.Had {"," {","TestNoListTakesThePlace"),
("R1 the version","sync/apply.go","					seq = it.entry.Version","					_ = it.entry.Version","TestALostComputerAndARepositoryOn"),
("R2 the line goes","sync/signed_in.go","last.now || again)","last.now)","StandsForIt"),
("the writer of what is only stood for","sync/signed_git.go","lost && by.ID == e.book.Me()","lost && by.ID == \"\"","InTheMiddleOfARebase|GivesItsRepositoryBack"),
("the order of R3 and R4","sync/apply.go","slices.SortStableFunc(jobs, func(a, b *dlJob) int { return again(a) - again(b) })","","TestGitABranchThatWasPacked|TestGitAWorktreeWhoseBranch"),
]
for name,f,a,b,run in M:
    p="internal/"+f; s=open(p).read()
    if s.count(a)!=1: print("MUT",name,": NOT FOUND",s.count(a)); continue
    open(p,"w").write(s.replace(a,b))
    r=subprocess.run(["go","test","-count=1","-timeout","5m","-run",run,"./internal/"+f.split("/")[0]],capture_output=True,text=True)
    open(p,"w").write(s)
    red=[l.strip() for l in r.stdout.splitlines() if l.startswith("--- FAIL")]
    print("MUT",name,": ","RED" if r.returncode else "STILL GREEN",red[:4], "" if red or not r.returncode else (r.stdout+r.stderr)[-400:])
