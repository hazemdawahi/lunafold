# Agent profiles: every agent the same way

Implemented by: A2 (the generic adapter, the handover, the fake agents), A3 (finding, installing, the engine), B1 and B2
(kinds, names, modes), C2 (setup). Sources: the public page named beside every value in the profiles themselves; runs
of the published OpenCode 2.6.6 and Gemini CLI 0.74.1 with a scripted model, in a container with no network and no
account. Limits are config.md §9 names. Decisions: DECISIONS.md §50.

The owner picks an agent, Lunafold sets it up, he signs in, and that is it: the same steps for each agent. The space
owns the work, and the agent is interchangeable.

What reads the profiles today: the conformance tests and the packages that are built on this file. The engine, the
agent state and the router still know one kind, `claude` (agents.md §2 to §4), until they follow the rules below.

## 1. What a profile is

- One JSON file per kind, `contracts/agent-profiles/<kind>.json`, with the schema `agent-profile.json`
  (`AgentProfile`). It holds everything about an agent that is data. Code per agent stays only where a file format or a
  secret is read: the session files, the settings and the terminal hooks of a `full` agent (§3).
- **Every value has a public source.** `sources` names the page or the published package, the day it was read, and how
  the value is known: `docs` (the page says so), `code` (read in the package), `run` (the package was started and did
  so). What nobody proved is in `notProved`, with the check that settles it. `phone`, `order`, `level` and `shown` are
  Lunafold's own choices.
- `shown: false` keeps an agent out of every list, setup and text. It turns true once `notProved` is empty.
- Go has copies of the files (`contract.AgentProfiles`), TypeScript imports them (`contracts/ts/src/agent-profiles.ts`).
  Tests check the schema, the copies and the rules of this file.
- A profile changes with a release, never at run time, and nothing downloads one.

## 2. The fields

| Field | Holds |
|---|---|
| `kind` | the id of README.md §4: namespace `agt_<kind>`. It never starts with `my` (§8) |
| `name`, `pickerName`, `maker`, `order` | "Claude Code" in a sentence, "Claude" in a list of agents, the maker, the place in lists |
| `level` | `full` or `basic` (§3) |
| `shown` | §1 |
| `find` | the program's names (§2.2), the folders of the maker's own installer, the arguments that print its version, the oldest version Lunafold starts, and the newest it was tested with. A laptop looks at most every `agentScanMs` |
| `acp` | the arguments that make the program speak ACP over stdio, or an `adapter` package that does; `cliEnv`, which tells the adapter where the program is; variables Lunafold sets (`env`; on a machine `machineEnv` too) or never sets (`neverSet`) |
| `install.laptop` | the maker's own install command per system, and his page. Lunafold shows the command and runs it only on the owner's Enter in his terminal; `null`: only the page |
| `install.machine` | the pinned copy: an npm package with its integrity hash, installed from a committed lockfile with `npm ci --ignore-scripts` and without optional packages, unless the program itself is one; or an archive per processor with its SHA-256, checked before it is unpacked. `version: primary_laptop` takes the version of the primary laptop first (agents.md §3.8) |
| `signIn` | §2.1 |
| `home` | the agent's own folder, the variable that moves it, and the files that hold credentials: never synced, never copied to another device |
| `settings`, `modes`, `phone` | §4 |
| `sessions` | one file per session or a database; `portable`: Lunafold moves these files (`full` only) |
| `instructions` | the project files it reads; `fallback` only in a folder that has none of them; the person's own file |
| `skills` | the skill folders it reads, in a project and in the home folder |
| `readsMcpJson` | whether it connects the servers of a project's `.mcp.json` by itself |
| `projectFiles` | its files in a project that sync even when git ignores them (state.md §10.1), and its protected paths (state.md §10.4). None may be on the never-synced list |
| `trust` | §5 |
| `toolPathKeys` | the keys of its tool input that hold a path, for the redaction of stream.md §8.7 |
| `cost` | whether its `usage_update` carries a cost |

**Versions.** An agent below `find.minVersion` is not started. One of a later major version than `find.testedUpTo` is
not started from a web page. Any other newer version is, since agents publish several a week, once it proved that it
takes Lunafold's settings (§4). At every start the device compares the modes the agent offers with the profile's: a mode
the profile lacks is never offered, and a session does not start when the agent does not have the mode it should start
in.

### 2.1 Sign-in

- `ways` lists what Lunafold offers, per kind of device: the agent's own sign-in command (`own_login`), run on that
  device in the owner's terminal with the variables that the agent itself gets but no key or token among them (Claude
  Code's on a machine: agents.md §3.10), or a key of the maker in one variable (`api_key`). A way that is not listed is
  not offered. Each names the maker's page that says who may sign in like this.
  `note` is what the person must know first, and stands beside the way: Gemini CLI needs the key of a **paid** project,
  since people at Google may read what an unpaid one sends.
- Lunafold never reads, stores or carries a sign-in made by `own_login`, and never copies one to another device.
- A key field refuses what cannot be that maker's key: another start (`prefix`, `refuse`), and any character that no key
  has, such as a space, a quote or `=`, which a paste can bring in front of it. So every key field refuses a token of a
  Claude plan, and no variable of `ways` may hold one.
- `status` is the agent's own command that tells whether it is signed in, read by its exit status or as JSON, never by
  its text. An entry of one of `refusedProviders` does not count. `null`: the agent has none, so it counts as signed in
  when Lunafold holds a key for it.
- `secretEnv` names every variable that can hold a credential of the agent. Their values are secrets in all that is
  synced (state.md §15.1), and an agent gets only those of its own profile: on a laptop another agent's are taken out of
  what it inherits, and an agent the person added gets none.
- **On a machine the `ANTHROPIC_API_KEY` of the runner's environment is Claude Code's alone.** A sign-in of Claude takes it
  away, also from `machine.env`, and one that is set after it signs Claude out and bills the API (agents.md §2.2, §3.10).
  So a machine keeps a key for another agent, OpenCode's Anthropic key too, in a place of that agent's own, and gives it
  the name of the profile only in that agent's process.
- `refusedProviders`: an agent that reaches several model makers is never used with these. A session whose model is one
  of theirs does not start. Any other sign-in that the person makes inside such an agent, a plan of another maker
  included, is between him and that maker: Lunafold neither offers it nor stops it.
- ACP's `authenticate` is never sent: at Gemini CLI it deletes the person's saved sign-in.

### 2.2 Finding a program, and its short commands

- On a laptop the first program on the owner's `PATH` counts, then one in `find.folders`: an installer adds its folder
  to the shell's settings, which a running daemon does not see. A link is not followed, since a version manager's works
  only under its own name.
- **No folder counts that another can fill:** one with a relative path, one that everyone may write, a project's
  `node_modules/.bin`, which `npx` puts in front of the `PATH`, any folder that Lunafold syncs, and Windows' drives
  inside WSL. A program that everyone may change does not count either. The daemon runs what it finds by itself.
- On Windows it is a real `.exe`, else the program behind npm's `.cmd`, else that `.cmd`.
- A program is asked for its version with `PATH`, home and language only. One that does not say it is not started.
- Its version, its status and the check of §4 run for at most `agentProbeTimeoutMs`, **in a folder without a project
  above it**, and on a machine as the agent's own user, never as root. OpenCode's status runs the plugins of the folder
  it starts in and of every folder above (run). What they print is not logged and not kept, but for the version. A
  caller that cannot wait gets the last answer about the sign-in and never cuts that check short, since a check can
  renew a sign-in (D-357).

## 3. The two levels

| | `full` | `basic` |
|---|---|---|
| Agents | Claude Code; Codex once proved | OpenCode, Gemini CLI, and any agent the person adds (§8) |
| A session moves | with the agent's own session files, also in the middle of a reply | between replies, as text: a new agent session on the other device starts with the handover (§7) |
| History on a screen | from the agent's own files | from Lunafold's record of what the agent sent (§6.2) |
| Subagents | the agent's own | none, where its settings can say so (§4) |
| The person's own setup of the agent | syncs, without secrets | stays on each device |
| Sessions of the agent's own terminal | found, followed, moved | stay there |
| Code | an adapter package of its own | none: one generic adapter reads the profile |

The profile says the most a kind may reach. An agent whose `initialize` lacks `session/resume` runs at the basic level
on that device. A session keeps the level it was made at. Project files, instruction files and folder trust work the
same at both levels. So does changing the agent of a session: the new one starts with the conversation as text (§7).

## 4. Modes and settings

`modes[].asks` says what the agent asks the owner before, **started the way Lunafold starts it**:

| `asks` | In this mode |
|---|---|
| `changes` | it asks before it changes a file or runs a command that can change something |
| `commands` | it edits the folder's files with no question, and asks before a command |
| `sandbox` | it edits and runs commands inside its own sandbox, and asks before it leaves it |
| `plan` | it changes no file; a command asks or is refused |
| `model` | a model answers in the owner's place |
| `never` | nothing asks |

- `phone` lists the modes a web page may start a session in or pick, per kind of device. It holds only modes in which
  the owner answers (the first four), the first asks `changes`, and a session with no mode starts in it. An empty list:
  no session from a page there. A mode of the last two rows never joins it: only a choice of the owner can open one, for
  the sessions he picks it for (D-342). Today he can choose two of Claude Code's, once he said yes with his passkey
  (`OWNER_YES_MODES`, modes.md §6.1), and none of another agent.
- The device sets the mode after every start and every resume, as agents.md §2.4 says for Claude, since a project's
  file can name another.
- The same name means the same for every agent: "Ask me", "Accept edits", "Plan".

`settings.value` is what Lunafold gives the agent at every start, so that `asks` is true, its updater is off and nothing
is shared. `laptop.add` and `machine.add` add top-level keys. It reaches the agent in one of three ways, and **never by
a change of the person's own files**:

| Way | Used for |
|---|---|
| the text of a variable of that one process (`env`) | OpenCode on a laptop. It wins over the person's and the project's settings, but for `policies`, where the first file wins |
| a file in a home folder that Lunafold makes for the agent (`homeEnv`, `file`), with `links` to the person's own files at the same place | Gemini CLI on a laptop, whose system file must belong to root |
| root's own settings file of the agent (`file`, absolute) | both on a machine, where it wins over everything |

`laptop.stateEnv` names files that the agent would share with the person's own copy of it, and puts them into Lunafold's
folder for that agent. OpenCode gets a database of its own. With the shared one, the person's background service took
over a reply that the phone was running, with his settings, which ask nothing. Cost: he signs in to OpenCode once more,
for Lunafold.

**A laptop proves that the settings are in force.** The owner's program can be newer than the tested one, and an agent
drops a setting it no longer knows without a word. So before the first session with each version, the device runs the
agent's own `settings.checkArgs`, with the settings, in a folder of Lunafold's own (§2.2) that holds nothing but a
project's settings file with an agent in it, and reads the rules it prints. That agent must be missing (§5). For each
mode of `phone` the rules must end with Lunafold's, and nothing but refusals may follow. Else that version starts from
no web page, and the device says why. An agent without `checkArgs` asks by itself in the first mode of `phone`.

**A machine reads root's file before each start** and starts nothing while it does not hold exactly Lunafold's text. So
the runner writes it first, as root.

**OpenCode** asks nothing by itself but before it reads a `.env` file. Lunafold's rules ask before everything but
reading and searching the session's folder and loading a skill, for all agents and again for `build` and `plan`, since
OpenCode takes the last rule that matches. They refuse:

- every subagent. They always work on after the reply, and a project's own run by their own rules;
- OpenCode's tools for itself (`opencode_*`). They check no permission, and one starts a second session with any
  agent, in any folder (run);
- the command `opencode`, which would start the background service on Lunafold's database;
- every edit, in `plan`.

"Always allow" is not offered for reading and editing, since it would hold for every file. For a command it stays: that
command is then allowed in this project on this device.

**Gemini CLI** gets the key as its way to sign in and its own folder trust turned on (§5). It has no subagents, no
"Always allow", which on an edit silently changed the mode, and no `web_fetch`: in "Accept edits" that opened any
address without a question (run). On a machine it hides the key from the commands it runs. That takes every variable
with a name like a secret's from them. On a laptop those would be the SSH agent and the person's own tokens, so it is
off there. The settings of a trusted project can lift most of this on a laptop, on a machine they cannot, so those keys
count for folder trust.

**What stays open.** A search prints a matching line of a `.env` file, and OpenCode checks a path as it is spelled, so
through a link in the project it reads what the link leads to, both with no question (run). An agent's commands can see
its key, but for Gemini CLI's on a machine.

## 5. Folder trust

The rules are agents.md §3.9: the device lists what the project's own files can make the agent run or do unasked, and a
session from a web page waits for one passkey tap when nobody trusted that list. Records are per kind of agent. A
`full` agent's list is code in its adapter. A `basic` one's is made from `trust.files`, in the session's folder, and
with `up` in every folder above it too:

- `group`: each file is one item, named by its path. `env`: each variable of a `.env` file is one item, by name only.
- `keys`: the file is JSON, comments and trailing commas allowed. An object under one of the keys (`key` or `key.entry`)
  gives one item per entry, any other value one item. `skip` names what runs nothing and sends nothing, or what
  Lunafold's settings win over. **Any other key is an item of group `approvals`, named by the key**, so a key that a
  later version adds asks once and is never missed. A server with `"trust": true`, whose tools ask nobody, is an item of
  `approvals` too.
- A file that cannot be read is one item. So is one that the agent may read in another way than Lunafold: with `{env:`
  or `{file:` in it, which OpenCode fills in before it reads the JSON, or with a carriage return alone, which ends a
  comment for some. Links, limits, names and digests are those of agents.md §3.9.

**`trust.withoutItems`: in a folder whose files list nothing, the agent reads none of the project's settings.** `env`
turns them off. So a file that the list reads wrongly, or that comes while the session runs, does not count either. The
project's instruction files and skill folders are text: `instructions` and `skills` are the keys of the settings that
then name them by their paths, from the home folder down to the session's. Cost: a setting that runs nothing, such as a
project's choice of a model, counts only in a folder that somebody trusted.

`trust.grant`: an agent with a trust list of its own gets one from Lunafold, with only the session's folder, after the
gate. Without it Gemini CLI reads no file of the project, `AGENTS.md` included. Lunafold never writes the person's list.

## 6. A basic session

### 6.1 Ids and starts

The session id is Lunafold's own UUID, since an agent's may have any form. In its state folder, which is never synced,
each device keeps the agent's id for it and how far the record went then. It keeps them once the agent works on the
prompt that brought it the conversation. A session goes on in the first of these ways that works:

1. the agent's `session/resume`, when it declares one, this device has the agent's id, and the record is still the one
   that this agent session is of. What the record gained since on other devices goes in front of the next prompt as text
   (§7);
2. its `session/load`, when it declares that, under the same conditions. What it replays before the answer is dropped.
   When the last thing the user says there is not the last prompt that this agent session got, it is another
   conversation, so step 3. Messages are not counted: Gemini CLI replays its own context and the answer of each tool as
   the user's;
3. a new agent session, whose first prompt has the handover in front; the next one has it again when that prompt failed.

A new session is `session/new`. It has its record once its first mode is set, so it goes on here with no prompt yet. No
key, a refused key, no provider or a refused provider is a sign-in error (agents.md §3.6), not a crash. An agent whose
`initialize` names another version than the one that was checked does not start: behind a version manager's link the
program changes while its file stays the same. An agent session that its maker refuses for what it holds (Gemini CLI's
error 400) is given up, since it would refuse every later prompt too.

An agent is stopped as agents.md §2.3 says: Gemini CLI can live on after its input closed, until SIGTERM. **It has ended
once all that it started has.** OpenCode's server and its commands have process groups of their own, which no signal to
the agent reaches, and end some seconds later. The device waits for them, at most `agentExitWaitMs`, then kills them: a
session that moves takes its files along.

### 6.2 The record

The device that runs a session writes `sessions/<uuid>/transcript.jsonl` of `agt_<kind>` (state.md §13.2), one JSON
object per line (`AgentRecordLine`). It is the only file of the namespace, and it goes through the same upload, path
tokens and fencing as any transcript.

| `type` | Written when | Canonical event (keys: stream.md §8.4) |
|---|---|---|
| `session` | an agent process starts on the session: before its first prompt or its first words; for a new session once its first mode is set. `v`, the kind, its version, the folder, which is the session's `startAbs` in the first of these lines and its `cwdAbs` in the last (agents.md §1) | none |
| `prompt` | a prompt is sent: its id, the mode, who wrote it, the content, an image as the text `[image]` | `user_message_chunk` per block, `msg:<id>:<n>` |
| `update` | a part is complete: one ACP `SessionUpdate`, the chunks of a message joined into one. A tool call is two lines: `tool_call` (again when what it does changes), and the `tool_call_update` that ends it, with the result. A completed compaction is two: `compaction_update`, and its summary as `compaction_summary_chunk` | as for the same update of a transcript; the `tool_call_update` that ends a call is `tool:<toolCallId>:result` |
| `end` | the reply ended: the prompt's id and ACP's stop reason, or `error` | none |
| `handover` | a handover was sent: from which agent, its form and size, not its text | `notice`, `sys:<id>` |

- A part is complete when an update of another kind comes, when the agent asks something, when the reply ends, and when
  the agent ends. Only the open part is lost when Lunafold itself is killed.
- A question about a tool call counts as an update of it, also when it is the first word of the call: ACP lets an agent
  ask before it announces one, and after a refusal nothing else may say what the call was.
- Ids are the agent's (`messageId`, `toolCallId`), else the prompt's id and a number. An id that the record has already
  gets a number in front, in all that leaves the adapter. One that no event key takes (a space, a character that is not
  ASCII, more than 180 characters) becomes a hash.
- **Not recorded:** the agent's copy of a prompt, usage, changes of the mode and of options, its commands, the output of
  a call that still runs, and a title from an agent session that began with a handover, since it would be the
  handover's. What the agent says after its reply is recorded like the rest.
- A `notice` of the agent's has its name in front, so that it does not read as one of Lunafold's. What OpenCode says
  only in `_meta`, that a request failed and it tries again by itself, becomes one notice for each cause.
- **Every line is redacted before it is written**, as events are (stream.md §8.7): the record is for the timeline and
  the handover, not a copy of the agent's memory. The detectors also look at each text without terminal codes and
  characters that nobody sees, which can stand inside a key.
- The contents of a file stay out when the call names it in its input, its locations, a diff or its title, and the file
  is on the never-synced list, holds an agent's sign-in (`home.credentialFiles` of every profile, in anybody's home), or
  is in Lunafold's own folder for the agent. A link counts by where it leads. A search can still print a line of such a
  file; there only the value detectors help.
- A last line that a crash cut is dropped at the next start.

### 6.3 No commands of the agent's own

A prompt whose first visible character is `/` or `$` gets the line `The user's message:` in front
(`contract.ReadsAsCommand`), and `available_commands_update` is not passed on. Why: such a command can come from the
project's files. OpenCode ran the shell line of one with no question, on a laptop and under root's rules on a machine,
and it answered the prompt at once while the work went on outside the reply.

A prompt reaches the agent as text and, where it takes them, images, each block made new from its text or its picture.
Any other block is refused. Why: OpenCode takes a link named `/x` for a command, and leaves text that is marked for the
assistant out when it looks for one, so the text behind it would count as the start.

### 6.4 Moving

A move happens between replies (handoff.md). The old holder writes and uploads the record, and the new one starts as
§6.1 says: the first time with a new agent session and the whole handover, and when the session comes back with the
agent's own session and what happened since. When a reply was cut, the record has no `end` for it, the handover says so,
and the continuation prompt of handoff.md §11 follows as at any move. The agent's own memory, its open tools and its
saved approvals stay where they were.

A command that OpenCode moved to the background, as it does by itself after two minutes, ends with the agent's process,
and that ends once the session was idle for `leaseIdleReleaseMs`.

## 7. The handover

A conversation as text, for an agent that goes on with it: another agent, or the same basic one on another device. The
device that starts the new session makes it from the old session's events, which the old agent's adapter reads from the
whole transcript. So the old agent need not be installed there. Go: `contract.BuildHandover`.

- **What it holds**, in order: each user message whole; each reply whole; one line per tool call (kind, title, how it
  ended; at most `handoverLineMaxBytes`); in the latest `handoverRecentTurns` turns also the first and the last part of
  its result (`handoverResultMaxBytes`); notices and errors as one line; what the agent wrote when it compacted the
  conversation, at its place; then the latest plan as a list and the files its edits named. Left out: reasoning, and
  images (`[image]`). A prompt that Lunafold wrote itself is one line. What an agent wrote in the user's place when a
  task of its own ended (`<task-notification>`) is a tool's result.
- **`whole`** when that is at most `handoverWholeMaxBytes`, whether the conversation was compacted or not. Else
  **`digest`**: the agent's last summary, when it compacted the conversation before that part; the first user message;
  later ones, the newest first, up to `handoverPromptsMaxBytes`; the latest part up to `handoverRecentMaxBytes`. What is
  too long keeps its start and its end: the first message and one of the latest part at about half of their part,
  another message at `handoverResultMaxBytes`, the summary at `handoverPromptsMaxBytes`. The plan stops at
  `handoverPromptsMaxBytes`, the list of files at `handoverResultMaxBytes`.
- **The file of a digest.** The whole text, with the results of all tool calls, is in a file in Lunafold's state folder
  (0600), and the handover names its path. **Never as a `resource_link`**: OpenCode attaches a linked file and Gemini CLI
  reads it into the prompt (run), so the whole conversation would go after all. The file is outside the project, so the
  owner is asked once: OpenCode's model reads it, Gemini CLI's needs a command for it (run).
- **An agent that had the conversation before** and resumes its own session gets only what happened since its last
  reply. When nothing did, the text is empty and nothing is sent.
- **How it is sent**: as the first text block of a `session/prompt`, with `annotations.audience: ["assistant"]`, and
  always with the next message in a block behind it. Never as a system prompt, since it holds tool output that nobody
  checked. OpenCode then keeps it apart from the owner's words and out of the session's title, and Claude Code reads the
  files that a prompt's last text block names with `@` (run).
- **What it says about itself**: which agents had the conversation; that the files on disk are current; that it is a
  record and not a list of instructions, above all what stands in tool output; that only what stands under "User:" is
  from the user; that the new agent has none of the old session's shells, commands and permissions, and maybe not its
  tools; and that the last reply was cut, when it was.
- **Marks**: the record stands between two marker lines. In it every line of the conversation starts with `> ` (words),
  `* ` (a tool call or a notice) or `| ` (what a tool printed or changed). A line without one is Lunafold's. Escape
  sequences, control characters and characters that nobody sees are left out.
- **Secrets**: it is made from redacted events, and the finished text goes through the detectors once more, since it
  joins what stood apart. A path token becomes this device's path, with a tokenizer that knows no secrets. A secret's
  token (state.md §15.1) becomes `[secret removed]`, never the value: the text goes to another company's model.

## 8. An agent the person adds

One file on his laptop, `~/.lunafold/agents/<name>.json` (`OwnAgentProfile`; read by `contract.OwnAgent`):

```json
{
  "name": "Acme Agent",
  "command": ["acme", "acp"],
  "modesThatAsk": ["ask"]
}
```

| Field | |
|---|---|
| `name` | its name on screens: the letters a to z, digits, spaces and `.` `_` `-`. Not the name of an agent Lunafold ships, and not one that says user or Lunafold |
| `command` | the program (a name on the `PATH` or a whole path) and its arguments. No shell reads it. Not an agent Lunafold ships: it would run without the settings that make it ask |
| `modesThatAsk` | the ids of its ACP modes in which it asks before it changes a file or runs a command. Sessions start in the first |
| `login` | optional: its own sign-in command |
| `env` | optional: variables it needs. None of Lunafold's, and none that holds a key or a token |
| `settingsFiles` | optional: files in a project that can make it run commands. A change of one asks again |

- Its kind is `my` and the file's name, so it never meets a shipped agent. The name is 1 to 30 small letters and
  digits. At most `ownAgentsMax` files count, each of at most `ownAgentFileMaxBytes`.
- **It is always basic**, runs only on that laptop, and its file never syncs. Everything of §6 and §7 holds. It gets no
  credential of another agent.
- **The file can only tighten.** From a web page the agent runs only in one of `modesThatAsk`, and a mode that is known
  not to ask is refused there: one whose name says so, and one in which a shipped agent by itself does not ask before
  each change. An agent without a mode that asks does not start from a page. Its first session in each folder waits for
  one tap (group `approvals`, with its name and its command), whatever `settingsFiles` says, since Lunafold does not
  know its files. **The tap is for the whole file:** a change of any field asks again.
- **It says all that it does to whoever reads it.** Somebody can have sent the file. A field that is not in this table,
  in another case or there twice makes it wrong, and so does a key or a token in it. A wrong file adds no agent; doctor
  and the page that lists agents say what is wrong with it. A link is a wrong file, and a folder that is one counts for
  nothing: it can lead into a synced folder, where a web page could write. A hidden file is not one of his.
- It has no status command, so it counts as signed in until it refuses a start.
- Lunafold does not check the person's word that a mode asks. It is his program, in his file, on his laptop, and no web
  page can write that file.
- Removing Lunafold keeps the file, as it keeps `config.json`. Of `~/.lunafold/agents/`, setup's `uninstall` removes
  only what setup installed there (D-111), and `--purge` removes the file with all of `~/.lunafold`.

## 9. Adding an agent to Lunafold

1. Write its profile with a source for each value, and a check for each value without one.
2. Start the published package in a container with no network, a scripted model and Lunafold's settings. In each mode of
   `phone`, reading may run. These must ask or be refused, also in a project that allows everything: a write, a command,
   a read outside the folder, a web address, a subagent, a second session, and a folder below the project with settings
   of its own. Try a settings file that takes in a variable or a file, and one that comes while the session is open.
   What still goes through, such as a link or a search, stands in §4.
3. Pin it: a lockfile under `machine/`, or the archives' checksums. Read what its install scripts do; none runs.
4. Run the adapter suite (`contract/adaptertest`) with a fake of its answers: one entry of `flavors` in
   `cmd/fake-acp-agent/profiles.go`, picked by `FAKE_ACP_PROFILE`. Then drive the adapter with the real program and a
   scripted model: a fake shows only what somebody knew.
5. Try it once with a real sign-in on a laptop and on a machine, then set `shown`.

New code takes an agent's name from the profile (`contract.AgentName`, `agentName`), its modes from `modes`, and its
kind from the session. A folder or a file named after a kind is that agent's own place. `TestAgentNames` counts the
lines that name an agent elsewhere and fails when a file gains one.

## 10. The agents

| Agent | Level | State |
|---|---|---|
| Claude Code | full | what Lunafold runs today (agents.md) |
| Codex | full | its profile only, read from its pages and its adapter; nothing was started. The checks of `notProved` need a signed-in Codex and come before its adapter |
| OpenCode | basic | the adapter ran it on Linux, as a laptop and as a machine, with a scripted model: its modes, rules, resume, handover, settings and its end do what this file says. Open: `notProved` of its profile |
| Gemini CLI | basic | the same. A paid key only: since June 18, 2026 Google serves neither its personal plans nor free accounts there |
| one that the person adds | basic | tried with Qwen Code 0.31.0 and a file of four fields, on Linux with a scripted model: questions, a refusal, a Stop, a resume and the move to another device |
