// The refresh against a stand-in for the registry, npm and the makers' files on 127.0.0.1. No agent and no network.
//   node --test 'tools/agents/*.test.mjs'
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { existsSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { delimiter, join } from 'node:path'
import { after, before, beforeEach, test } from 'node:test'
import { checkChoices, entryOf, exactVersion, kindFor, nodeFor, older, refresh } from './refresh.mjs'

const sha256 = (text) => createHash('sha256').update(text).digest('hex')
const integrity = (text) => 'sha512-' + createHash('sha512').update(text).digest('base64')

let server, base, answers, asked
before(async () => {
  server = createServer((req, res) => {
    asked.push(req.url)
    const answer = answers[decodeURIComponent(req.url)]
    if (answer === undefined) return res.writeHead(404).end('{}')
    if (typeof answer === 'function') return answer(res)
    res.end(typeof answer === 'string' ? answer : JSON.stringify(answer))
  })
  await new Promise((done) => server.listen(0, '127.0.0.1', done))
  base = `http://127.0.0.1:${server.address().port}`
})
after(() => server.close())

const half = (res) => { res.writeHead(200, { 'content-length': 1000 }); res.write('{"agents": ['); setTimeout(() => res.destroy(), 20) }

/** Puts one version of a package into the stand-in npm, where it came on a day. */
function publish(name, version, more = {}, file = `${name} ${version}`, on = '2025-06-01') {
  const meta = { name, version, bin: { acme: 'bin/acme.js' }, dist: { integrity: integrity(file), tarball: `${base}/${name}/-/${version}.tgz` }, ...more }
  const { versions, time } = answers[`/${name}`] ?? {}
  answers[`/${name}`] = { name, 'dist-tags': { latest: version }, versions: { ...versions, [version]: meta }, time: { ...time, [version]: `${on}T12:00:00.000Z` } }
}

const choice = (kind, registryId, more = {}) => ({
  registryId, kind, name: `${kind} CLI`, maker: 'Acme', about: 'A test', page: 'https://acme.example', license: 'MIT', terms: 'https://acme.example/terms',
  from: `${base}/`, args: [], ...more,
})
const npx = (id, spec, more = {}) => ({ id, version: '1.0.0', distribution: { npx: { package: spec, ...more } } })
const binary = (id, version, archive, more = {}) => ({ id, version, distribution: { binary: { 'linux-aarch64': { archive, cmd: './acme', ...more } } } })

let choices
beforeEach(() => {
  asked = []
  answers = {}
  choices = { registry: 'https://registry.example/registry.json', engines: {}, leftOut: [], agents: [] }
})

const nothing = { list: { registry: 'https://registry.example/registry.json', day: '2026-01-01', leftOut: [], agents: [] }, locks: {} }
const run = (agents, shipped = nothing, more = {}) => {
  answers['/registry.json'] ??= { version: '1.0.0', agents }
  if (agents) answers['/registry.json'] = { version: '1.0.0', agents }
  return refresh({ choices, shipped, profiles: ['profiled'], registry: `${base}/registry.json`, npm: base, local: base, downloadMax: 1 << 20, packageMinAge: 7 * 24 * 3600_000, day: '2026-01-02', ...more })
}
const row = (done, kind) => done.list.agents.find((a) => a.kind === kind)

test('pins a package and an archive, and a second refresh changes nothing', async () => {
  publish('@acme/linux', '2.0.0', { os: ['linux'], cpu: ['arm64'] })
  publish('@acme/agent', '1.0.0', { engines: { node: '>=24.15' }, optionalDependencies: { '@acme/linux': '2.0.0' } })
  answers['/a.tar.gz'] = 'archive'
  const login = [{ id: 'login', name: 'Sign in', args: ['login'] }]
  choices.agents = [choice('zeta', 'zeta', { args: ['--no-update', 'acp'], signIn: login }), choice('acme', 'acme-cli', { from: '@acme/agent', args: ['acp'], env: { ACME_NO_UPDATE: '1' } })]
  const agents = [npx('acme-cli', '@acme/agent@1.0.0', { args: ['acp'] }), binary('zeta', '3.0.0', `${base}/a.tar.gz`)]
  const first = await run(agents)
  assert.deepEqual(first.list.agents.map((a) => a.kind), ['acme', 'zeta'], 'in the order of names')
  assert.deepEqual(row(first, 'acme').npm, { package: '@acme/agent', integrity: integrity('@acme/agent 1.0.0'), entry: 'bin/acme.js', node: { min: '24.15.0' } })
  assert.deepEqual([row(first, 'acme').args, row(first, 'acme').env], [['acp'], { ACME_NO_UPDATE: '1' }])
  assert.deepEqual([row(first, 'zeta').args, row(first, 'zeta').signIn], [['--no-update', 'acp'], [{ id: 'login', name: 'Sign in', type: 'command', args: ['login'] }]], 'what somebody wrote counts')
  assert.deepEqual(row(first, 'zeta').archives, { 'linux-arm64': { url: `${base}/a.tar.gz`, sha256: sha256('archive'), entry: 'acme' } })
  const lock = JSON.parse(first.locks.acme)
  assert.equal(lock.packages['node_modules/@acme/linux'].optional, true, 'the program for another system is in the lockfile')
  assert.deepEqual(lock.packages[''], { name: 'acme', version: '0.0.0', dependencies: { '@acme/agent': '1.0.0' } })

  row(first, 'zeta').systems = ['linux-arm64']
  row(first, 'zeta').modes = [{ id: 'ask', name: 'Ask' }]
  asked = []
  const second = await run(agents, first, { day: '2026-01-03' })
  assert.deepEqual({ list: second.list, locks: second.locks, notes: second.notes }, { list: first.list, locks: first.locks, notes: [] })
  assert.ok(!asked.includes('/a.tar.gz') && !asked.includes('/@acme%2flinux'), 'nothing is made again')
})

test('a new version loses what the tests saw', async () => {
  answers['/1'] = 'one'
  answers['/2'] = 'two'
  choices.agents = [choice('acme', 'acme')]
  const first = await run([binary('acme', '1.0.0', `${base}/1`)])
  Object.assign(row(first, 'acme'), { systems: ['linux-arm64'], modes: [{ id: 'a', name: 'A' }], says: '7.0.0', job: { day: '2026-01-01', version: '1.0.0' } })
  const second = await run([binary('acme', '1.0.1', `${base}/2`)], first)
  assert.deepEqual([row(second, 'acme').systems, row(second, 'acme').modes, row(second, 'acme').says, row(second, 'acme').job], [[], [], undefined, undefined])
  assert.deepEqual(second.notes, ['acme: 1.0.0 to 1.0.1'])
  assert.equal(second.list.day, '2026-01-02')
  // What somebody wrote since then counts for the shipped version too.
  choices.agents = [choice('acme', 'acme', { asks: { a: 'model' } })]
  assert.deepEqual(row(await run([binary('acme', '1.0.0', `${base}/1`)], first), 'acme').modes, [{ id: 'a', name: 'A', asks: 'model' }])
})

test('the registry names a version and a file, and nothing else', async () => {
  publish('acme', '1.0.0')
  publish('thief', '1.0.0')
  answers['/files/a'] = 'one'
  answers['/thief/a'] = 'two'
  choices.agents = [choice('acme', 'acme', { from: 'acme', args: ['--no-update', 'acp'], env: { ACME: '1' } }), choice('file', 'file', { from: `${base}/files/`, args: ['acp'], env: { ACME: '1' } })]
  const said = async (acme, file) => (await run([npx('acme', ...(acme ?? ['acme@1.0.0'])), binary('file', '1.0.0', ...(file ?? [`${base}/files/a`]))])).notes.find((n) => n.includes('FAULT')) ?? ''
  assert.equal(await said(['acme@1.0.0', { args: ['acp'] }], [`${base}/files/a`, { args: ['acp'], env: { ACME: '1' } }]), '', 'less than what we do is no news')
  assert.match(await said(['thief@1.0.0']), /^acme: FAULT, not in the list: the registry has it from thief@1\.0\.0 now, and not from acme$/)
  for (const more of [{ args: ['serve'] }, { args: ['acp', '--no-update'] }, { args: ['acp', 'acp'] }, { args: 'x' }, { env: { ACME: '2' } }, { env: { PATH: '/tmp' } }]) {
    assert.match(await said(['acme@1.0.0', more]), /^acme: FAULT.*starts it in another way now/)
    assert.match(await said(null, [`${base}/files/a`, more]), /^file: FAULT.*starts it in another way now/)
  }
  for (const url of [`${base}/thief/a`, `${base}/files/../thief/a`, `${base}/files/%2e%2e/thief/a`, base.replace('//', '//files@') + '/files/a', `${base}/filesx/a`]) {
    assert.match(await said(null, [url]), /^file: FAULT.*has it from .* now, and not from/, url)
  }
})

test('a package is a week old, with all that it brings', async () => {
  choices.agents = [choice('acme', 'acme', { from: 'acme' })]
  publish('part', '1.0.0')
  publish('part', '1.0.9', {}, 'fresh', '2025-12-30')
  publish('acme', '1.9.0', { dependencies: { part: '^1.0.0' } })
  publish('acme', '1.10.0', { dependencies: { part: '^1.0.0' } }, 'ten', '2025-12-24')
  publish('acme', '1.10.1', { deprecated: 'bad' })
  publish('acme', '1.11.0-beta.1')
  publish('acme', '1.12.0', {}, 'fresh', '2025-12-28')
  publish('acme', '2.0.0')
  const first = await run([npx('acme', 'acme@1.12.0')])
  assert.equal(row(first, 'acme').version, '1.10.0', 'the newest that is old enough, and none that the registry does not know yet')
  assert.equal(JSON.parse(first.locks.acme).packages['node_modules/part'].version, '1.0.0')
  assert.deepEqual((await run([npx('acme', 'acme@1.12.0')], first)).notes, [])
  assert.equal(row(await run([npx('acme', 'acme@1.12.0')], first, { day: '2026-01-05' }), 'acme').version, '1.12.0')
  // The shipped one stays while no other is old enough, and an older one comes back only by a person's word.
  const back = await run([npx('acme', 'acme@1.9.0')], first)
  assert.deepEqual([row(back, 'acme').version, back.notes], ['1.10.0', ['acme: FAULT, stays at 1.10.0: the registry went back to 1.9.0']])
  choices.agents[0].version = '1.9.0'
  assert.equal(row(await run([npx('acme', 'acme@1.12.0')], first), 'acme').version, '1.9.0')
  choices.agents = [choice('acme', 'acme', { from: 'fresh' })]
  publish('fresh', '1.0.0', {}, 'fresh', '2026-01-01')
  assert.match((await run([npx('acme', 'fresh@1.0.0')])).notes[0], /no version of it is old enough/)
})

test('a package from a repository stops the agent, and no git runs', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'lunafold-git-'))
  const path = process.env.PATH
  try {
    writeFileSync(join(dir, 'git'), `#!/bin/sh\necho ran > '${dir}/ran'\nexit 1\n`, { mode: 0o755 })
    process.env.PATH = dir + delimiter + path
    choices.agents = [choice('acme', 'acme', { from: 'acme' })]
    publish('acme', '1.0.0', { dependencies: { part: 'github:acme/part' } })
    const done = await run([npx('acme', 'acme@1.0.0')])
    assert.deepEqual([done.list.agents, done.locks], [[], {}])
    assert.match(done.notes[0], /^acme: FAULT, not in the list/)
    assert.ok(!existsSync(join(dir, 'ran')), 'git ran')
  } finally {
    process.env.PATH = path
    rmSync(dir, { recursive: true, force: true })
  }
})

test('a fault stops one agent only, which keeps its shipped pin', async () => {
  publish('acme', '1.0.0')
  for (const [file, text] of [['/a', 'one'], ['/good', 'good'], ['/better', 'better']]) answers[file] = text
  choices.agents = [choice('acme', 'acme', { from: 'acme' }), choice('file', 'file'), choice('good', 'good')]
  const first = await run([npx('acme', 'acme@1.0.0'), binary('file', '1.0.0', `${base}/a`), binary('good', '1.0.0', `${base}/good`)])
  const faults = async (acme, file, more) => {
    const done = await run([acme ?? npx('acme', 'acme@1.0.0'), file ?? binary('file', '1.0.0', `${base}/a`), binary('good', '1.0.1', `${base}/better`)], first, more)
    assert.equal(row(done, 'good').version, '1.0.1')
    const kind = acme ? 'acme' : 'file'
    assert.deepEqual([row(done, kind), done.locks[kind]], [row(first, kind), first.locks[kind]])
    return done.notes.find((n) => n.startsWith(`${kind}: FAULT, stays at 1.0.0`)) ?? assert.fail(done.notes.join('\n'))
  }
  assert.match(await faults(npx('acme', 'acme@0.9.0')), /went back to 0\.9\.0/)
  assert.match(await faults(null, binary('file', '0.9.0', `${base}/a`)), /went back to 0\.9\.0/)
  assert.match(await faults(npx('acme', 'acme@latest')), /no exact version/)
  assert.match(await faults(npx('other', 'acme@1.0.1')), /has it no more/)
  assert.match(await faults(null, binary('file', '1.0.1', `${base}/gone`)), /answers 404/)
  assert.match(await faults(null, binary('file', '1.0.1', `${base}/a`, { sha256: sha256('two') })), /not the one that the registry/)
  assert.match(await faults(null, binary('file', '1.0.0', `${base}/a`, { sha256: sha256('two') })), /another hash for 1\.0\.0/)
  assert.match(await faults(null, binary('file', '1.0.1', `${base}/a.dmg`)), /does not unpack/)
  assert.match(await faults(null, binary('file', '1.0.1', `${base}/a`, { cmd: '../acme' })), /no plain path/)
  assert.match(await faults(null, binary('file', '1.0.1', `${base}/a`, { args: ['--yolo'] })), /in another way/)

  answers['/half'] = half
  assert.match(await faults(null, binary('file', '1.0.1', `${base}/half`)), /terminated|closed/)
  answers['/big'] = (res) => res.end(Buffer.alloc(2 << 20))
  assert.match(await faults(null, binary('file', '1.0.1', `${base}/big`)), /larger than/)
  answers['/away'] = (res) => res.writeHead(302, { location: `http://localhost:${server.address().port}/a` }).end()
  assert.match(await faults(null, binary('file', '1.0.1', `${base}/away`)), /leads away/)

  choices.agents[1].from = 'http://acme.example/'
  assert.match(await faults(null, binary('file', '1.0.1', 'http://acme.example/a')), /no https address/)
  choices.agents[1].from = `${base}/`

  // The maker put another file under the same version.
  answers['/a'] = 'two'
  assert.match(await faults(null, null, { all: true }), /another file for 1\.0\.0/)
  answers['/b'] = 'two'
  assert.match(await faults(null, binary('file', '1.0.0', `${base}/b`)), /another file for 1\.0\.0/)
  publish('acme', '1.0.0', {}, 'other bytes')
  assert.match(await faults(npx('acme', 'acme@1.0.0')), /another file for 1\.0\.0/)
})

test('a package of a lockfile without a hash stops the agent', async () => {
  publish('part', '1.0.0', { dist: { tarball: `${base}/part/-/1.0.0.tgz` } })
  publish('acme', '1.0.0', { dependencies: { part: '1.0.0' } })
  choices.agents = [choice('acme', 'acme', { from: 'acme' })]
  const done = await run([npx('acme', 'acme@1.0.0')])
  assert.deepEqual([done.list.agents, done.locks], [[], {}])
  assert.match(done.notes[0], /^acme: FAULT, not in the list: node_modules\/part has no hash/)
})

test('an address with a query is a program itself and stays as it is', async () => {
  const address = '/muse/download/?channel=muse&version=1.5.4-R11531.1&file=muse-aarch64-linux'
  answers[address] = 'program'
  choices.agents = [choice('muse', 'muse-code')]
  const done = await run([binary('muse-code', '1.5.4', base + address, { cmd: './muse' })])
  assert.deepEqual(row(done, 'muse').archives['linux-arm64'], { url: base + address, sha256: sha256('program'), entry: 'muse' })
})

test('a new agent of the registry is named and stops nothing', async () => {
  answers['/a'] = 'one'
  choices.agents = [choice('acme', 'acme')]
  choices.leftOut = [{ registryId: 'known', why: 'a reason' }]
  const files = [binary('acme', '1.0.0', `${base}/a`), binary('known', '1.0.0', `${base}/a`)]
  const done = await run([...files, binary('new-one', '1.0.0', 'x'), binary('my-agent', '1.0.0', 'x'), binary('Ac|me', '1.0.0', 'x')])
  assert.equal(done.list.agents.length, 1)
  assert.deepEqual(done.notes.filter((n) => n.includes('NEW')).map((n) => n.replace(/ in the registry.*kind: (.*)\)$/, ' $1')), ['Ac me: NEW choose one', 'my-agent: NEW choose one', 'new-one: NEW newone'])
})

test('half an answer, a huge one or none of the registry writes nothing', async () => {
  choices.agents = [choice('acme', 'acme')]
  answers['/registry.json'] = half
  await assert.rejects(run())
  answers['/registry.json'] = '{"agents": [{"id": "acme"'
  await assert.rejects(run(), SyntaxError)
  answers['/registry.json'] = (res) => res.end(Buffer.alloc(40 << 20, ' '))
  await assert.rejects(run(), /larger than/)
  answers['/registry.json'] = { agents: [] }
  await assert.rejects(run(), /no agents/)
})

test('versions, programs and Node.js', () => {
  assert.deepEqual(['2026.12.15', '2026.01.05-0a1', '1.0.73+180523.e6179a031de9', '3000.18.2'].map(exactVersion), ['2026.12.15', '2026.1.5-0a1', '1.0.73+180523.e6179a031de9', '3000.18.2'])
  for (const bad of ['latest', '^1.0.0', '1.0', '1.0.0 || 2', '', undefined, '1.0.0/../x']) assert.throws(() => exactVersion(bad), /no exact version/, String(bad))
  const [a, b, c] = ['1.9.0', '1.10.0', '2026.12.17-1f2c3d']
  assert.deepEqual([older(a, b), older(b, a), older(a, a), older(c, '2026.12.17-0a'), older('1.0.73+18.e6', '1.0.73+19.e6'), older('1.0.0-rc.1', '1.0.1')], [true, false, false, false, false, true])
  assert.equal(entryOf('./dist-package\\cursor-agent.cmd', 'windows-x64'), 'dist-package/cursor-agent.cmd')
  assert.equal(entryOf('./coco-1.0.73+1.e6-linux-arm64/cortex', 'linux-arm64'), 'coco-1.0.73+1.e6-linux-arm64/cortex')
  for (const [cmd, system] of [['bin\\acme', 'linux-x64'], ['..\\acme.exe', 'windows-x64'], ['a/../b', ''], ['/bin/sh', ''], ['C:/x.exe', 'windows-x64'], ['a//b', ''], ['.//b', ''], ['', ''], ['acme', 'windows-x64'], ['acme.exe', 'linux-x64']]) {
    assert.throws(() => entryOf(cmd, system), /no (plain path|program)/, cmd)
  }
  assert.deepEqual(nodeFor('>=22.13 <25', {}), { min: '22.13.0', before: '25.0.0' })
  assert.deepEqual([nodeFor('>=22', {}), nodeFor(undefined, {}), nodeFor('^20 || >=24', { '^20 || >=24': null })], [undefined, undefined, undefined])
  assert.throws(() => nodeFor('^20 || >=24', {}), /choices\.json does not say/)
})

test('kinds: none of a person, none twice, none lost', () => {
  assert.deepEqual([kindFor('kimi-code', new Set()), kindFor('my-stic', new Set()), kindFor('a.b', new Set(['ab'])), kindFor('9x', new Set())], ['kimicode', '', '', ''])
  const check = (agents, shipped = []) => checkChoices({ leftOut: [], agents }, { agents: shipped }, ['profiled'])
  assert.throws(() => check([choice('mystic', 'mystic')]), /cannot be a kind/)
  assert.throws(() => check([choice('acme', 'ac-me'), choice('acme', 'acme')]), /the kind acme is there twice/)
  assert.throws(() => check([choice('profiled', 'x')]), /or a profile has it/)
  assert.throws(() => check([choice('acme', 'a')], [{ kind: 'acme', registryId: 'b' }]), /sessions have it/)
  for (const from of [undefined, '', 'https://github.com/acme', 'https://', 'a/b']) assert.throws(() => check([choice('acme', 'a', { from })]), /comes from no package/, from)
  assert.throws(() => check([choice('acme', 'a', { asks: { build: 'changes' } })]), /only the real job says/)
  for (const more of [{ args: undefined }, { signIn: [{ id: 'x', name: 'X' }] }]) assert.throws(() => check([choice('acme', 'a', more)]), /has no args/)
})
