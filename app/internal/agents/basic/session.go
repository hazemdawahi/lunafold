package basic

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"uuid"

	"github.com/hazemdawahi/lunafold/app/internal/agents/profiles"
	"github.com/hazemdawahi/lunafold/app/internal/agentstate"
	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/handover"
)

const (
	stopCancelled = "cancelled"
	stopError     = "error"
	fromOwner     = "owner"
	fromLunafold  = "lunafold"
	// hidden stands for the contents of a never-synced file (stream.md §8.7).
	hidden = "[never-synced file]"
	// imageText stands for a picture in the record.
	imageText = "[image]"
)

// session is one session in one agent process: its ids, what the agent has of the conversation, and what the record does
// not have yet. The proxy's lock guards it.
type session struct {
	a       *Adapter
	id      string // Lunafold's
	agent   string // the agent's own
	cwd     string
	version string // the agent's
	unsaved bool   // a new session without a record yet

	takesImages bool

	ready  bool            // the agent answered the start. What it sends before is a replay, which is dropped
	replay strings.Builder // what the user said last in a replay
	after  bool            // something else came since

	modes    []contract.ProfileMode // the profile's modes that the agent offers
	option   string                 // the config option that holds them, for an agent without session/set_mode
	mode     string
	asked    string // the mode of a session/set_mode under way
	provider string // of its model; "" when the agent names none

	missing    []contract.CanonicalEventInput // what the agent has not got of the conversation
	since, cut bool                           // of the handover: it had what came before; the last reply was cut
	has        bool                           // the agent answered with all of it, so its own session can be resumed
	moved      bool                           // the agent's own session began with a handover
	noted      string                         // the digest of the server's note that it got last
	at         contract.TailCheckpoint        // of the record, when it was last kept

	begun   bool            // the record has the line of this start
	used    map[string]bool // every id in the record
	prompt  string          // the last prompt's id
	made    int             // the ids made of it
	running bool            // its reply runs
	said    bool            // it said or did something in it
	cause   string          // why the agent waits, as a notice said; "" once the reply goes on

	talk        *words // the message that still comes, or the one just before
	late        *call  // the tool call with something new for the record
	calls       map[string]*call
	compactions map[string]*words
	failed      bool // a line was lost, and the log says so
	tooMuch     bool // a message got longer than Lunafold holds, so the agent has to end
}

// words is a message or a summary of the agent's: its own id, the one it leaves with, and what the record lacks of it.
type words struct {
	raw, id, kind string
	text          strings.Builder
}

// call is what the agent said of a tool call so far.
type call struct {
	id     string
	about  map[string]json.RawMessage // what it is: title, kind, input, locations, a diff
	result json.RawMessage            // the content of its latest update
	output json.RawMessage            // its rawOutput
	over   bool
	secret bool // it names a never-synced file
}

// ---- starting ----

type option struct {
	ID, Category string
	CurrentValue any
	Options      []struct {
		Value   string
		Options []struct{ Value string } // a group
	}
}

// opened reads the agent's answer to a start. A mode that the profile lacks is never offered, and a session does not start
// when the agent lacks the one it should start in (agent-profiles.md §2).
func (s *session) opened(res json.RawMessage) *rpcError {
	var r struct {
		Modes struct {
			CurrentModeID  string
			AvailableModes []struct{ ID string }
		}
		ConfigOptions []option
		Models        struct{ CurrentModelID string }
	}
	_ = json.Unmarshal(res, &r) // a field of another shape counts as one the agent did not send
	var offers []string
	s.provider, _, _ = strings.Cut(r.Models.CurrentModelID, "/")
	s.mode, s.option = "", ""
	offers = s.note(r.ConfigOptions)
	if len(r.Modes.AvailableModes) > 0 {
		s.mode, s.option, offers = r.Modes.CurrentModeID, "", nil
		for _, m := range r.Modes.AvailableModes {
			offers = append(offers, m.ID)
		}
	}
	s.modes = nil
	s.a.names(profiles.ModesOf(res))
	p := s.a.profile()
	for _, m := range p.Modes {
		if slices.Contains(offers, m.ID) {
			s.modes = append(s.modes, m)
		}
	}
	first := append(slices.Clone(p.PhoneModes(s.a.o.Role)), "")[0]
	switch {
	case p.WithoutModes():
	case p.Listed != nil && first == "":
		return failure(contract.ACPInternalError, "%s does not start: by their names, all its modes may ask nobody (%s).", p.Name, strings.Join(offers, ", "))
	case !s.offers(first):
		return failure(contract.ACPInternalError, "%s does not offer the mode %q that a session starts in here (it offers: %s).", p.Name, first, strings.Join(offers, ", "))
	}
	if err := s.refused(); err != nil {
		return err
	}
	s.ready = true
	return nil
}

func (s *session) offers(mode string) bool {
	return slices.ContainsFunc(s.modes, func(m contract.ProfileMode) bool { return m.ID == mode })
}

// note takes the mode and the model from the agent's config options and returns the modes they list.
func (s *session) note(options []option) (modes []string) {
	for _, o := range options {
		value, _ := o.CurrentValue.(string)
		switch {
		case o.Category == "mode" || o.Category == "" && o.ID == "mode":
			s.mode, s.option = value, o.ID
			for _, v := range o.Options {
				modes = append(modes, v.Value)
				for _, in := range v.Options {
					modes = append(modes, in.Value)
				}
			}
		case o.Category == "model" || o.Category == "" && o.ID == "model":
			s.provider, _, _ = strings.Cut(value, "/")
		}
	}
	return modes
}

// refused is the sign-in error of a session whose model belongs to a provider that is never used (agent-profiles.md §2.1).
func (s *session) refused() *rpcError {
	if p := s.a.o.Profile; slices.Contains(p.SignIn.RefusedProviders, s.provider) {
		return failure(acpAuthRequired, "Lunafold does not use %s with the provider %s. Choose another model in %s.", p.Name, s.provider, p.Name)
	}
	return nil
}

// inMode notes the mode the agent went to. A new session gets its record with its first one, so that it can go on here even
// when nobody wrote a prompt yet.
func (s *session) inMode(mode string) {
	if s.mode = mode; s.unsaved {
		s.unsaved = false
		if err := s.begin(); err != nil {
			s.lost("a new session was not recorded", err)
		}
	}
}

// state is the SessionModeState for the client, with the profile's names.
func (s *session) state() map[string]any {
	list := []map[string]string{}
	for _, m := range s.modes {
		list = append(list, map[string]string{"id": m.ID, "name": m.Name})
	}
	return map[string]any{"currentModeId": s.mode, "availableModes": list}
}

// load reads the ids of the session's record and drops a last line that a crash cut; false without a record.
func (s *session) load() (bool, error) {
	if !sessionID.MatchString(s.id) {
		return false, nil
	}
	f, err := os.OpenFile(s.a.recordPath(s.id), os.O_RDWR, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false, err
	}
	end, _, err := lines(f, st.Size(), contract.TailCheckpoint{}, nil, func(line []byte) error {
		var l contract.AgentRecordLine
		if json.Unmarshal(line, &l) == nil && l.ID != "" {
			s.used[l.ID] = true
		}
		return nil
	})
	if err == nil && end.Offset < st.Size() {
		err = f.Truncate(end.Offset)
	}
	return true, err
}

// from reads the record's events after cp, with elsewhere only what other devices wrote; whole is false when the record is
// not the one cp is of.
func (s *session) from(cp contract.TailCheckpoint, elsewhere bool) (evs []contract.CanonicalEventInput, whole bool, err error) {
	f, err := os.Open(s.a.recordPath(s.id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	res, err := s.a.read(f, st.Size(), cp, elsewhere)
	return res.Events, !res.Rewritten, err
}

// save keeps the agent's session for the next start here, with how far the record went. One that never answered is not
// kept: nobody knows whether it has the conversation.
func (s *session) save() {
	if !s.has {
		return
	}
	err := func() error {
		f, err := os.Open(s.a.recordPath(s.id))
		if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return err
		}
		res, err := s.a.Tail(f, st.Size(), s.at)
		if err != nil {
			return err
		}
		s.at = res.Checkpoint
		return s.a.keep(s.id, &agentSession{Agent: s.agent, Known: s.at, Moved: s.moved, Note: s.noted})
	}()
	if err != nil {
		s.lost("the agent's own session was not kept", err)
	}
}

// drop gives the agent's own session up, so the next start gets the conversation as text.
func (s *session) drop() {
	s.has = false
	if err := s.a.keep(s.id, nil); err != nil {
		s.lost("the agent's own session was not given up", err)
	}
}

// replayedIts reports whether the replay ends with the last prompt that the agent's own session got, which the record has up
// to cp. The rest of what an agent replays differs from what it was sent: some add messages of their own in the user's
// place, or send a message in pieces with no id.
func (s *session) replayedIts(cp contract.TailCheckpoint) bool {
	f, err := os.Open(s.a.recordPath(s.id))
	if err != nil {
		return false
	}
	defer f.Close()
	var last []json.RawMessage
	if _, _, err = lines(f, cp.Offset, contract.TailCheckpoint{}, nil, func(line []byte) error {
		var l contract.AgentRecordLine
		if json.Unmarshal(line, &l) == nil && l.Type == contract.RecordPrompt {
			last = l.Content
		}
		return nil
	}); err != nil {
		return false
	}
	words := func(text string) string { return strings.Join(strings.Fields(text), "") }
	replay := words(s.a.o.Text(s.replay.String())) // the record has no secrets either
	for _, block := range last {
		if text := textOf([]json.RawMessage{block}); text != imageText && !strings.Contains(replay, words(text)) {
			return false
		}
	}
	return replay != ""
}

// ---- prompts ----

// compose makes the agent's prompt of the client's blocks, and records it: the server's note first, once, then the handover
// when the agent has not got the conversation, then the line that keeps a prompt from being one of the agent's own commands
// (agent-profiles.md §6.3).
func (s *session) compose(blocks []json.RawMessage) ([]json.RawMessage, *rpcError) {
	if s.running {
		return nil, failure(contract.ACPInvalidParams, "a reply runs")
	}
	if err := s.refused(); err != nil {
		return nil, err
	}
	var plain, asText []json.RawMessage
	for _, raw := range blocks {
		var b struct{ Type, Text, Data, MimeType string }
		_ = json.Unmarshal(raw, &b)
		switch { // only what the block says: an agent may hide or attach one by its other fields
		case b.Type == "text":
			plain, asText = append(plain, textBlock(b.Text)), append(asText, textBlock(b.Text))
		case b.Type == "image" && b.Data != "" && s.takesImages:
			image, _ := contract.Marshal(map[string]string{"type": "image", "data": b.Data, "mimeType": b.MimeType})
			plain, asText = append(plain, image), append(asText, textBlock(imageText))
		default:
			return nil, failure(contract.ACPInvalidParams, "%s does not take a prompt with %q.", s.a.o.Profile.Name, b.Type)
		}
	}
	text := textOf(plain)
	s.flush()
	s.talk = nil
	err := s.begin()
	var before []json.RawMessage
	if err == nil && len(s.missing) > 0 {
		before, err = s.handOver()
	}
	if err == nil {
		s.prompt, s.made, s.said = uuid.NewV4().String(), 0, false
		s.used[s.prompt] = true
		line := contract.AgentRecordLine{Type: contract.RecordPrompt, ID: s.prompt, Mode: s.mode, From: fromOwner}
		if s.a.wrote(s.id, text) {
			line.From = fromLunafold
		}
		for _, b := range asText {
			line.Content = append(line.Content, s.a.scrub(b))
		}
		err = s.a.write(s.id, line)
	}
	if err != nil {
		return nil, failure(contract.ACPInternalError, "Lunafold could not record the prompt: %s", cause(err))
	}
	s.running = true
	before = append(s.machineNote(), before...)
	s.save()
	if contract.ReadsAsCommand(text) {
		before = append(before, textBlock(contract.BasicPromptLine))
	}
	return append(before, plain...), nil
}

// machineNote returns the block that tells the agent on what server it is, once for each session of the agent's own, and again
// when it says something else. The record is the person's conversation, so it does not have it.
func (s *session) machineNote() []json.RawMessage {
	if s.a.o.Note == nil {
		return nil
	}
	text := s.a.o.Note()
	digest := contract.SHA256Hex([]byte(text))[:16]
	if text == "" || digest == s.noted {
		return nil
	}
	s.noted = digest
	// An agent that nobody tested for it can make its title of these words.
	s.moved = s.moved || s.a.o.Profile.Listed != nil || s.a.o.Profile.Own != nil
	return []json.RawMessage{forAgent(text)}
}

// forAgent is a text block that says that it is for the agent: OpenCode then keeps it apart from the owner's words and out
// of the title that it makes of them.
func forAgent(text string) json.RawMessage {
	block, _ := contract.Marshal(map[string]any{"type": "text", "text": text, "annotations": map[string]any{"audience": []string{"assistant"}}})
	return block
}

// wrote reports whether text is the continuation prompt Lunafold made for the session, once.
func (a *Adapter) wrote(sid, text string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if made, ok := a.continued[sid]; !ok || made != text {
		return false
	}
	delete(a.continued, sid)
	return true
}

// begin writes the line of this start, once. A session that was only looked at gets none.
func (s *session) begin() error {
	if s.begun {
		return nil
	}
	v := int64(1)
	err := s.a.write(s.id, contract.AgentRecordLine{Type: contract.RecordSession, V: &v, Agent: s.a.Kind(), AgentVersion: s.version, Cwd: s.cwd})
	s.begun = err == nil
	return err
}

// HandoverDir has the files of the sessions whose text is a digest, <session id>.md.
func (a *Adapter) HandoverDir() string { return filepath.Join(a.o.StateDir, "handovers") }

// handOver returns the block that brings the agent what it has not got of the conversation, and records that it went. The
// whole of a long one is in a file that the text names. It is not sent as a resource_link: OpenCode and Gemini CLI put a
// linked file whole into the prompt, which is what a digest is there to avoid.
func (s *session) handOver() ([]json.RawMessage, error) {
	file := filepath.Join(s.a.HandoverDir(), s.id+".md")
	h, err := s.a.o.Handover(contract.HandoverInput{SessionID: s.id, Agent: s.a.o.Profile.Name, Events: s.missing, Since: s.since, Cut: s.cut, File: file})
	if err != nil || h.Text == "" { // nobody said anything yet
		return nil, err
	}
	// It goes to a model, maybe another company's: what makes one text of several can put a secret together again.
	h.Text, h.Whole = s.a.o.Text(h.Text), s.a.o.Text(h.Whole)
	if h.Whole != "" {
		if err := s.a.give(file, []byte(h.Whole)); err != nil {
			return nil, err
		}
	}
	size, id := int64(len(h.Text)), uuid.NewV4().String()
	s.used[id] = true
	return []json.RawMessage{forAgent(h.Text)}, s.a.write(s.id,
		contract.AgentRecordLine{Type: contract.RecordHandover, ID: id, Agent: s.a.Kind(), Form: h.Form, Bytes: &size})
}

// took marks that the reply goes on, so that the agent has the conversation: it works on the prompt that brought it.
func (s *session) took() {
	s.cause = ""
	if s.running && !s.has {
		s.has, s.missing = true, nil
		s.save()
	}
}

// end records how the reply ended. silent: by itself, with nothing said and nothing done, which is no answer.
func (s *session) end(stop string) (silent bool) {
	s.flush()
	s.talk = nil
	silent = stop == "end_turn" && !s.said
	if silent || !slices.Contains([]string{"end_turn", "max_tokens", "max_turn_requests", "refusal", stopCancelled}, stop) {
		stop = stopError
	}
	if stop != stopCancelled && stop != stopError {
		s.took()
	}
	s.running = false
	if err := s.a.write(s.id, contract.AgentRecordLine{Type: contract.RecordEnd, ID: s.prompt, StopReason: stop}); err != nil {
		s.lost("the end of a reply was not recorded", err)
	}
	s.save()
	return silent
}

// ---- updates ----

// take records an update of the agent's and returns what of it leaves the adapter; nil for nothing.
func (s *session) take(u map[string]json.RawMessage) map[string]json.RawMessage {
	meta, kind := u["_meta"], str(u["sessionUpdate"])
	delete(u, "_meta")
	if !s.ready {
		var b struct{ Text string }
		switch _ = json.Unmarshal(u["content"], &b); {
		case kind != "user_message_chunk":
			s.after = true
		case !notTyped.MatchString(b.Text):
			if s.after {
				s.after = false
				s.replay.Reset()
			}
			s.replay.WriteString(b.Text)
		}
		return nil
	}
	switch kind {
	case "usage_update", "available_commands_update", "config_option_update", "user_message_chunk":
	default: // a bare "something changed" says nothing
		s.said = s.said || kind != "session_info_update" || str(u["title"]) != ""
	}
	switch kind {
	case "agent_message_chunk", "agent_thought_chunk":
		if s.echoesMode(u) {
			return nil
		}
		s.took()
		s.chunk(kind, u)
	case "tool_call", "tool_call_update":
		s.took()
		s.tool(u)
	case "plan", "notice":
		if kind == "notice" { // Lunafold's own have no name in front
			u["title"] = quote(s.a.o.Profile.Name + ": " + str(u["title"]))
		}
		s.turnTo(nil)
		s.record(s.fresh(""), u)
	case "session_info_update": // only a title is shown, and one that the agent made of a handover is not the session's
		if n := s.waiting(meta); n != nil {
			u = n
		} else if str(u["title"]) == "" || s.moved {
			return nil
		} else {
			u = map[string]json.RawMessage{"sessionUpdate": u["sessionUpdate"], "title": u["title"]}
		}
		s.turnTo(nil)
		s.record(s.fresh(""), u)
	case "compaction_update", "compaction_summary_chunk":
		s.compaction(kind, u)
	case "current_mode_update":
		if s.mode = str(u["currentModeId"]); s.mode == s.asked { // the client set it, and records it itself (agents.md §2.4)
			return nil
		}
	case "config_option_update": // the client follows the mode only
		var options []option
		_ = json.Unmarshal(u["configOptions"], &options)
		was := s.mode
		if s.note(options); s.mode == was || s.mode == s.asked {
			return nil
		}
		s.said = true
		return map[string]json.RawMessage{"sessionUpdate": quote("current_mode_update"), "currentModeId": quote(s.mode)}
	case "usage_update":
	default: // a copy of the prompt, which the record has; the agent's own commands (§6.3); what nobody asked for
		return nil
	}
	return u
}

// chunk adds to the message that comes. A thought and the answer after it may share an id; any other message whose id the
// record has gets another.
func (s *session) chunk(kind string, u map[string]json.RawMessage) {
	if raw := str(u["messageId"]); s.talk == nil || s.talk.raw != raw {
		s.turnTo(nil)
		s.talk = &words{raw: raw, id: s.fresh(raw)}
	}
	if s.talk.kind != kind {
		s.flush()
		s.talk.kind = kind
	}
	u["messageId"] = quote(s.talk.id)
	var b struct{ Type, Text string }
	if _ = json.Unmarshal(u["content"], &b); b.Type == "text" {
		s.add(s.talk, b.Text)
		return
	}
	s.flush()
	s.record(s.talk.id, u)
}

// add joins a part to its message, unless that gets longer than one line may be.
func (s *session) add(w *words, text string) {
	if w.text.Len()+len(text) > contract.AgentLineMaxBytes {
		s.tooMuch = true
		return
	}
	w.text.WriteString(text)
}

// tool takes in what the agent says of a tool call. One that ended goes to the record with its result.
func (s *session) tool(u map[string]json.RawMessage) {
	raw, status := str(u["toolCallId"]), str(u["status"])
	c := s.calls[raw]
	if c == nil || c.over && str(u["sessionUpdate"]) == "tool_call" {
		c = &call{id: s.fresh(raw), about: map[string]json.RawMessage{}}
		s.calls[raw] = c
		s.turnTo(c)
	}
	ended := status == "completed" || status == "failed"
	s.learn(c, u, ended)
	if ended && !c.over {
		s.turnTo(nil)
		end := map[string]json.RawMessage{"sessionUpdate": quote("tool_call_update"), "status": quote(status), "content": c.result}
		if contract.RawIsNull(c.result) || string(c.result) == "[]" {
			if end["content"] = json.RawMessage("[]"); c.output != nil {
				end["rawOutput"] = c.output
			}
		}
		c.mark(end)
		s.record(c.id, end)
		*c = call{id: c.id, over: true, secret: c.secret}
	}
	c.mark(u)
}

// learn keeps what is new about a call, but not the output of one that still runs: its last update has all of it. That last
// update adds only what the call did not say before. OpenCode names an edit after its file when it asks for a permission,
// and only "edit" when it failed.
func (s *session) learn(c *call, u map[string]json.RawMessage, ended bool) {
	if c.over {
		return
	}
	learnt, diff := false, false
	put := func(k string) {
		const empty = 2 // {}, [] and ""
		if v := u[k]; !contract.RawIsNull(v) && !bytes.Equal(v, c.about[k]) && (!ended || len(c.about[k]) <= empty) {
			c.about[k], learnt = v, true
		}
	}
	for _, k := range []string{"title", "kind", "rawInput", "locations"} {
		put(k)
	}
	if v := u["content"]; !contract.RawIsNull(v) {
		c.result = v
		var items []struct{ Type string }
		_ = json.Unmarshal(v, &items)
		if diff = slices.ContainsFunc(items, func(i struct{ Type string }) bool { return i.Type == "diff" }); diff && !ended {
			put("content") // not at the end: a diff can hold whole files, and the result has it
		}
	}
	if v := u["rawOutput"]; !contract.RawIsNull(v) {
		c.output = v
	}
	if learnt || diff {
		c.secret = c.secret || s.namesSecret(c)
	}
	if learnt {
		s.turnTo(c)
	}
}

// mark gives a map of the call its id and takes out the contents of a never-synced file.
func (c *call) mark(u map[string]json.RawMessage) {
	u["toolCallId"] = quote(c.id)
	if !c.secret {
		return
	}
	for _, k := range []string{"rawInput", "rawOutput"} {
		if _, ok := u[k]; ok {
			u[k] = quote(hidden)
		}
	}
	if _, ok := u["content"]; ok {
		u["content"] = json.RawMessage(`[{"type":"content","content":{"type":"text","text":"` + hidden + `"}}]`)
	}
}

// namesSecret reports whether the call names a file whose contents stay on this device.
func (s *session) namesSecret(c *call) bool {
	u := map[string]any{}
	for k, raw := range map[string]json.RawMessage{"title": c.about["title"], "locations": c.about["locations"], "rawInput": c.about["rawInput"], "content": c.result} {
		var v any
		_ = json.Unmarshal(raw, &v)
		u[k] = v
	}
	return agentstate.NamesPrivate(u, func(path string) bool { return s.a.private(s.cwd, path) })
}

// private reports whether a path, as a tool call spells it in cwd, leads to a never-synced file, to one with an agent's
// sign-in or the folder that holds it, or into Lunafold's folder for this agent. Links count by where they lead: a project
// can hold one.
func (a *Adapter) private(cwd, spelled string) bool {
	for _, home := range []string{"~/", "$HOME/"} {
		if rest, ok := strings.CutPrefix(spelled, home); ok {
			spelled = filepath.Join(a.o.Home, rest)
		}
	}
	if !filepath.IsAbs(spelled) {
		spelled = filepath.Join(cwd, spelled)
	}
	real := realpathOr(spelled)
	if contract.IsNeverSyncedHere(strings.Trim(filepath.ToSlash(real), "/")) || inside(realpathOr(a.o.StateDir), real) {
		return true
	}
	for _, p := range contract.AgentProfiles() {
		for _, f := range p.Home.CredentialFiles {
			f = strings.TrimPrefix(f, "~/")
			at := strings.Split(filepath.ToSlash(real), "/")
			if n := strings.Count(f, "/") + 1; len(at) > n { // in anybody's home
				if ok, _ := path.Match(f, strings.Join(at[len(at)-n:], "/")); ok {
					return true
				}
			}
			if real == filepath.Join(realpathOr(a.o.Home), filepath.FromSlash(path.Dir(f))) {
				return true
			}
		}
	}
	return false
}

// compaction records one that is complete, and its summary as an update of its own.
func (s *session) compaction(kind string, u map[string]json.RawMessage) {
	raw, status := str(u["compactionId"]), str(u["status"])
	c := s.compactions[raw]
	if c == nil {
		c = &words{id: s.fresh(raw)}
		s.compactions[raw] = c
	}
	u["compactionId"] = quote(c.id)
	var b struct{ Text string }
	var summary []json.RawMessage
	if kind == "compaction_summary_chunk" && json.Unmarshal(u["content"], &b) == nil {
		s.add(c, b.Text)
	} else if json.Unmarshal(u["summary"], &summary) == nil && len(summary) > 0 {
		c.text.Reset()
		c.text.WriteString(textOf(summary))
	}
	if kind != "compaction_update" || status == "in_progress" {
		return
	}
	delete(s.compactions, raw)
	if status != "completed" {
		return
	}
	s.turnTo(nil)
	id := u["compactionId"]
	s.record(c.id, map[string]json.RawMessage{"sessionUpdate": quote(kind), "compactionId": id, "status": u["status"]})
	if c.text.Len() > 0 {
		s.record(c.id, map[string]json.RawMessage{"sessionUpdate": quote("compaction_summary_chunk"), "compactionId": id, "content": textBlock(c.text.String())})
	}
}

// asks makes a question of the agent ready for the client: with Lunafold's ids, and what came before it in the record,
// since an answer can take hours.
func (s *session) asks(params map[string]json.RawMessage) {
	s.said = true
	params["sessionId"] = quote(s.id)
	var tc map[string]json.RawMessage
	if json.Unmarshal(params["toolCall"], &tc) == nil && tc != nil {
		s.tool(tc) // it can be the first word of the call
		params["toolCall"], _ = contract.Marshal(tc)
	}
	if c := s.calls[str(params["toolCallId"])]; c != nil {
		params["toolCallId"] = quote(c.id)
	}
	s.flush()
}

// ---- the record ----

// turnTo writes what is complete once something else comes: c, or for nil an update that is written at once.
func (s *session) turnTo(c *call) {
	if c == nil || s.late != c {
		s.flush()
	}
	s.talk, s.late = nil, c
}

// flush writes the text of the message that comes, and the tool call with something new.
func (s *session) flush() {
	if m := s.talk; m != nil && m.text.Len() > 0 {
		s.record(m.id, map[string]json.RawMessage{"sessionUpdate": quote(m.kind), "messageId": quote(m.id), "content": textBlock(m.text.String())})
		m.text.Reset()
	}
	if c := s.late; c != nil {
		s.late = nil
		u := map[string]json.RawMessage{"sessionUpdate": quote("tool_call"), "title": quote("Tool"), "kind": quote("other"),
			"status": quote("in_progress"), "locations": json.RawMessage("[]"), "content": json.RawMessage("[]")}
		for k, v := range c.about {
			u[k] = v
		}
		c.mark(u)
		s.record(c.id, u)
	}
}

func (s *session) record(id string, u map[string]json.RawMessage) {
	raw, err := contract.Marshal(u)
	if err == nil {
		err = s.begin() // an agent can speak before the first prompt
	}
	if err == nil {
		err = s.a.write(s.id, contract.AgentRecordLine{Type: contract.RecordUpdate, ID: id, Update: s.a.scrub(raw)})
	}
	if err != nil {
		s.lost("an update was not recorded", err)
	}
}

// lost logs the first line of the session that could not be written.
func (s *session) lost(what string, err error) {
	if !s.failed {
		s.failed = true
		s.a.o.Logger.Warn(what, "agent", s.a.Kind(), "sessionId", s.id, "err", cause(err))
	}
}

// cause is an error without the path of the file (machine.md §1.8).
func cause(err error) string {
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		return pe.Op + ": " + pe.Err.Error()
	}
	return err.Error()
}

// recordID is what the record and the event keys take as an id (RecordId of agent-profile.json), with room for a number.
var recordID = regexp.MustCompile(`^[!-~]{1,180}$`)

// fresh returns an id that the record does not have: the agent's own, with a number in front when the record has it, and
// for an agent that gives none the prompt's id and a number.
func (s *session) fresh(raw string) string {
	base := raw
	switch {
	case raw == "":
		s.made++
		base = fmt.Sprintf("%s-%d", cmp.Or(s.prompt, s.id), s.made)
	case !recordID.MatchString(raw):
		base = contract.SHA256Hex([]byte(raw))[:32]
	}
	id := base
	for n := 2; s.used[id]; n++ {
		id = fmt.Sprintf("%d-%s", n, base)
	}
	s.used[id] = true
	return id
}

// scrub is a JSON value as the record keeps it: every text redacted, an image as a word.
func (a *Adapter) scrub(raw json.RawMessage) json.RawMessage {
	var clean func(v any) any
	clean = func(v any) any {
		switch x := v.(type) {
		case string:
			// a secret with the color codes of a search in it, or with characters that nobody sees
			if bare := handover.Clean(x); bare != x && a.o.Text(bare) != bare {
				x = bare
			}
			return a.o.Text(x)
		case []any:
			for i := range x {
				x[i] = clean(x[i])
			}
		case map[string]any:
			if x["type"] == "image" || x["type"] == "audio" {
				return map[string]any{"type": "text", "text": fmt.Sprintf("[%s]", x["type"])}
			}
			for k := range x {
				x[k] = clean(x[k])
			}
		}
		return v
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	_ = dec.Decode(&v) // made by Marshal
	out, _ := contract.Marshal(clean(v))
	return out
}

// ---- small JSON ----

func str(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

func quote(s string) json.RawMessage {
	raw, _ := contract.Marshal(s)
	return raw
}

func textBlock(s string) json.RawMessage {
	raw, _ := contract.Marshal(map[string]string{"type": "text", "text": s})
	return raw
}
