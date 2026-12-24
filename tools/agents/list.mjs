// What refresh.mjs and merge.mjs share: where the list lives, what a row may hold, and how the files are written.
import { mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { isDeepStrictEqual } from 'node:util'

export const ROOT = join(dirname(fileURLToPath(import.meta.url)), '..', '..')
const LOCKS = 'app/internal/agents/agentlist/locks'
export const SYSTEMS = ['darwin-arm64', 'darwin-x64', 'linux-arm64', 'linux-x64', 'windows-arm64', 'windows-x64']

export const readJSON = (file) => JSON.parse(readFileSync(file, 'utf8'))
const text = (value) => JSON.stringify(value, null, 2) + '\n'

function readLocks(dir) {
  return Object.fromEntries(readdirSync(dir).filter((f) => f.endsWith('.json')).sort().map((f) => [f.slice(0, -5), readFileSync(join(dir, f), 'utf8')]))
}

function writeLocks(dir, locks) {
  rmSync(dir, { recursive: true, force: true })
  mkdirSync(dir, { recursive: true })
  for (const [kind, lock] of Object.entries(locks)) writeFileSync(join(dir, `${kind}.json`), lock)
}

/** The list that this checkout ships: {list, locks}, with the text of each lockfile by kind. */
export const readShipped = (root = ROOT) => ({ list: readJSON(join(root, 'contracts/agent-list.json')), locks: readLocks(join(root, LOCKS)) })

/** Writes the list to its places in a checkout: the contract, Go's copy of it, and the lockfiles. */
export function writeShipped({ list, locks }, root = ROOT) {
  writeFileSync(join(root, 'contracts/agent-list.json'), text(list))
  writeFileSync(join(root, 'app/internal/contract/agentlist/agent-list.json'), text(list))
  writeLocks(join(root, LOCKS), locks)
}

/** A candidate is a folder with agent-list.json, locks/ and what a person has to look at, one note a line. */
export const readCandidate = (dir) => ({
  list: readJSON(join(dir, 'agent-list.json')), locks: readLocks(join(dir, 'locks')),
  notes: readFileSync(join(dir, 'notes.txt'), 'utf8').split('\n').filter(Boolean),
})

export function writeCandidate({ list, locks, notes }, dir) {
  mkdirSync(dir, { recursive: true })
  writeFileSync(join(dir, 'agent-list.json'), text(list))
  writeFileSync(join(dir, 'notes.txt'), notes.map((n) => `${n}\n`).join(''))
  writeLocks(join(dir, 'locks'), locks)
}

export const nameOf = (row) => row.pickerName ?? row.name

/** Whether two rows run the same program in the same way on each of these systems. */
export function samePin(a, b, systems) {
  const rest = (r) => [r.version, r.npm, r.args, r.env]
  return isDeepStrictEqual(rest(a), rest(b)) && systems.every((s) => isDeepStrictEqual(a.archives?.[s], b.archives?.[s]))
}

// The order of a row's fields in the file, whoever wrote the row.
const FIELDS = ['kind', 'registryId', 'name', 'pickerName', 'maker', 'about', 'page', 'license', 'terms', 'version', 'says', 'npm', 'archives', 'args', 'env', 'systems', 'modes', 'signIn', 'job']
export const tidy = (row) => Object.fromEntries(FIELDS.filter((name) => row[name] !== undefined).map((name) => [name, row[name]]))

/** What an agent named, together with what somebody wrote about it in choices.json. */
export const withChoice = (choice, { modes, signIn }) => ({
  modes: modes.map((m) => (m.asks || !choice.asks?.[m.id] ? m : { ...m, asks: choice.asks[m.id] })),
  signIn: [
    ...(choice.signIn ?? []).map(({ id, name, args }) => ({ id, name, type: 'command', args })),
    ...signIn.filter((w) => w.type !== 'command' && !choice.notSignIn?.includes(w.id)),
  ],
})

/** Text from outside for a table or a list: letters, digits and simple marks on one line, cut to a length. */
export function plain(value, max) {
  const clean = String(value ?? '').normalize('NFC').replace(/[^\p{L}\p{M}\p{N} .,:;+/'"()=@_-]+/gu, ' ').replace(/ {2,}/g, ' ')
  return [...clean].slice(0, max).join('').trim()
}
