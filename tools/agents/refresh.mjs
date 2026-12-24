#!/usr/bin/env node
// Reads the public ACP Registry and writes a candidate for the list of agents (contracts/agent-profiles.md §11.6): each
// agent's newest exact version, with a hash for every byte. It starts no agent and changes nothing that is shipped.
//
//   node tools/agents/refresh.mjs --out <folder> [--all] [--write]
//
// The folder gets agent-list.json, locks/ and notes.txt. --write puts the candidate into this checkout too: its test needs
// that, since the lockfiles are part of the program. --all reads the archives of unchanged versions again too, which is many
// gigabytes.
//
// The registry only says which version there is, and where. All else is in choices.json, written by a person who read the
// maker's terms and pages, for each agent:
//   from       its npm package, or how each address of its archives starts
//   args, env  its whole start. env holds the switch that turns its updater off
//   npm        package and entry, where they are others than the registry's package says
//   version    one version, in place of the newest: only so an older one than the shipped one comes back
//   signIn     ways that the agent does not name: its own program with args alone
//   notSignIn  the ids of its own ways that cannot work, or that are another maker's plan
//   asks       modes that its maker says ask less than before each change: commands, model or never
// What the registry says beyond that is a FAULT: the agent keeps the pin that is shipped, until somebody looked at it. So is
// a new agent: somebody writes its row, or why it is left out.
import { execFile } from 'node:child_process'
import { createHash } from 'node:crypto'
import { mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs'
import { setDefaultAutoSelectFamilyAttemptTimeout } from 'node:net'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { parseArgs, isDeepStrictEqual, promisify } from 'node:util'
import { nameOf, plain, readJSON, readShipped, ROOT, samePin, SYSTEMS, tidy, withChoice, writeCandidate, writeShipped } from './list.mjs'

const NPM = 'https://registry.npmjs.org'
const ANSWER_MAX = 32 << 20 // npm's answer for one package with all its versions had up to 3 MB in December 2026
const AT_ONCE = 4

/** Checks choices.json against itself and the shipped list. A fault in it is ours, so it stops everything. */
export function checkChoices(choices, shipped, profiles) {
  const kinds = new Set(profiles)
  const ids = new Set()
  const once = (set, value, what) => {
    if (set.has(value)) throw new Error(`choices.json: the ${what} ${value} is there twice, or a profile has it`)
    set.add(value)
  }
  for (const { registryId } of choices.leftOut) once(ids, registryId, 'registry id')
  for (const { registryId, kind, from, args, asks = {}, signIn = [] } of choices.agents) {
    once(ids, registryId, 'registry id')
    once(kinds, kind, 'kind')
    if (!/^(?!my)[a-z][a-z0-9]{1,31}$/.test(kind)) throw new Error(`choices.json: ${kind} cannot be a kind`)
    if (!/^(https?:\/\/.+\/|[^/:]+|@[^/:]+\/[^/:]+)$/.test(from ?? '')) throw new Error(`choices.json: ${kind} comes from no package and from no address that ends with /`)
    if (!Array.isArray(args) || !signIn.every((w) => w.id && w.name && w.args?.length > 0)) throw new Error(`choices.json: ${kind} has no args, or a way to sign in without some`)
    if (!Object.values(asks).every((a) => ['commands', 'model', 'never'].includes(a))) throw new Error(`choices.json: that a mode of ${kind} asks before each change, only the real job says`)
  }
  for (const { kind, registryId } of shipped.agents) {
    if (!choices.agents.some((c) => c.kind === kind && c.registryId === registryId)) {
      throw new Error(`choices.json: the shipped kind ${kind} of ${registryId} is gone, and sessions have it`)
    }
  }
  return kinds
}

/** A kind for a new id, or '' when somebody has to choose one: my... is for a person's own agents. */
export function kindFor(id, taken) {
  const kind = id.toLowerCase().replace(/[^a-z0-9]/g, '')
  return /^(?!my)[a-z][a-z0-9]{1,31}$/.test(kind) && !taken.has(kind) ? kind : ''
}

/** An exact version. A leading zero (2026.01.05) goes, since semver has none. */
export function exactVersion(version) {
  const v = String(version).replace(/^[\d.]+/, (core) => core.replace(/(^|\.)0+(?=\d)/g, '$1'))
  if (!/^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$/.test(v)) throw new Error(`${plain(version, 40)} is no exact version`)
  return v
}

/** Whether version a is older than b by its three numbers. What stands behind them has no order (2026.12.17-1f2c3d). */
export function older(a, b) {
  const [x, y] = [a, b].map((v) => v.split(/[-+]/)[0].split('.').map(Number))
  const i = x.findIndex((n, at) => n !== y[at])
  return i >= 0 && x[i] < y[i]
}

/** The path of a program inside a copy, from what the registry or a package calls it. */
export function entryOf(cmd, system = '') {
  let entry = String(cmd)
  if (system.startsWith('windows-')) entry = entry.replaceAll('\\', '/')
  entry = entry.replace(/^\.\//, '')
  if (!/^[^\\\0-\x1f/][^\\\0-\x1f]{0,255}$/.test(entry) || /^[A-Za-z]:/.test(entry) || entry.split('/').some((part) => ['', '.', '..'].includes(part))) {
    throw new Error(`${plain(cmd, 80)} is no plain path in the copy`)
  }
  if (system && system.startsWith('windows-') !== /\.(exe|cmd)$/.test(entry)) throw new Error(`${plain(cmd, 80)} is no program for ${system}`)
  return entry
}

/** The versions of Node.js that run a package, or undefined when every one that Lunafold runs with does. */
export function nodeFor(engines, known) {
  if (engines === undefined || engines === '*') return undefined
  if (Object.hasOwn(known, engines)) return known[engines] ?? undefined
  const m = /^>=\s*(\d+(?:\.\d+){0,2})(?:\s+<\s*(\d+(?:\.\d+){0,2}))?$/.exec(String(engines).trim())
  if (!m) throw new Error(`choices.json does not say what its Node.js "${plain(engines, 80)}" means`)
  const [min, before] = m.slice(1).map((v) => v && [...v.split('.'), '0', '0'].slice(0, 3).join('.'))
  if (before) return { min, before }
  const [major, minor] = min.split('.').map(Number)
  return major > 22 || (major === 22 && minor > 19) ? { min } : undefined
}

/** Throws when the registry starts an agent in a way that nobody wrote into choices.json. */
function checkStart({ args, env = {} }, way) {
  let at = 0
  const known = [way.args ?? []].flat().every((a) => (at = args.indexOf(a, at) + 1) > 0) && Object.entries(way.env ?? {}).every(([name, value]) => env[name] === value)
  if (!known) throw new Error(`the registry starts it in another way now: args ${JSON.stringify(way.args)}, env ${JSON.stringify(way.env)}`)
}

/** One refresh. local is for tests: the only address besides https that it may read. */
export async function refresh({ choices, shipped, profiles, registry = choices.registry, npm = NPM, local, all = false, downloadMax, packageMinAge, day }) {
  const taken = checkChoices(choices, shipped.list, profiles)
  const notes = []
  // A stolen package is mostly found within days, so neither an agent's own nor one that it needs may be younger.
  const packagesUntil = new Date(Date.parse(day) - packageMinAge).toISOString()

  // read gives the bytes of an address to take, and stops at a limit. Half an answer is an error of fetch.
  async function read(address, max, take) {
    const allowed = (url) => url.startsWith('https://') || (local !== undefined && url.startsWith(local))
    if (!allowed(address)) throw new Error(`${plain(address, 120)} is no https address`)
    const get = () => fetch(address, { headers: { 'accept-encoding': 'identity' }, signal: AbortSignal.timeout(30 * 60_000) })
    const res = await get().catch(() => get()) // once more, for a connection that did not come about
    if (!allowed(res.url)) throw new Error(`${plain(address, 120)} leads away from https`)
    if (!res.ok) {
      await res.body?.cancel()
      throw new Error(`${plain(address, 120)} answers ${res.status}`)
    }
    let size = 0
    for await (const part of res.body) {
      size += part.length
      if (size > max) throw new Error(`${plain(address, 120)} is larger than ${max} bytes`)
      take(part)
    }
  }
  async function json(address) {
    const parts = []
    await read(address, ANSWER_MAX, (part) => parts.push(part))
    return JSON.parse(Buffer.concat(parts).toString('utf8'))
  }
  async function sha256(address) {
    const hash = createHash('sha256')
    await read(address, downloadMax, (part) => hash.update(part))
    return hash.digest('hex')
  }

  async function lockfile(kind, name, version) {
    const dir = mkdtempSync(join(tmpdir(), 'lunafold-lock-'))
    try {
      const work = join(dir, kind)
      mkdirSync(work)
      writeFileSync(join(work, 'package.json'), JSON.stringify({ name: kind, version: '0.0.0', dependencies: { [name]: version } }))
      for (const rc of ['user', 'global']) writeFileSync(join(dir, rc), '') // npm refuses one file for both
      await promisify(execFile)('npm', ['install', '--package-lock-only', '--ignore-scripts', '--no-audit', '--no-fund'], {
        cwd: work,
        timeout: 5 * 60_000,
        maxBuffer: ANSWER_MAX,
        // Nothing of the person's npm: no key, no other registry. And no git: a package that comes from a repository can name
        // the program that npm runs as git, in spite of --ignore-scripts.
        env: {
          PATH: process.env.PATH, HOME: dir, npm_config_userconfig: join(dir, 'user'), npm_config_globalconfig: join(dir, 'global'),
          npm_config_cache: join(dir, 'cache'), npm_config_registry: npm, npm_config_update_notifier: 'false',
          npm_config_before: packagesUntil, npm_config_git: 'no-git-here', npm_config_allow_git: 'none', npm_config_allow_remote: 'none',
        },
      })
      return readFileSync(join(work, 'package-lock.json'), 'utf8')
    } finally {
      rmSync(dir, { recursive: true, force: true })
    }
  }

  // The newest version of a package that is old enough, not newer than the registry's, and not older than the shipped one.
  function newest({ versions, time }, named, shippedOne) {
    const good = Object.keys(versions).filter((v) => (v === named || /^\d+\.\d+\.\d+$/.test(v)) && !versions[v].deprecated && time?.[v] <= packagesUntil && !older(named, v))
    const best = good.reduce((a, b) => (a && !older(a, b) ? a : b), '')
    if (shippedOne && (!best || older(best, shippedOne))) return shippedOne
    if (!best) throw new Error('no version of it is old enough')
    return best
  }

  // The package, its hash, its program, and a lockfile where every package has a hash or is inside one that has.
  async function npmPin(choice, way, old, oldLock) {
    checkStart(choice, way)
    const [name, tail] = String(way.package).split(/(?<=.)@/)
    if (name !== choice.from) throw new Error(`the registry has it from ${plain(way.package, 120)} now, and not from ${choice.from}`)
    const pack = choice.npm?.package ?? name
    const named = exactVersion(tail)
    notBack(choice, named, old)
    const shippedOne = old?.npm?.package === pack ? old.version : undefined
    const its = await json(`${npm}/${pack.replace('/', '%2f')}`)
    const version = choice.version ?? newest(its, named, shippedOne)
    const meta = its.versions[version]
    const integrity = meta?.dist?.integrity
    if (meta?.name !== pack || meta.version !== version || !/^sha512-[A-Za-z0-9+/]{86}==$/.test(integrity)) throw new Error(`npm has no ${pack} ${version} with a hash`)
    if (shippedOne === version && old.npm.integrity !== integrity) throw new Error(`npm has another file for ${version} now`)

    const bins = typeof meta.bin === 'string' ? { [pack]: meta.bin } : (meta.bin ?? {})
    const programs = new Set(Object.values(bins))
    const program = choice.npm?.entry ?? (programs.size === 1 ? [...programs][0] : bins[pack.split('/').at(-1)])
    if (!program) throw new Error(`choices.json does not say which program of ${pack} it is`)
    const node = nodeFor(meta.engines?.node, choices.engines)

    const own = (text) => JSON.parse(text).packages?.[`node_modules/${pack}`]
    let lock = oldLock
    if (!lock || own(lock)?.version !== version || own(lock)?.integrity !== integrity) lock = await lockfile(choice.kind, pack, version)
    if (own(lock)?.integrity !== integrity) throw new Error(`the lockfile has another ${pack}`)
    for (const [path, p] of Object.entries(JSON.parse(lock).packages)) {
      if (path && !p.inBundle && (p.link || !/^sha512-/.test(p.integrity ?? '') || !p.resolved?.startsWith(`${npm}/`))) throw new Error(`${plain(path, 120)} has no hash of npm`)
    }
    return { version, npm: { package: pack, integrity, entry: entryOf(program), ...(node && { node }) }, lock }
  }

  async function archivePins(choice, way, version, old) {
    notBack(choice, version, old)
    if (choice.version && choice.version !== version) throw new Error(`the registry has only ${version}, and choices.json wants ${choice.version}`)
    const archives = {}
    for (const system of SYSTEMS) {
      const [os, cpu] = system.split('-')
      const theirs = way[`${os}-${cpu === 'x64' ? 'x86_64' : 'aarch64'}`]
      if (!theirs) continue
      checkStart(choice, theirs)
      const url = new URL(String(theirs.archive)).href
      if (!url.startsWith(choice.from)) throw new Error(`the registry has it from ${plain(url, 160)} now, and not from ${choice.from}`)
      if (/\.(xz|txz|gz|zst|7z|rar|dmg|pkg|msi|deb|rpm)$/i.test(new URL(url).pathname.replace(/\.tar\.gz$/i, ''))) throw new Error(`${plain(url, 120)} is a file that Lunafold does not unpack`)
      const named = theirs.sha256?.toLowerCase()
      if (named !== undefined && !/^[0-9a-f]{64}$/.test(named)) throw new Error(`the registry's hash for ${system} is none`)
      const known = old?.version === version ? old.archives?.[system] : undefined
      let hash = known?.sha256
      if (named && known && named !== hash) throw new Error(`the registry has another hash for ${version} on ${system} now`)
      if (all || known?.url !== url) hash = await sha256(url)
      if (named && named !== hash) throw new Error(`the file for ${system} is not the one that the registry's hash is of`)
      if (known && known.sha256 !== hash) throw new Error(`the maker has another file for ${version} on ${system} now`)
      archives[system] = { url, sha256: hash, entry: entryOf(theirs.cmd, system) }
    }
    if (Object.keys(archives).length === 0) throw new Error('it has no program for a system that Lunafold runs on')
    return archives
  }

  function notBack(choice, version, old) {
    if (old && !choice.version && older(version, old.version)) throw new Error(`the registry went back to ${version}`)
  }

  async function pin(choice, agent, old, oldLock) {
    const { npx, binary } = agent.distribution ?? {}
    const packed = !choice.from.includes('://')
    if (!(packed ? npx : binary)) throw new Error(`the registry has no ${packed ? 'npm package' : 'archive'} of it now`)
    const { lock, ...made } = packed ? await npmPin(choice, npx, old, oldLock) : { version: exactVersion(agent.version) }
    if (!packed) made.archives = await archivePins(choice, binary, made.version, old)
    const row = { ...words(choice), ...made, args: choice.args, env: choice.env, systems: [], modes: [], signIn: [] }
    // What the tests saw stays as long as the same program runs in the same way.
    const { says, systems, modes, signIn, job } = old && samePin(row, old, old.systems) ? old : row
    return { row: { ...row, says, systems, job, ...withChoice(choice, { modes, signIn }) }, lock }
  }

  const answer = await json(registry)
  if (!Array.isArray(answer.agents) || answer.agents.length === 0) throw new Error('the registry has no agents')
  const theirs = new Map(answer.agents.map((a) => [a.id, a]))
  const rows = []
  const locks = {}
  const waiting = [...choices.agents]
  const worker = async () => {
    for (let choice = waiting.shift(); choice; choice = waiting.shift()) {
      const { kind, registryId } = choice
      const old = shipped.list.agents.find((a) => a.kind === kind)
      let made = old && { row: { ...old, ...words(choice), ...withChoice(choice, old) }, lock: shipped.locks[kind] }
      try {
        const agent = theirs.get(registryId)
        if (!agent) throw new Error('the registry has it no more')
        made = await pin(choice, agent, old, shipped.locks[kind])
        if (!old) notes.push(`${kind}: comes with ${made.row.version}`)
        else if (!samePin(made.row, old, SYSTEMS)) notes.push(`${kind}: ${old.version === made.row.version ? 'another pin of' : `${old.version} to`} ${made.row.version}`)
      } catch (err) {
        notes.push(`${kind}: FAULT, ${old ? `stays at ${old.version}` : 'not in the list'}: ${plain([err.message, err.cause?.message].filter(Boolean).join(': '), 300)}`)
      }
      if (made) rows.push(tidy(made.row))
      if (made?.lock) locks[kind] = made.lock
    }
  }
  await Promise.all(Array.from({ length: AT_ONCE }, worker))

  const chosen = new Set([...choices.agents, ...choices.leftOut].map((c) => c.registryId))
  for (const id of theirs.keys()) {
    if (!chosen.has(id)) notes.push(`${plain(id, 64)}: NEW in the registry, write its row or its reason into choices.json (kind: ${kindFor(id, taken) || 'choose one'})`)
  }
  const agents = rows.sort((a, b) => (nameOf(a).toLowerCase() < nameOf(b).toLowerCase() ? -1 : 1))
  const list = { registry: choices.registry, day, leftOut: choices.leftOut, agents }
  // The day moves with a change, so a refresh that finds nothing changes nothing.
  if (isDeepStrictEqual({ ...shipped.list, day }, list)) list.day = shipped.list.day
  return { list, locks: Object.fromEntries(Object.entries(locks).sort(([a], [b]) => (a < b ? -1 : 1))), notes: notes.sort() }
}

/** What somebody wrote about an agent, in the order of the file. */
function words({ kind, registryId, name, pickerName, maker, about, page, license, terms }) {
  return { kind, registryId, name, ...(pickerName && { pickerName }), maker, about, page, license, terms }
}

if (import.meta.main ?? process.argv[1] === import.meta.filename) {
  const { values } = parseArgs({ options: { out: { type: 'string' }, all: { type: 'boolean' }, write: { type: 'boolean' } } })
  if (!values.out) throw new Error('--out is missing')
  setDefaultAutoSelectFamilyAttemptTimeout(5_000) // Node.js gives an address 250 ms, which a busy network does not keep
  const config = readFileSync(join(ROOT, 'contracts/config.md'), 'utf8')
  const limit = (name) => Number(new RegExp(`\`${name}\` \\| (\\d+)`).exec(config)[1])
  const done = await refresh({
    choices: readJSON(join(ROOT, 'tools/agents/choices.json')),
    shipped: readShipped(),
    profiles: readdirSync(join(ROOT, 'contracts/agent-profiles')).map((f) => f.replace(/\.json$/, '')),
    all: values.all,
    downloadMax: limit('agentDownloadMaxBytes'),
    packageMinAge: limit('agentPackageMinAgeMs'),
    day: new Date().toISOString().slice(0, 10),
  })
  writeCandidate(done, values.out)
  if (values.write) writeShipped(done)
  console.log(done.notes.join('\n') || 'nothing new')
  console.log(`${done.list.agents.length} agents in ${values.out}`)
}
