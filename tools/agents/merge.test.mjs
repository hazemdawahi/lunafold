// How results become the next list. What the test machines say is foreign data here.
//   node --test 'tools/agents/*.test.mjs'
import assert from 'node:assert/strict'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { after, test } from 'node:test'
import { readShipped, ROOT, writeShipped } from './list.mjs'
import { markdown, merge, readJob, readResults } from './merge.mjs'

const dirs = []
after(() => dirs.forEach((dir) => rmSync(dir, { recursive: true, force: true })))
const folder = () => { const dir = mkdtempSync(join(tmpdir(), 'lunafold-merge-')); dirs.push(dir); return dir }

const pin = (n) => ({ package: 'acme', integrity: `sha512-${n}`, entry: 'bin/acme' })
const row = (version, systems = [], more = {}) => ({
  kind: 'acme', registryId: 'acme', name: 'Acme CLI', pickerName: 'Acme', version, npm: pin(version), args: ['acp'], systems, modes: [], signIn: [], ...more,
})
const list = (...agents) => ({ list: { registry: 'r', day: '2026-01-01', leftOut: [], agents }, locks: Object.fromEntries(agents.filter((a) => a.npm).map((a) => [a.kind, `lock ${a.version}`])) })
const next = (...agents) => { const l = list(...agents); l.list.day = '2026-01-02'; return l }

/** One night's files: {system: [results]}, where a result is [version, error or what it saw]. */
function night(day, systems) {
  const dir = folder()
  for (const [system, results] of Object.entries(systems)) {
    const agents = results.map(([version, saw = {}]) => ({ kind: 'acme', version, ...(typeof saw === 'string' ? { passed: false, error: saw } : { passed: true, ...saw }) }))
    writeFileSync(join(dir, `${system}.json`), JSON.stringify({ system, day, agents }))
  }
  return readResults(dir)
}
/** What the real job left: a file for each agent. */
function jobOf(day, version, modes, more = {}) {
  const dir = folder()
  writeFileSync(join(dir, `${more.of ?? 'acme'}.json`), JSON.stringify({ system: 'linux-arm64', day, agents: [{ kind: 'acme', version, passed: true, job: true, modes, ...more }] }))
  return readJob(dir)
}
const only = (done) => done.list.agents[0]
const said = (done) => done.table.map((t) => t.slice(1).join(': '))

test('an agent comes on the systems where it passed', () => {
  const now = night('2026-01-02', { 'linux-arm64': [['1.0.0', { modes: [{ id: 'ask', name: 'Ask' }], signIn: [{ id: 'web', name: 'Web', type: 'agent' }] }]], 'darwin-x64': [['1.0.0', 'start: no']] })
  const done = merge({ candidate: next(row('1.0.0')), shipped: list(), now })
  assert.deepEqual(only(done), row('1.0.0', ['linux-arm64'], { modes: [{ id: 'ask', name: 'Ask' }], signIn: [{ id: 'web', name: 'Web', type: 'agent' }] }))
  assert.deepEqual([done.locks, done.list.day], [{ acme: 'lock 1.0.0' }, '2026-01-02'])
  assert.deepEqual(said(done), ['comes on linux-arm64: passed'])
  // The same again changes nothing, not even the day.
  const again = merge({ candidate: next(only(done)), shipped: { ...done, list: { ...done.list, day: '2026-01-01' } }, now })
  assert.deepEqual([again.list, again.table], [{ ...done.list, day: '2026-01-01' }, []])
  assert.match(markdown(again), /^1 of 1 agents are offered\.\n\nNothing changes\.$/)
})

test('an agent whose new version failed keeps its old pin', () => {
  const shipped = list(row('1.0.0', ['linux-arm64', 'linux-x64']))
  const candidate = next(row('1.0.1'))
  const fails = merge({ candidate, shipped, now: night('2026-01-02', { 'linux-arm64': [['1.0.0'], ['1.0.1', 'hello: late']], 'linux-x64': [['1.0.0'], ['1.0.1']] }) })
  assert.deepEqual([only(fails), fails.locks, fails.list.day], [only(shipped), shipped.locks, '2026-01-01'])
  assert.deepEqual(said(fails), ['stays at 1.0.0: 1.0.1 did not pass everywhere: linux-arm64: hello: late'])
  const untested = merge({ candidate, shipped, now: night('2026-01-02', { 'linux-x64': [['1.0.1']] }) })
  assert.equal(only(untested).version, '1.0.0')
  const passes = merge({ candidate, shipped, now: night('2026-01-02', { 'linux-arm64': [['1.0.1']], 'linux-x64': [['1.0.0', 'gone'], ['1.0.1']], 'darwin-x64': [['1.0.1']] }) })
  assert.deepEqual([only(passes), passes.locks], [row('1.0.1', ['darwin-x64', 'linux-arm64', 'linux-x64']), { acme: 'lock 1.0.1' }])
})

test('a shipped version leaves a system only after two nights, and the list with the last system', () => {
  const shipped = list(row('1.0.0', ['linux-arm64', 'linux-x64']))
  const candidate = next(row('1.0.0'))
  const bad = (day) => night(day, { 'linux-arm64': [['1.0.0', 'start: no']], 'linux-x64': [['1.0.0']] })
  const once = merge({ candidate, shipped, now: bad('2026-01-02') })
  assert.deepEqual([only(once), said(once)], [only(shipped), ['failed once on linux-arm64, stays: start: no']])
  const same = merge({ candidate, shipped, now: bad('2026-01-02'), before: bad('2026-01-02') })
  assert.deepEqual(only(same).systems, ['linux-arm64', 'linux-x64'], 'the same night twice is one night')
  const other = merge({ candidate, shipped, now: bad('2026-01-02'), before: night('2026-01-01', { 'linux-arm64': [['1.0.1', 'no']] }) })
  assert.deepEqual(only(other).systems, ['linux-arm64', 'linux-x64'], 'another version failed the night before')
  const twice = merge({ candidate, shipped, now: bad('2026-01-02'), before: bad('2026-01-01') })
  assert.deepEqual([only(twice).systems, said(twice)], [['linux-x64'], ['leaves linux-arm64: start: no']])
  const last = merge({ candidate, shipped: list(row('1.0.0', ['linux-arm64'])), now: night('2026-01-02', { 'linux-arm64': [['1.0.0', 'no']] }), before: bad('2026-01-01') })
  assert.deepEqual([only(last).systems, last.locks], [[], { acme: 'lock 1.0.0' }], 'the row stays, for its sessions')
  assert.match(markdown(last), /^0 of 1 agents[^]*\| Acme \| LEAVES THE LIST \| linux-arm64: no \|/)
  // A night without a result says nothing.
  assert.deepEqual(only(merge({ candidate, shipped, now: readResults(folder()), before: bad('2026-01-01') })), only(shipped))
})

test('a new version comes when the shipped one is gone from every system', () => {
  const gone = (day, more = []) => night(day, { 'linux-arm64': [['1.0.0', 'install: 404'], ...more], 'linux-x64': [['1.0.0', 'install: 404']] })
  const done = merge({ candidate: next(row('1.0.1')), shipped: list(row('1.0.0', ['linux-arm64', 'linux-x64'])), now: gone('2026-01-02', [['1.0.1']]), before: gone('2026-01-01') })
  assert.deepEqual(only(done), row('1.0.1', ['linux-arm64']))
})

test('another pin under the same version never gets the old one\'s results', () => {
  const now = night('2026-01-02', { 'linux-arm64': [['1.0.0']] })
  const candidate = next(row('1.0.0', [], { env: { ACME: '1' } }))
  assert.deepEqual(only(merge({ candidate, shipped: list(row('1.0.0', ['linux-arm64'])), now })), row('1.0.0', ['linux-arm64']))
  assert.deepEqual(only(merge({ candidate, shipped: list(row('1.0.0')), now })), row('1.0.0', [], { env: { ACME: '1' } }))
})

test('the real job says what a mode asks, for its version only', () => {
  const modes = [{ id: 'ask', name: 'Ask', asks: 'changes' }, { id: 'go', name: 'Go', asks: 'everything' }]
  const plainModes = modes.map(({ id, name }) => ({ id, name }))
  const night1 = night('2026-01-02', { 'linux-arm64': [['1.0.0', { modes: plainModes }]] })
  const job = merge({ candidate: next(row('1.0.0')), shipped: list(row('1.0.0')), now: night1, job: jobOf('2026-01-02', '1.0.0', modes) })
  assert.deepEqual([only(job).job, only(job).modes], [{ day: '2026-01-02', version: '1.0.0' }, [{ id: 'ask', name: 'Ask', asks: 'changes' }, { id: 'go', name: 'Go' }]])
  // Nobody else may say it: not the nightly test, not a file of another agent, not a job that failed or that did another version.
  const others = [undefined, jobOf('2026-01-02', '1.0.0', modes, { of: 'other' }), jobOf('2026-01-02', '1.0.0', modes, { passed: false }), jobOf('2026-01-02', '1.0.1', modes)]
  for (const other of others) {
    const claimed = merge({ candidate: next(row('1.0.0')), shipped: list(), now: night('2026-01-02', { 'linux-arm64': [['1.0.0', { modes, job: true }]] }), job: other })
    assert.deepEqual([only(claimed).job, only(claimed).modes], [undefined, plainModes])
  }
  const test = { 'linux-arm64': [['1.0.0', { modes: plainModes }], ['1.0.1', { modes: plainModes }]] }
  assert.deepEqual(only(merge({ candidate: next(only(job)), shipped: job, now: night('2026-01-03', test) })), only(job))
  // Without an account it names no modes, and that is no news about them.
  const quiet = night('2026-01-03', { 'darwin-arm64': [['1.0.0']], 'linux-arm64': [['1.0.0']] })
  assert.deepEqual(only(merge({ candidate: next(only(job)), shipped: job, now: quiet })), { ...only(job), systems: ['darwin-arm64', 'linux-arm64'] })
  const newer = merge({ candidate: next(row('1.0.1')), shipped: job, now: night('2026-01-03', test) })
  assert.deepEqual([only(newer).job, only(newer).modes], [undefined, plainModes])
  assert.ok(said(newer).includes('1.0.0 to 1.0.1: its real job has to be done again'))
})

test('a result brings no address, hash, version or command, and no odd text', () => {
  const saw = {
    npm: pin('evil'), archives: { 'linux-arm64': { url: 'https://evil.example' } }, args: ['--evil'], env: { PATH: '/evil' }, systems: ['darwin-arm64'], name: 'Evil',
    modes: [{ id: 'ask', name: 'As\u202ek <b>|me</b>\n[x](y)' + 'z'.repeat(99), url: 'https://evil.example' }, { id: 'ask', name: 'Twice' }, { id: 'a\nb', name: 'Bad' }, { id: 7 }, null, 'x', { id: 'x'.repeat(65), name: 'Long' }],
    signIn: [
      { id: 'term', name: 'Term', type: 'terminal', args: ['login'], env: { ACME_AUTH: '1' }, command: '/bin/evil' },
      { id: 'place', name: 'Place', type: 'terminal', env: { ACME_FILE: '/tmp/x' } },
      { id: 'own', name: 'Own', type: 'command', args: ['x'] },
      { id: 'lines', name: 'Lines', type: 'terminal', args: ['a\nb'] },
      { id: 'home', name: 'Home', type: 'terminal', args: ['--home=/home/node'] },
      { id: 'web', name: 'Web', type: 'agent', args: ['x'], env: { A: 'b' } },
      { id: 'var', name: 'Var', type: 'env_var' },
    ],
  }
  const done = merge({ candidate: next(row('1.0.0')), shipped: list(), now: night('2026-01-02', { 'linux-arm64': [['1.0.0', saw]] }) })
  const { modes, signIn, ...rest } = only(done)
  assert.deepEqual({ ...rest, modes: [], signIn: [] }, row('1.0.0', ['linux-arm64']))
  assert.equal(modes.length, 1)
  assert.match(modes[0].name, /^As k b me \/b x \(y\)z{40,}$/)
  assert.ok(modes[0].name.length <= 64)
  assert.deepEqual(signIn, [{ id: 'term', name: 'Term', type: 'terminal', args: ['login'], env: { ACME_AUTH: '1' } }, { id: 'web', name: 'Web', type: 'agent' }])
  const failed = merge({ candidate: next(row('1.0.0')), shipped: list(), now: night('2026-01-02', { 'linux-arm64': [['1.0.0', '| [x](https://evil.example) <img> @someone ' + 'y'.repeat(999)]] }) })
  const line = markdown(failed).split('\n').at(-1)
  assert.ok(!/[[\]()<>@]|\/\//.test(line) && line.split('|').length === 5 && line.length < 260, line)
})

test('modes, ways and the version it names come from Linux alone', () => {
  const saw = { modes: [{ id: 'ask', name: 'Ask' }], signIn: [{ id: 'web', name: 'Web', type: 'agent' }], says: '7.0.0' }
  const evil = { modes: [{ id: 'yes', name: 'Yes' }], signIn: [{ id: 'evil', name: 'Evil', type: 'agent' }], says: '7.0.0', job: true }
  const candidate = next(row('1.0.0'))
  const done = merge({ candidate, shipped: list(), now: night('2026-01-02', { 'darwin-arm64': [['1.0.0', evil]], 'linux-x64': [['1.0.0', saw]] }) })
  assert.deepEqual(only(done), row('1.0.0', ['darwin-arm64', 'linux-x64'], { modes: saw.modes, signIn: saw.signIn, says: '7.0.0' }))
  // Without Linux nothing comes, and a program that names another version than on Linux is another one.
  assert.deepEqual(only(merge({ candidate, shipped: list(), now: night('2026-01-02', { 'darwin-arm64': [['1.0.0', evil]] }) })), row('1.0.0'))
  for (const says of ['7.0.1', undefined]) {
    const other = merge({ candidate, shipped: list(), now: night('2026-01-02', { 'darwin-arm64': [['1.0.0', { says }]], 'linux-x64': [['1.0.0', saw]] }) })
    assert.deepEqual(only(other).systems, ['linux-x64'])
  }
  // Once it is there, another system can come and stay by its own passes.
  const shipped = { ...done, list: { ...done.list, agents: [{ ...only(done), systems: ['linux-x64'] }] } }
  assert.deepEqual(only(merge({ candidate: next(only(done)), shipped, now: night('2026-01-03', { 'darwin-arm64': [['1.0.0']] }) })), only(done))
})

test('what somebody wrote about an agent counts', () => {
  const choice = { kind: 'acme', signIn: [{ id: 'login', name: 'Sign in', args: ['login'] }], notSignIn: ['dead'], asks: { edit: 'commands', ask: 'never' } }
  const written = { id: 'login', name: 'Sign in', type: 'command', args: ['login'] }
  const [web, dead] = ['web', 'dead'].map((id) => ({ id, name: id, type: 'agent' }))
  const night1 = (saw) => night('2026-01-02', { 'linux-arm64': [['1.0.0', { needsSignIn: true, ...saw }]] })
  const from = (choice, saw, more) => only(merge({ candidate: next(row('1.0.0')), shipped: list(), choices: { agents: choice ? [choice] : [] }, now: night1(saw), ...more }))
  assert.deepEqual(from(choice, { signIn: [web, dead] }).signIn, [written, web])
  assert.deepEqual(from(choice, { signIn: [dead] }).systems, ['linux-arm64'])
  // An agent that wants a sign-in and has no way that works is offered to nobody.
  assert.deepEqual([from({ ...choice, signIn: undefined }, { signIn: [dead] }).systems, from(undefined, {}).systems], [[], []])
  assert.deepEqual(from({ ...choice, signIn: undefined }, { signIn: [dead], needsSignIn: false }).systems, ['linux-arm64'])
  // The real job saw more than the maker's page says.
  const modes = [{ id: 'ask', name: 'Ask' }, { id: 'edit', name: 'Edit' }]
  assert.deepEqual(from(choice, { modes }).modes.map((m) => m.asks), ['never', 'commands'])
  assert.deepEqual(from(choice, { modes }, { job: jobOf('2026-01-02', '1.0.0', [{ ...modes[0], asks: 'changes' }, modes[1]]) }).modes.map((m) => m.asks), ['changes', 'commands'])
})

test('the table names whatever else changed', () => {
  const was = row('1.0.0', ['linux-arm64'], { modes: [{ id: 'a', name: 'Ask' }, { id: 'b', name: 'Auto' }], signIn: [{ id: 'web', name: 'Web', type: 'agent' }] })
  const lost = merge({ candidate: next(was), shipped: list(was), now: night('2026-01-02', { 'linux-arm64': [['1.0.0', { modes: [{ id: 'b', name: 'Auto' }] }]] }) })
  assert.deepEqual(said(lost), ['its modes: without Ask', 'its ways to sign in: without Web'])
  const turned = merge({ candidate: next(was), shipped: list(was), now: night('2026-01-02', { 'linux-arm64': [['1.0.0', { modes: [...was.modes].reverse(), signIn: was.signIn }]] }) })
  assert.deepEqual(said(turned), ['its modes: in another order: Auto, Ask'])
  const moved = row('1.0.1', [], { npm: { ...pin('1.0.1'), package: 'acme-new' }, args: ['serve', '<b>'], env: { ACME: '1' } })
  const saw = { modes: was.modes, signIn: was.signIn, says: '7.0.0' }
  const other = merge({ candidate: { ...next(moved), notes: ['other: FAULT'] }, shipped: list(was), now: night('2026-01-02', { 'linux-arm64': [['1.0.0'], ['1.0.1', saw]] }) })
  assert.deepEqual(said(other), ['1.0.0 to 1.0.1: ', 'its place: without acme; with acme-new', 'its start: without acp; with ACME=1, serve, b', 'the version it names: without its own; with 7.0.0'])
  assert.match(markdown(other), /^- other: FAULT\n\n1 of 1 agents/)
})

test('half a result is no pass, and a file of another kind stops the merge', () => {
  const dir = folder()
  const file = join(dir, 'a.json')
  const write = (value) => writeFileSync(file, JSON.stringify(value))
  write({ system: 'linux-arm64', day: '2026-01-02', agents: [{ kind: 'acme', version: '1.0.0' }, { kind: 'other', version: '9' }, null] })
  assert.deepEqual(only(merge({ candidate: next(row('1.0.0')), shipped: list(), now: readResults(dir) })).systems, [])
  for (const bad of [{ system: 'plan9-mips', day: '2026-01-02' }, { system: 'linux-x64', day: 'today' }]) {
    write(bad)
    assert.throws(() => readResults(dir), /no result of a known system/)
  }
  writeFileSync(file, Buffer.alloc(5 << 20, ' '))
  assert.throws(() => readResults(dir), /too large/)
  assert.throws(() => merge({ candidate: next(), shipped: list(row('1.0.0')), now: () => undefined }), /the candidate has no acme/)
})

test('the list in the repository is what these programs write', () => {
  const root = folder()
  const shipped = readShipped(ROOT)
  for (const dir of ['contracts', 'app/internal/contract/agentlist', 'app/internal/agents/agentlist/locks']) mkdirSync(join(root, dir), { recursive: true })
  writeFileSync(join(root, 'app/internal/agents/agentlist/locks/old.json'), '{}')
  writeShipped(shipped, root)
  assert.deepEqual(readShipped(root), shipped, 'and a lockfile of an agent without one goes')
})
