"""run-elsewhere.test.ts with the lines that say how much time was left."""
s = open("e2e/test/run-elsewhere.test.ts").read()
def put(old, new):
    global s
    assert s.count(old) == 1, old
    s = s.replace(old, new)
put('      expect(ends("frozen"), "it still runs when the hub gives the first computer up").toEqual([]);\n',
    '      const at = (tag: string) => { const d = join(t.parts().root, PROJECT, "results"); return readdirSync(d).filter((n) => n.startsWith(`${tag}-`)).map((n) => lines(join(d, n)).length); };\n'
    '      console.info(`[margin] the hub calls it offline at line ${at("frozen")} of ${COUNT}`);\n'
    '      expect(ends("frozen"), "it still runs when the hub gives the first computer up").toEqual([]);\n')
put('      await follows(b, id, "frozen", COUNT);\n', '      await follows(b, id, "frozen", COUNT);\n      console.info(`[margin] the other one followed it until line ${at("frozen")} of ${COUNT}`);\n')
put('    expect(ends("twin"), "both ran when their name was tried: else count longer").toEqual([]);\n',
    '    { const d = join(t.parts().root, PROJECT, "results"); console.info(`[margin] the twins were at line ${readdirSync(d).filter((n) => n.startsWith("twin-")).map((n) => lines(join(d, n)).length)} of ${COUNT} when their name was tried`); }\n'
    '    expect(ends("twin"), "both ran when their name was tried: else count longer").toEqual([]);\n')
open("e2e/test/margin.test.ts", "w").write(s)
