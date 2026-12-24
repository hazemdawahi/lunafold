#!/usr/bin/env node
// Makes the next list of agents (contracts/agent-profiles.md §11.6) from the shipped one, a candidate of refresh.mjs and what
// the tests saw, and prints in simple words who came, who left and why.
//
//   node tools/agents/merge.mjs --candidate <folder> --results <folder> [--before <folder>] [--job <folder>] [--write]
//
// --results holds the result files of app/cmd/agent-check, one or more for each system, for the shipped versions and for the
// new ones. --before holds those of the last night: a shipped version leaves a system only when it failed there in both,
// since one failed night is mostly the network. --job holds what tools/agents/realjob.sh wrote. --write puts the list into
// this checkout.
//
// The results come from machines where foreign programs ran. On Linux each agent has a container of its own, so it can have
// written no result but its own: only from there come its modes, its ways to sign in and the version that it names. On
// macOS and Windows all of them ran on one machine, so from there comes only whether one passed. No result brings an
// address, a hash, a version of the list or a command.
import { readdirSync, statSync } from 'node:fs'
import { basename, join } from 'node:path'
import { isDeepStrictEqual, parseArgs } from 'node:util'
import { nameOf, plain, readCandidate, readJSON, readShipped, ROOT, samePin, SYSTEMS, tidy, withChoice, writeShipped } from './list.mjs'

const FILE_MAX = 4 << 20
const ASKS = ['changes', 'commands', 'sandbox', 'plan', 'model', 'never']
const linux = (system) => system.startsWith('linux-')

const some = (value, max) => (Array.isArray(value) ? value.slice(0, max).filter((v) => v && typeof v === 'object') : [])
const word = (value, max) => typeof value === 'string' && value.length <= max && /^[\x21-\x7e]([\x20-\x7e]*[\x21-\x7e])?$/.test(value)
const firstOfEach = (items) => items.filter((item, i) => items.findIndex((other) => other.id === item.id) === i)

const modesOf = (r) => firstOfEach(some(r.modes, 32).filter((m) => word(m.id, 64)).map((m) => ({ id: m.id, name: plain(m.name, 64) || plain(m.id, 64), asks: m.asks })).filter((m) => m.name))

function signInOf(r) {
  const ways = []
  for (const w of some(r.signIn, 16)) {
    const way = { id: w.id, name: plain(w.name, 64) || plain(w.id, 64), type: w.type }
    if (!word(w.id, 128) || !way.name || !['agent', 'terminal'].includes(w.type)) continue
    if (w.type === 'terminal') {
      const args = w.args ?? []
      const env = Object.entries(w.env ?? {})
      // A way that cannot be taken as it is, such as one with a path of the test's machine, is left out whole.
      if (!Array.isArray(args) || args.length > 32 || !args.every((a) => word(a, 1024) && !/(^|=)([/~]|[A-Za-z]:)/.test(a))) continue
      if (env.length > 32 || !env.every(([name, value]) => /^[A-Z][A-Z0-9_]{0,63}$/.test(name) && word(value, 256) && !/:\/\/|^[/~\\]/.test(value))) continue
      if (args.length > 0) way.args = args
      if (env.length > 0) way.env = Object.fromEntries(env)
    }
    ways.push(way)
  }
  return firstOfEach(ways)
}

/** The runs of a folder's files, each of one system and one day. */
function runs(dir) {
  const files = dir ? readdirSync(dir, { recursive: true }).filter((f) => f.endsWith('.json')).sort() : []
  return files.map((name) => {
    if (statSync(join(dir, name)).size > FILE_MAX) throw new Error(`${name} is too large for a result`)
    const run = readJSON(join(dir, name))
    if (!SYSTEMS.includes(run.system) || !/^20\d\d-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])$/.test(run.day)) throw new Error(`${name} is no result of a known system and day`)
    return { of: basename(name, '.json'), system: run.system, day: run.day, agents: some(run.agents, 1000) }
  })
}

/** The results of a folder: what is known of a kind's version on each system, from all files together. */
export function readResults(dir) {
  const seen = new Map()
  for (const { system, day, agents } of runs(dir)) {
    for (const r of agents) {
      const key = `${r.kind} ${r.version} ${system}`
      const passed = r.passed === true && !r.error
      const saw = passed
        ? { passed, day, says: /^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$/.test(r.says) ? r.says : undefined, modes: modesOf(r), signIn: signInOf(r), needsSignIn: r.needsSignIn === true }
        : { passed, day, why: plain(r.error, 160).replace(/[()_=@]+|\/\/+/g, ' ') || 'no reason given' }
      if (!seen.get(key) || !passed) seen.set(key, saw) // of two runs one that failed counts
    }
  }
  return (row, system) => seen.get(`${row.kind} ${row.version} ${system}`)
}

/** What the real job saw of a kind's version. A file counts only for the agent of its name: in its container no other ran. */
export function readJob(dir) {
  const seen = new Map()
  for (const { of, day, agents } of runs(dir)) {
    const r = agents.find((a) => a.kind === of && a.passed === true && a.job === true)
    if (r) seen.set(`${r.kind} ${r.version}`, { day, modes: modesOf(r).map(({ asks, ...m }) => (ASKS.includes(asks) ? { ...m, asks } : m)) })
  }
  return (row) => seen.get(`${row.kind} ${row.version}`)
}

/** The next list. now and before are what readResults returns, and job what readJob does. */
export function merge({ candidate, shipped, choices = { agents: [] }, now, before = () => undefined, job = () => undefined }) {
  const table = []
  const locks = {}
  const choiceOf = (row) => choices.agents.find((c) => c.kind === row.kind) ?? {}

  // A result as it counts. Nobody can use an agent that he cannot sign in to, and one that names another version than on
  // Linux is another program.
  function result(row, system) {
    const r = now(row, system)
    if (!r?.passed) return r
    const first = SYSTEMS.filter(linux).map((s) => now(row, s)).find((l) => l?.passed)
    const why = linux(system) && r.needsSignIn && withChoice(choiceOf(row), r).signIn.length === 0 ? 'it asks for a sign-in and has no way that works'
      : first && first.says !== r.says ? `it says that it is version ${r.says ?? row.version}` : ''
    return why ? { passed: false, day: r.day, why } : r
  }
  const runsOn = (row, system) => row.npm !== undefined || row.archives?.[system] !== undefined
  // Where it passed. Elsewhere than on Linux that counts only with Linux: only there we know what the agent said.
  const passedOn = (row) => {
    const passed = SYSTEMS.filter((s) => runsOn(row, s) && result(row, s)?.passed)
    return [...row.systems, ...passed].some(linux) ? passed : []
  }
  const failures = (row) => SYSTEMS.filter((s) => result(row, s)?.passed === false).map((s) => `${s}: ${result(row, s).why}`).join('; ')

  // A row with what Linux and the real job saw. The real job's word on a mode holds for its version only.
  function observed(row, old) {
    const passes = SYSTEMS.filter(linux).map((s) => result(row, s)).filter((r) => r?.passed)
    const did = job(row)
    if (passes.length === 0 && !did) return row
    const kept = old?.job?.version === row.version ? old : undefined
    const asks = (m) => ((did ?? kept)?.modes ?? []).find((o) => o.id === m.id && o.name === m.name)?.asks
    // An agent that asks for a sign-in first names no modes, so what the real job saw of them stays.
    const modes = passes.find((r) => r.modes.length > 0)?.modes ?? did?.modes ?? kept?.modes ?? []
    return {
      ...row, says: passes.find((r) => r.says)?.says ?? row.says, job: did ? { day: did.day, version: row.version } : kept?.job,
      ...withChoice(choiceOf(row), { modes: modes.map(({ id, name }) => (asks({ id, name }) ? { id, name, asks: asks({ id, name }) } : { id, name })), signIn: passes[0]?.signIn ?? row.signIn }),
    }
  }

  // The shipped pin after this night.
  function stays(old, say) {
    const systems = SYSTEMS.filter((s) => {
      if (!old.systems.includes(s)) return passedOn(old).includes(s)
      const tonight = result(old, s)
      if (tonight?.passed !== false) return true
      const last = before(old, s)
      const twice = last?.passed === false && last.day !== tonight.day
      say(twice ? `leaves ${s}` : `failed once on ${s}, stays`, tonight.why)
      return !twice
    })
    return observed({ ...old, systems }, old)
  }

  const gone = shipped.list.agents.find((a) => !candidate.list.agents.some((c) => c.kind === a.kind))
  if (gone) throw new Error(`the candidate has no ${gone.kind}, and sessions have it`)
  const agents = candidate.list.agents.map((next) => {
    const old = shipped.list.agents.find((a) => a.kind === next.kind)
    const say = (what, why = '') => table.push([nameOf(next), what, why])
    const untested = { ...next, systems: [], says: undefined, job: undefined, ...withChoice(choiceOf(next), { modes: [], signIn: [] }) }
    const fresh = () => observed({ ...untested, systems: passedOn(untested) }, undefined)
    let row
    let lock = shipped.locks[next.kind]
    if (!old || (old.version !== next.version && old.systems.length === 0 && passedOn(old).length === 0)) {
      ;[row, lock] = [fresh(), candidate.locks[next.kind]]
    } else if (samePin(next, old, SYSTEMS)) {
      row = stays({ ...next, systems: old.systems, says: old.says, job: old.job, ...withChoice(choiceOf(next), old) }, say)
    } else if (old.version === next.version) {
      // A result names a version, so it cannot say which of the two pins it was.
      const offered = old.systems.length > 0
      say(offered ? 'keeps the shipped pin' : 'has another pin, not tested yet', 'the pin changed and the version did not: put the candidate into the list, then test that')
      ;[row, lock] = offered ? [stays(old, say), lock] : [untested, candidate.locks[next.kind]]
    } else {
      row = stays(old, say)
      const passed = passedOn(untested)
      if (passed.length > 0 && row.systems.every((s) => passed.includes(s))) {
        ;[row, lock] = [fresh(), candidate.locks[next.kind]]
      } else {
        say(`stays at ${old.version}`, `${next.version} did not pass everywhere: ${failures(untested) || 'not tested on each system'}`)
      }
    }
    if (lock && row.npm) locks[row.kind] = lock

    if (old && old.version !== row.version) say(`${old.version} to ${row.version}`, old.job && !row.job ? 'its real job has to be done again' : '')
    const added = row.systems.filter((s) => !old?.systems.includes(s))
    const lost = (old?.systems ?? []).filter((s) => !row.systems.includes(s))
    if (added.length > 0) say(`comes on ${added.join(', ')}`, 'passed')
    if (row.systems.length === 0) say(lost.length > 0 ? 'LEAVES THE LIST' : 'is not offered', failures(row) || 'not tested')
    if (old) for (const [what, how] of differences(old, row)) say(what, how)
    return tidy(row)
  })

  const list = { ...candidate.list, agents }
  if (isDeepStrictEqual({ ...shipped.list, day: list.day }, list)) list.day = shipped.list.day
  return { list, locks, table, notes: candidate.notes }
}

/** What else changed in a row: another start, another place, and each mode and way to sign in that went or came. */
function differences(old, row) {
  const pairs = (env = {}) => Object.entries(env).map(([name, value]) => `${name}=${value}`)
  const parts = {
    'its place': (r) => [...new Set(Object.values(r.archives ?? {}).map((a) => new URL(a.url).host)), ...(r.npm ? [r.npm.package] : [])],
    'its start': (r) => [...pairs(r.env), ...r.args],
    'the version it names': (r) => [r.says ?? 'its own'],
    'its modes': (r) => r.modes.map((m) => m.name + (m.asks ? ` (asks ${m.asks})` : '')),
    'its ways to sign in': (r) => r.signIn.map((w) => [w.name, ...pairs(w.env), ...(w.args ?? [])].join(' ')),
  }
  return Object.entries(parts).flatMap(([what, of]) => {
    const [was, is] = [of(old), of(row)]
    if (isDeepStrictEqual(was, is)) return []
    const [out, come] = [was.filter((x) => !is.includes(x)), is.filter((x) => !was.includes(x))]
    const how = [out.length > 0 && `without ${out.join(', ')}`, come.length > 0 && `with ${come.join(', ')}`].filter(Boolean).join('; ')
    return [[what, plain(how || `in another order: ${is.join(', ')}`, 300)]]
  })
}

/** The table as Markdown, for a person and for the page of a run on GitHub, with what the refresh found first. */
export function markdown({ list, table, notes = [] }) {
  const offered = list.agents.filter((a) => a.systems.length > 0).length
  const lines = table.map((cells) => `| ${cells.map((c) => c.replaceAll('|', ' ')).join(' | ')} |`)
  return [
    ...notes.map((note) => `- ${note}`), ...(notes.length > 0 ? [''] : []), `${offered} of ${list.agents.length} agents are offered.`, '',
    ...(lines.length > 0 ? ['| Agent | What changes | Why |', '| --- | --- | --- |', ...lines] : ['Nothing changes.']),
  ].join('\n')
}

if (import.meta.main ?? process.argv[1] === import.meta.filename) {
  const { values } = parseArgs({ options: { candidate: { type: 'string' }, results: { type: 'string' }, before: { type: 'string' }, job: { type: 'string' }, write: { type: 'boolean' } } })
  if (!values.candidate || !values.results) throw new Error('--candidate and --results are needed')
  const done = merge({
    candidate: readCandidate(values.candidate), shipped: readShipped(), choices: readJSON(join(ROOT, 'tools/agents/choices.json')),
    now: readResults(values.results), before: readResults(values.before), job: readJob(values.job),
  })
  if (values.write) writeShipped(done)
  console.log(markdown(done))
}
