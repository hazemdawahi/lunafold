package values

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
)

// hub is the router of values.md §4 to §6 and §12 in memory: names, sealed copies, and what was given. It has the signed list of
// machines too, made anew from devices, grants and none: what each machine of these tests knows of the others.
type hub struct {
	mu      sync.Mutex
	devices []contract.Device
	files   []contract.ValuesFile
	sealed  map[copyOf]string
	texts   map[copyOf]contract.Signed // the copies as they were signed
	took    map[copyOf]int             // how many copies were stored
	grants  []grant
	none    map[string]bool       // the computers that may have no values
	code    [2]string             // the private and the public half of the recovery code's seal key
	lists   []map[string][]string // what each question had with it
	given   map[copyOf]bool
	yeses   []contract.ValuesYes
	puts    []contract.PutValuesFileRequest
	asks    int
	fetches int
	err     error                     // the answer to everything
	away    map[string]error          // the answer to who fetches the file of this name
	first   func()                    // runs once, before the next PutValuesFile
	asked   func()                    // runs whenever a machine asks
	mine    contract.MyValuesResponse // Asks and Waiting of the answer to a machine
	again   map[contract.ValuesFileRef]int64
	edited  map[contract.ValuesFileRef]int64 // of the names
	now     func() time.Time
	// computers are the owner's (values.md §10). ended are the files of which a computer has to hear that another project is at
	// their place.
	computers []contract.ValuesComputer
	ended     map[copyOf]bool
	in        map[copyOf]inFile // of the computers in ValuesFile.On
	unheard   error             // the answer to who says what is in his files
}

type copyOf struct {
	contract.ValuesFileRef
	to string
}

func newHub() *hub {
	private, public, err := contract.NewSealKey()
	if err != nil {
		panic(err)
	}
	return &hub{code: [2]string{private, public}, texts: map[copyOf]contract.Signed{}, took: map[copyOf]int{}, none: map[string]bool{}, sealed: map[copyOf]string{}, given: map[copyOf]bool{}, edited: map[contract.ValuesFileRef]int64{}, ended: map[copyOf]bool{}, in: map[copyOf]inFile{}, now: time.Now}
}

// grant is a yes of the owner's: a server ("*": all) may have the values of a project ("*": all).
type grant struct{ root, device string }

// list is the list of machines of now. Whoever locks the hub calls it.
func (h *hub) list() contract.MachineList {
	l := contract.MachineList{N: 1, Recovery: contract.RecoveryKeys{Seal: h.code[1]}}
	for _, d := range h.devices {
		if d.RevokedAt != nil {
			continue
		}
		m := contract.Machine{ID: d.DeviceID, Name: d.Name, Kind: contract.KindComputer, Seal: d.SealKey, Values: contract.ValuesScope{All: !h.none[d.DeviceID]}}
		if d.Kind == contract.DeviceMachine {
			m.Kind, m.Files, m.Values = contract.KindServer, contract.FilesAll, contract.ValuesScope{}
			for _, g := range h.grants {
				if g.device != "*" && g.device != d.DeviceID {
					continue
				}
				if g.root == "*" {
					m.Values = contract.ValuesScope{All: true}
					break
				}
				m.Values.Only = append(m.Values.Only, contract.ValuesProject{SpaceID: spc, Root: g.root})
			}
		}
		l.Machines = append(l.Machines, m)
	}
	return l
}

// on finds a machine of the list.
func (h *hub) machine(id string) (contract.Machine, bool) {
	l := h.list()
	i := slices.IndexFunc(l.Machines, func(m contract.Machine) bool { return m.ID == id })
	if i < 0 {
		return contract.Machine{}, false
	}
	return l.Machines[i], true
}

// may reports whether a machine may have a project's values now.
func (h *hub) may(id string, p contract.ValuesProject) bool {
	m, ok := h.machine(id)
	return ok && may(m, p)
}

// book is the Book of one device of these tests: the list is always the newest one, and a signature is a hash that only this file
// makes. attack_test.go has the real ones.
type book struct {
	h  *hub
	id string
}

func (b book) Me() string {
	b.h.mu.Lock()
	defer b.h.mu.Unlock()
	if _, ok := b.h.machine(b.id); !ok {
		return ""
	}
	return b.id
}

func (b book) Workspace() string { return trustDep }

func (b book) Removed() bool {
	b.h.mu.Lock()
	defer b.h.mu.Unlock()
	_, ok := b.h.machine(b.id)
	return !ok && slices.ContainsFunc(b.h.devices, func(d contract.Device) bool { return d.DeviceID == b.id })
}

func (b book) List() contract.MachineList {
	b.h.mu.Lock()
	defer b.h.mu.Unlock()
	return b.h.list()
}

func (b book) Fresh(context.Context) error { return nil }

func (b book) Sign(purpose contract.SignedPurpose, text string) (contract.Signed, error) {
	return signedBy(b.id, purpose, text), nil
}

func (b book) Check(purpose contract.SignedPurpose, s contract.Signed) (contract.Machine, error) {
	b.h.mu.Lock()
	defer b.h.mu.Unlock()
	m, ok := b.h.machine(s.By)
	if !ok || s.Sig != signedBy(s.By, purpose, s.Text).Sig {
		return contract.Machine{}, errors.New("not signed by a machine of the list")
	}
	return m, nil
}

func (b book) CheckLeft(purpose contract.SignedPurpose, s contract.Signed, ids []string) (contract.Machine, error) {
	b.h.mu.Lock()
	defer b.h.mu.Unlock()
	for _, d := range b.h.devices {
		if d.DeviceID == s.By && d.RevokedAt != nil && slices.Contains(ids, s.By) && s.Sig == signedBy(s.By, purpose, s.Text).Sig {
			return contract.Machine{ID: d.DeviceID, Name: d.Name, Kind: contract.KindComputer}, nil
		}
	}
	return contract.Machine{}, errors.New("not signed by a machine that left the list")
}

func (b book) Since(int64, string) []contract.TakenList {
	b.h.mu.Lock()
	defer b.h.mu.Unlock()
	var all contract.MachineList
	for _, d := range b.h.devices {
		all.Machines = append(all.Machines, contract.Machine{ID: d.DeviceID, Name: d.Name})
	}
	return []contract.TakenList{{MachineList: all}}
}

func signedBy(id string, purpose contract.SignedPurpose, text string) contract.Signed {
	return contract.Signed{SignedHead: contract.SignedHead{Format: contract.SignedFormat, By: id, List: 1}, With: contract.WithDay, Text: text,
		Sig: sumOf([]byte(id + "\x00" + string(purpose) + "\x00" + text))}
}

// textOf is what a copy says.
func textOf(s *contract.Signed) (t contract.ValuesText) {
	if s != nil {
		_ = json.Unmarshal([]byte(s.Text), &t)
	}
	return t
}

// inFile is what a computer has in its file: the names now, nil when it is gone or nobody knows them, those that it had before,
// when it got its text, and when it said that the file stays there as it is, 0 for never.
type inFile struct {
	names, past []string
	own, asIs   int64
}

// has is all that the router knows of a file on one computer (values.md §10.5).
type has struct {
	contract.ValuesOn
	inFile
}

// brings and missing are the router's half of there.
func (o has) brings(more bool, when int64) bool {
	return o.Edited == nil || when <= o.At && (more || when > *o.Edited+contract.ValuesLookIntervalMs)
}

func (o has) missing(names []string) []string {
	if o.names == nil || o.asIs > 0 || len(o.names) >= contract.ValueNamesMax {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool { return slices.Contains(o.names, n) || slices.Contains(o.past, n) })
}

// on is who has a file, and names are those in it anywhere, without what the latest edit took out.
func (h *hub) on(f contract.ValuesFile) (all []has, names []string) {
	for _, o := range f.On {
		all = append(all, has{o, h.in[copyOf{f.ValuesFileRef, o.DeviceID}]})
	}
	removed := slices.ContainsFunc(h.devices, func(d contract.Device) bool { return d.DeviceID == f.By && d.RevokedAt != nil })
	if (len(f.Names) > 0 || f.Left != "") && onOf(f, f.By) == nil && !removed {
		o := has{contract.ValuesOn{DeviceID: f.By, At: f.At, Edited: cmp.Or(f.Edited, &f.At)}, inFile{own: *cmp.Or(f.Edited, &f.At)}}
		if f.Left == "" {
			o.names = f.Names
		}
		all = append(all, o)
	}
	var out []string
	for _, o := range all {
		if names = append(names, o.names...); o.DeviceID == f.By {
			out = o.past
		}
	}
	slices.Sort(names)
	return all, slices.DeleteFunc(slices.Compact(names), func(n string) bool { return slices.Contains(out, n) })
}

// shown is a file as GET /v1/values has it.
func (h *hub) shown(f contract.ValuesFile) contract.ValuesFile {
	all, names := h.on(f)
	f.Copies = slices.Clone(f.Copies)
	if len(f.On) == 0 {
		return f // nobody has it but the one whose names those are
	}
	f.On = nil
	for _, o := range all {
		o.Lacks, o.AsIs = o.missing(names), o.asIs > 0
		f.On = append(f.On, o.ValuesOn)
	}
	return f
}

// says keeps what a computer said of its file. compared is when the copy was edited that it compared that with, nil for none.
// file: the file's own entry says the same from now on.
func (h *hub) says(f *contract.ValuesFile, id string, now inFile, compared *int64, file bool) {
	all, _ := h.on(*f)
	others := slices.ContainsFunc(all, func(o has) bool { return o.DeviceID != id && o.names != nil })
	whole := compared != nil && *compared == now.own // the text of the copy, which replaced that of an earlier one
	took := compared != nil
	if compared == nil && (!others || now.names == nil) {
		compared = &now.own
	}
	is := has{contract.ValuesOn{DeviceID: id, At: h.now().UnixMilli(), Edited: compared}, now}
	if i := slices.IndexFunc(all, func(o has) bool { return o.DeviceID == id }); i >= 0 {
		was := all[i]
		if was.Edited != nil && (compared == nil || *was.Edited > *compared) {
			is.Edited = was.Edited
		}
		if was.Edited != nil || is.Edited == nil {
			is.At = was.At
		}
		if is.past = slices.Clone(was.past); !whole {
			is.past = append(is.past, was.names...)
		}
		is.past = slices.DeleteFunc(is.past, func(n string) bool { return slices.Contains(now.names, n) })
		if onOf(*f, id) != nil {
			is.own = max(is.own, was.own) // a merge is as new as its newest part (values.md §10.5)
		}
		switch {
		case now.asIs > 0 && was.names != nil: // they are in it as before (values.md §10.5)
			is.names, is.past, is.own = was.names, was.past, was.own
		case now.asIs == 0 && !took && now.own <= was.asIs:
			is.asIs = was.asIs
		}
	}
	f.On = slices.Clone(f.On)
	switch row := onOf(*f, id); {
	case row != nil:
		*row = is.ValuesOn
	case file && !others && len(is.past) == 0:
		return
	default:
		f.On = append(f.On, is.ValuesOn)
	}
	h.in[copyOf{f.ValuesFileRef, id}] = is.inFile
}

// from is the hub as one device sees it.
type from struct {
	*hub
	id string
}

func (h from) device() contract.Device {
	return h.devices[slices.IndexFunc(h.devices, func(d contract.Device) bool { return d.DeviceID == h.id })]
}

func (h from) Values(context.Context) (contract.ValuesView, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now().UnixMilli()
	view := contract.ValuesView{Yeses: slices.Clone(h.yeses), Now: &now}
	for _, f := range h.files {
		f = h.shown(f)
		for i, c := range f.Copies {
			if c.To == contract.ToRecovery {
				f.Copies[i].Was = textOf(ptr(h.texts[copyOf{f.ValuesFileRef, c.To}])).Was
			}
		}
		view.Files = append(view.Files, f)
	}
	view.Computers = slices.Clone(h.computers)
	return view, h.err
}

// apart reports whether a computer said that others can read there.
func (h *hub) apart(id string) bool {
	return slices.ContainsFunc(h.computers, func(c contract.ValuesComputer) bool { return c.DeviceID == id && c.Apart != "" })
}

// waits is how many copies of a file nobody took yet. One that was taken leaves its version behind.
func waits(f contract.ValuesFile) (n int) { // not that for the recovery code, which always waits
	for _, c := range f.Copies {
		if c.SealKey != nil && c.To != contract.ToRecovery {
			n++
		}
	}
	return n
}

func (h from) HaveValues(_ context.Context, req contract.ValuesHaveRequest) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := cmp.Or(h.err, h.unheard); err != nil {
		return err
	}
	for _, ref := range req.Ended {
		delete(h.ended, copyOf{ref, h.id})
	}
	now := h.now().UnixMilli()
	for _, here := range req.Files {
		i := slices.IndexFunc(h.files, func(f contract.ValuesFile) bool { return f.ValuesFileRef == here.ValuesFileRef })
		if i < 0 {
			continue
		}
		f, own, compared := &h.files[i], now, (*int64)(nil)
		if j := slices.IndexFunc(f.Copies, func(c contract.ValuesCopy) bool { return c.To == h.id }); here.Version != nil && j >= 0 {
			c := &f.Copies[j]
			if c.Version != *here.Version && c.SealKey != nil {
				continue // a newer one came since
			}
			if c.Version == *here.Version {
				edited := *cmp.Or(c.Edited, &c.At)
				c.SealKey, compared = nil, &edited
				delete(h.sealed, copyOf{f.ValuesFileRef, h.id})
			}
		}
		if here.Edited != nil {
			own = min(*here.Edited, now)
		}
		is := inFile{names: here.Names, own: own}
		if here.Version != nil && here.Names == nil {
			is.asIs = now
		}
		h.says(f, h.id, is, compared, false)
	}
	return nil
}

// moved is what the router does when the computer by moved the folder of a project away (values.md §5.4, §10.5).
func (h *hub) moved(root, by string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range h.files {
		f := &h.files[i]
		if f.Root != root {
			continue
		}
		f.Names, f.Left, f.On = []string{}, "", nil
		for j := range f.Copies {
			f.Copies[j].SealKey = nil
			delete(h.sealed, copyOf{f.ValuesFileRef, f.Copies[j].To})
		}
		for _, c := range h.computers {
			if c.DeviceID != by {
				h.ended[copyOf{f.ValuesFileRef, c.DeviceID}] = true
			}
		}
	}
}

func (h from) PutValuesFile(_ context.Context, req contract.PutValuesFileRequest) (contract.PutValuesFileResponse, error) {
	if f := h.first; f != nil {
		h.first = nil
		f()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := cmp.Or(h.err, h.unheard); err != nil {
		return contract.PutValuesFileResponse{}, err
	}
	req.Copies = slices.Clone(req.Copies)
	for i, c := range req.Copies {
		t := textOf(c.Signed)
		req.Copies[i] = contract.SealedCopy{To: t.To, Version: t.Version, Replaces: c.Replaces, Sealed: t.Sealed, Signed: c.Signed}
		if t.ValuesFileRef != req.ValuesFileRef || c.Signed.By != h.id {
			return contract.PutValuesFileResponse{}, contract.NewError(contract.CodeInvalidRequest, "a copy of something else")
		}
		if c := req.Copies[i]; t.Was != "" { // values.md §12.6: only the signature is another one
			at := copyOf{req.ValuesFileRef, t.To}
			if held := textOf(ptr(h.texts[at])); held.Version != t.Version || held.Version != c.Replaces {
				return contract.PutValuesFileResponse{Copies: []contract.CopyResult{{To: t.To, Status: contract.CopyStale, Version: held.Version}}}, nil
			}
			h.texts[at] = *c.Signed
			for _, f := range h.files {
				for j := range f.Copies {
					if f.ValuesFileRef == req.ValuesFileRef && f.Copies[j].To == t.To {
						f.Copies[j].By = h.id
					}
				}
			}
			return contract.PutValuesFileResponse{Copies: []contract.CopyResult{{To: t.To, Status: contract.CopyStored, Version: t.Version}}}, nil
		}
	}
	h.puts = append(h.puts, req)
	i := slices.IndexFunc(h.files, func(f contract.ValuesFile) bool { return f.ValuesFileRef == req.ValuesFileRef })
	if i < 0 {
		i = len(h.files)
		h.files = append(h.files, contract.ValuesFile{ValuesFileRef: req.ValuesFileRef})
	}
	now, edited := h.now().UnixMilli(), req.Edited
	if edited != nil && *edited > now {
		edited = &now
	}
	when := now // of an older computer
	if edited != nil {
		when = *edited
	}
	f, res, stored := &h.files[i], contract.PutValuesFileResponse{}, len(req.Copies) == 0
	all, _ := h.on(*f)
	for _, c := range req.Copies {
		j := slices.IndexFunc(f.Copies, func(v contract.ValuesCopy) bool { return v.To == c.To })
		if j < 0 {
			j = len(f.Copies)
			f.Copies = append(f.Copies, contract.ValuesCopy{To: c.To})
		}
		held, status := &f.Copies[j], contract.CopyStale
		follows := held.SealKey != nil && held.By == h.id // what still waits is as the file that it is of
		switch {
		case c.To == h.id || c.To != contract.ToRecovery && (!h.may(c.To, req.ValuesProject) || h.apart(c.To)):
			status = contract.CopyNoKey
		case !follows && slices.ContainsFunc(all, func(o has) bool { return o.DeviceID == c.To && !o.brings(len(o.missing(req.Names)) > 0, when) }): // it has it
		case c.Replaces == held.Version && c.Version > held.Version:
			key := h.code[1]
			if m, ok := h.machine(c.To); ok {
				key = m.Seal
			}
			*held, status, stored = contract.ValuesCopy{To: c.To, Version: c.Version, SealKey: &key, By: h.id, At: now, Edited: edited}, contract.CopyStored, true
			at := copyOf{req.ValuesFileRef, c.To}
			h.sealed[at], h.texts[at] = c.Sealed, *c.Signed
			h.took[at]++
		}
		res.Copies = append(res.Copies, contract.CopyResult{To: c.To, Status: status, Version: held.Version})
	}
	// Another computer's names stand when its edit is later, and one without the file says nothing of the one there (values.md
	// §4.2).
	was := f.By
	// One edit that is sent again, also by a computer that took the whole text, can have a time that is a little off.
	again := edited != nil && f.Edited != nil && slices.Equal(f.Names, req.Names) && max(*f.Edited-*edited, *edited-*f.Edited) <= contract.ValuesLookIntervalMs
	none := len(req.Names) == 0 && (req.Left != "" || edited != nil)
	stands := was != "" && was != h.id && (none && (len(f.Names) > 0 || f.Left != "") || !none && len(f.Names) > 0 && (again || h.edited[req.ValuesFileRef] > when))
	same := was == h.id && again && f.Left == req.Left
	if is := (inFile{own: when}); stored {
		if len(req.Names)+len(req.Copies) > 0 {
			is.names = append([]string{}, req.Names...)
		}
		if is.names != nil || req.Left != "" || slices.ContainsFunc(all, func(o has) bool { return o.DeviceID == h.id }) {
			h.says(f, h.id, is, nil, !stands && (same || was != h.id)) // an edit moves the time of the file's own entry
		}
		if !stands && !same {
			if i := slices.IndexFunc(all, func(o has) bool { return o.DeviceID == was }); i >= 0 && was != h.id && onOf(*f, was) == nil {
				f.On, h.in[copyOf{f.ValuesFileRef, was}] = append(f.On, all[i].ValuesOn), all[i].inFile // it still has its file
			}
			f.Names, f.By, f.At, f.Edited, f.Left, h.edited[req.ValuesFileRef] = req.Names, h.id, now, edited, req.Left, when
		}
	}
	if was == h.id && (req.Left == "" || req.Left == envfile.WhyTracked) && len(req.Names)+len(req.Copies) == 0 { // gone from the one that sent it
		for j, c := range f.Copies {
			if c.To != contract.ToRecovery && !slices.ContainsFunc(h.devices, func(d contract.Device) bool { return d.DeviceID == c.To && d.Kind == contract.DeviceMachine }) {
				f.Copies[j].SealKey = nil
				delete(h.sealed, copyOf{req.ValuesFileRef, c.To})
			}
		}
	}
	return res, nil
}

func (h from) MyValues(_ context.Context, lists map[string][]string) (contract.MyValuesResponse, error) {
	h.mu.Lock()
	h.asks++
	h.lists = append(h.lists, lists)
	asked := h.asked
	h.mu.Unlock()
	if asked != nil { // not under the lock: the list of this fake stands behind it too, and a server reads that from its disk
		asked()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return contract.MyValuesResponse{}, h.err
	}
	res := contract.MyValuesResponse{Yeses: slices.Clone(h.yeses), Asks: slices.Clone(h.mine.Asks), Waiting: h.mine.Waiting}
	for _, f := range h.files {
		for _, c := range f.Copies {
			switch {
			case c.To != h.id || c.SealKey == nil || *c.SealKey != h.device().SealKey:
			case h.may(h.id, f.ValuesProject) && !h.apart(h.id):
				mine := contract.MyValuesFile{ValuesFileRef: f.ValuesFileRef, Version: c.Version}
				if at, is := h.again[f.ValuesFileRef]; is {
					mine.Again = &at
				}
				res.Files = append(res.Files, mine)
			case h.given[copyOf{f.ValuesFileRef, h.id}]:
				res.Ended = append(res.Ended, f.ValuesFileRef)
			}
		}
		if h.ended[copyOf{f.ValuesFileRef, h.id}] {
			res.Ended = append(res.Ended, f.ValuesFileRef)
		}
	}
	return res, nil
}

func (h from) MyValuesCopy(_ context.Context, ref contract.ValuesFileRef) (contract.MyValuesCopy, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fetches++
	if err := h.away[ref.Name]; err != nil {
		return contract.MyValuesCopy{}, err
	}
	for _, f := range h.files {
		for _, c := range f.Copies {
			if at := (copyOf{ref, h.id}); h.err == nil && f.ValuesFileRef == ref && c.To == h.id && h.may(h.id, f.ValuesProject) && !h.apart(h.id) {
				h.given[at] = true
				s := h.texts[at]
				if t := textOf(&s); t.Sealed != h.sealed[at] || t.Version != c.Version { // a test put another one there
					t.To, t.ValuesFileRef, t.Version, t.Sealed = h.id, ref, c.Version, h.sealed[at]
					text, _ := contract.Marshal(t)
					s = signedBy(cmp.Or(s.By, c.By), contract.PurposeValues, string(text))
				}
				return contract.MyValuesCopy{Version: c.Version, Sealed: h.sealed[at], Signed: &s}, nil
			}
		}
	}
	return contract.MyValuesCopy{}, contract.NewError(contract.CodeNotFound, "no such copy")
}

// RecoveryValues gives two copies at a time, in the order of their places.
func (h from) RecoveryValues(_ context.Context, after string) (out contract.RecoveryCopies, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	places := map[string]contract.Signed{}
	for at, s := range h.texts {
		if at.to == contract.ToRecovery {
			places[at.Root+"/"+at.Name] = s
		}
	}
	out.Copies = []contract.Signed{}
	for _, at := range slices.Sorted(maps.Keys(places)) {
		if at <= after {
			continue
		}
		if len(out.Copies) == 2 {
			return out, h.err
		}
		if out.Copies = append(out.Copies, places[at]); len(out.Copies) == 2 {
			out.Next = at
		}
	}
	out.Next = ""
	return out, h.err
}

func ptr[T any](v T) *T { return &v }

const trustDep = "dep_01m1kd33y8hkhye7qrcdejqwks"

const spc = "spc_01m1kd33y8hkhye7qrcdejqwks"

// allow is the owner's yes for a project ("*": all) on a machine ("*": all); it returns how he takes it back.
func (h *hub) allow(root, device string) (takeBack func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := contract.ValuesYesStatement{Lunafold: "values-yes", V: 1, DeploymentID: trustDep, PasskeyID: "psk_1", At: 1, Nonce: "n" + root + device}
	if root != "*" {
		s.Project = &contract.ValuesProject{SpaceID: spc, Root: root}
	}
	for _, d := range h.devices {
		if d.SealKey != "" && (device == "*" || d.DeviceID == device) {
			s.Keys = append(s.Keys, contract.YesKey{DeviceID: d.DeviceID, SealKey: d.SealKey})
		}
	}
	if device != "*" {
		s.DeviceID = &device
	}
	y := contract.ValuesYes{YesID: "yes_" + s.Nonce, Statement: s.Text()}
	h.yeses = append(h.yeses, y)
	g := grant{root, device}
	h.grants = append(h.grants, g)
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.grants = slices.DeleteFunc(h.grants, func(o grant) bool { return o == g })
		h.yeses = slices.DeleteFunc(h.yeses, func(o contract.ValuesYes) bool { return o == y })
	}
}

// server is a machine with one space, and what it logged.
type server struct {
	*Machine
	hub   *hub
	id    string
	space string // the space's folder
	logs  *bytes.Buffer
	// secrets is what it was told to keep out of chats last.
	secrets atomic.Pointer[[]string]
	clock   contract.Clock
}

// newServer connects a machine. Every value in these tests has "s3cret" in it, so that no log line may.
func newServer(t *testing.T, h *hub, id string) *server {
	t.Helper()
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &server{hub: h, id: id, space: filepath.Join(top, "work", "dev"), logs: &bytes.Buffer{}, clock: contract.SystemClock}
	if err := os.MkdirAll(filepath.Join(top, "state", "values"), 0o700); err != nil {
		t.Fatal(err)
	}
	s.mkdir(t, "shop")
	s.restart(filepath.Join(top, "state", "values"))
	h.mu.Lock()
	h.devices = append(h.devices, contract.Device{DeviceID: id, Kind: contract.DeviceMachine, Name: id, SealKey: s.PublicKey()})
	h.mu.Unlock()
	t.Cleanup(func() {
		if strings.Contains(s.logs.String(), "s3cret") {
			t.Errorf("a value stands in the log:\n%s", s.logs)
		}
		if t.Failed() {
			t.Logf("%s logged:\n%s", id, s.logs)
		}
	})
	return s
}

// restart is a new process on the same disk.
func (s *server) restart(dir string) {
	s.Machine = NewMachine(MachineDeps{Dir: dir, API: from{s.hub, s.id}, Book: book{s.hub, s.id}, Clock: s.clock,
		Secrets: func(values []string) { s.secrets.Store(&values) },
		Spaces:  func() []contract.LocalSpace { return []contract.LocalSpace{{SpaceID: spc, Path: s.space, Name: "dev"}} },
		Logger:  slog.New(slog.NewTextHandler(s.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	s.PublicKey() // as its hello does
}

func (s *server) mkdir(t *testing.T, rel string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(s.space, rel), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (s *server) ask(t *testing.T) {
	t.Helper()
	if err := s.Pass(t.Context(), true); err != nil {
		t.Fatal(err)
	}
}

// look is a pass without the router.
func (s *server) look(t *testing.T) {
	t.Helper()
	if err := s.Pass(t.Context(), false); err != nil {
		t.Fatal(err)
	}
}

// has checks a file of the space; "-" is none.
func (s *server) has(t *testing.T, what, rel, want string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.space, rel))
	got := string(data)
	if os.IsNotExist(err) {
		got = "-"
	} else if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("%s: %s is %.300q, want %.300q", what, rel, got, want)
	}
}

// put is a program of the server that wrote the file a minute ago, an empty one just now.
func (s *server) put(t *testing.T, rel, text string) {
	t.Helper()
	p, at := filepath.Join(s.space, rel), time.Now()
	if text != "" {
		at = at.Add(-time.Minute)
	}
	if err := errors.Join(os.WriteFile(p, []byte(text), 0o600), os.Chtimes(p, at, at)); err != nil {
		t.Fatal(err)
	}
}

func fileRef(root, name string) contract.ValuesFileRef {
	return contract.ValuesFileRef{ValuesProject: contract.ValuesProject{SpaceID: spc, Root: root}, Name: name}
}

// seal puts the next copy of a file for a machine at the hub, as an older computer does.
func (h *hub) seal(t *testing.T, to string, ref contract.ValuesFileRef, text string) {
	t.Helper()
	h.sealOf(t, to, ref, text, nil)
}

// sealOf does so for a file that got its text at that time.
func (h *hub) sealOf(t *testing.T, to string, ref contract.ValuesFileRef, text string, edited *int64) {
	t.Helper()
	version := int64(1)
	for _, f := range h.files {
		for _, c := range f.Copies {
			if f.ValuesFileRef == ref && c.To == to {
				version = c.Version + 1
			}
		}
	}
	h.joined("dev_mac")
	m, _ := h.machine(to)
	sealed, err := contract.Seal(m.Seal, contract.EnvSealContext(trustDep, to, ref, version), []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	signed := contract.ValuesText{To: to, ValuesFileRef: ref, Version: version, Edited: h.now().UnixMilli(), Sealed: sealed}
	if edited != nil {
		signed.Edited = *edited
	}
	said, err := contract.Marshal(signed)
	if err != nil {
		t.Fatal(err)
	}
	by := signedBy("dev_mac", contract.PurposeValues, string(said))
	res, err := from{h, "dev_mac"}.PutValuesFile(t.Context(), contract.PutValuesFileRequest{ValuesFileRef: ref, Names: []string{}, Edited: edited,
		Copies: []contract.SealedCopy{{Signed: &by, Replaces: version - 1}}})
	if err != nil || res.Copies[0].Status != contract.CopyStored {
		t.Fatalf("stored %+v %v", res, err)
	}
}

// joined puts a computer on the list, unless it is there.
func (h *hub) joined(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !slices.ContainsFunc(h.devices, func(d contract.Device) bool { return d.DeviceID == id }) {
		h.devices = append(h.devices, contract.Device{DeviceID: id, Kind: contract.DeviceLaptop, Name: id, SealKey: h.code[1]})
	}
}
