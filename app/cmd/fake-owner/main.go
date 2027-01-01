// Command fake-owner puts machines into the signed list of a hub in the end to end tests (contracts/trust.md §14 to §17,
// docs/integration/harness.md), as their owner does with a yes for each of them: here it is the recovery code that signs,
// which it makes with the first list. Every machine gets its own keys, a computer also one for a yes that the test's password
// opens. From then on all of it is real: the programs sign, check and ask by these files. It reads one JSON object, and
// answers with one.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/routerapi"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/yes"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
)

type asks struct {
	Hub       string              `json:"hub"`
	CAFile    string              `json:"caFile"`
	Token     string              `json:"token"` // of a computer that the hub knows
	Workspace string              `json:"workspace"`
	Space     contract.ListSpace  `json:"space"`
	Code      string              `json:"code"` // "": this is the first list, and the code is made
	Password  string              `json:"password"`
	Machines  []machine           `json:"machines"`
	Remove    string              `json:"remove"` // the id of a machine that the next list leaves out
	Sign      *text               `json:"sign"`   // nothing but this: what the program of one machine would sign
	Change    *change             `json:"change"` // nothing but this: a change of a file, as that program signs it
	keys      signing.RecoveryKey // of Code
	api       *routerapi.Client   // with Token
	disks     []*signing.Disk     // one for each of Machines
}

type text struct {
	State   string                 `json:"state"` // the machine's state folder
	Purpose contract.SignedPurpose `json:"purpose"`
	Text    string                 `json:"text"`
	// Password: his yes to the text (trust.md §5.1), by the key that this password opens. "": what the program signs by itself.
	Password string `json:"password"`
}

func (s text) signed(ctx context.Context) (contract.Signed, error) {
	d := signing.Open(s.State)
	if s.Password == "" {
		return d.Sign(s.Purpose, s.Text)
	}
	a := yes.Open(yes.Config{Dir: signing.Dir(s.State), Book: d, GOOS: "linux", Getenv: func(string) string { return "" }, TTY: typed("1\n" + s.Password + "\n")})
	defer a.Close()
	return a.Yes(ctx, s.Purpose, s.Text)
}

// typed is a terminal where the owner types these lines.
func typed(lines string) func() (*yes.Terminal, error) {
	return func() (*yes.Terminal, error) {
		return yes.NewTerminal(strings.NewReader(lines), io.Discard, func() (func(), error) { return func() {}, nil }, func() {}), nil
	}
}

type change struct {
	State  string         `json:"state"`
	NS     string         `json:"ns"`
	Entry  contract.Entry `json:"entry"`  // what the change makes of its path
	Before int64          `json:"before"` // the stamp of what is there, 0 for nothing
}

type machine struct {
	ID     string               `json:"id"` // "": a new one. With a Code it is on the list already, and only Files is set anew
	Name   string               `json:"name"`
	Kind   contract.MachineKind `json:"kind"`
	State  string               `json:"state"`            // its state folder
	Folder string               `json:"folder,omitempty"` // a computer's linked folder
	Files  bool                 `json:"files"`            // a server's yes to the whole folder
	Apart  bool                 `json:"apart"`            // a computer that somebody else manages: it gets no .env values
	Token  string               `json:"token"`            // answered for a new one: by its key
}

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "fake-owner:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	var in asks
	if err := json.NewDecoder(os.Stdin).Decode(&in); err != nil {
		return err
	}
	if s := in.Sign; s != nil {
		signed, err := s.signed(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(signed)
	}
	if c := in.Change; c != nil {
		signed, err := signing.Open(c.State).SignChange(c.NS, c.Entry, c.Before)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(signed)
	}
	pem, err := os.ReadFile(in.CAFile)
	if err != nil {
		return err
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(pem)
	in.api = (&routerapi.Client{BaseURL: in.Hub, UserAgent: "lunafold-test",
		HTTP: &http.Client{Timeout: time.Minute, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}}}).WithToken(in.Token)
	first := in.Code == ""
	code := signing.NewCode()
	if !first {
		if code, err = signing.ParseCode(in.Code); err != nil {
			return err
		}
	}
	in.Code = code.Text()
	if in.keys, err = code.Keys(in.Workspace); err != nil {
		return err
	}
	lines, fresh := make([]contract.Machine, len(in.Machines)), make([]bool, len(in.Machines))
	for i := range in.Machines {
		if fresh[i] = in.Machines[i].ID == ""; !first && !fresh[i] {
			lines[i] = contract.Machine{ID: in.Machines[i].ID, Files: filesOf(in.Machines[i])}
			in.disks = append(in.disks, nil)
			continue
		}
		if lines[i], err = in.line(ctx, &in.Machines[i]); err != nil {
			return err
		}
	}
	list, err := in.send(ctx, first, lines)
	if err != nil {
		return err
	}
	hub, err := url.Parse(in.Hub)
	if err != nil {
		return err
	}
	for i, d := range in.disks {
		if d == nil {
			continue // it hears of the new list as every machine does
		}
		if err := d.Begin(in.Workspace, list); err != nil {
			return err
		}
		if !fresh[i] {
			continue // the hub's own setup gave it one
		}
		if in.Machines[i].Token, err = signing.Token(ctx, in.api, d, hub.Host, time.Now().UnixMilli()); err != nil {
			return err
		}
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"code": in.Code, "machines": in.Machines})
}

// line makes the keys of one machine, and what the list says of it.
func (in *asks) line(ctx context.Context, m *machine) (contract.Machine, error) {
	now := time.Now()
	if m.ID == "" {
		m.ID = contract.NewID("dev_", now)
	}
	keys, err := signing.ServerKeys(m.State)
	if err != nil {
		return contract.Machine{}, err
	}
	in.disks = append(in.disks, signing.Open(m.State))
	l := contract.Machine{ID: m.ID, Name: m.Name, Kind: m.Kind, Since: now.UnixMilli(), Day: keys.Day(), Seal: keys.Seal()}
	if m.Kind == contract.KindServer {
		l.Values.Only = []contract.ValuesProject{}
		l.Files = filesOf(*m)
		return l, nil
	}
	if l.Folders, l.Values.All = map[string]string{in.Space.ID: m.Folder}, !m.Apart; m.Apart {
		l.Values.Only = []contract.ValuesProject{}
	}
	a := yes.Open(yes.Config{Dir: signing.Dir(m.State), GOOS: "linux", Getenv: func(string) string { return "" }, TTY: typed(in.Password + "\n" + in.Password + "\n")})
	defer a.Close()
	key, err := a.MakeKey(ctx, yes.Who{Workspace: in.Workspace, ID: m.ID, Name: m.Name})
	l.Yes = &key
	return l, err
}

func filesOf(m machine) string {
	if m.Files {
		return contract.FilesAll
	}
	return ""
}

// send signs the first list, or the next one, and gives it to the hub. Another computer can be faster: then once more.
func (in *asks) send(ctx context.Context, first bool, machines []contract.Machine) (contract.Signed, error) {
	if first {
		l, err := in.keys.SignFirst(in.Workspace, contract.MachineList{At: time.Now().UnixMilli(), Spaces: []contract.ListSpace{in.Space}, Machines: machines})
		if err != nil {
			return l, err
		}
		return l, in.api.PutList(ctx, l)
	}
	for tries := 0; ; tries++ {
		var last contract.Signed
		for more := true; more; {
			lists, m, err := in.api.Lists(ctx, last.List)
			if err != nil {
				return last, err
			}
			if more = m; len(lists) > 0 {
				last = lists[len(lists)-1]
			}
		}
		if last.List == 0 {
			return last, errors.New("the hub has no list")
		}
		l, err := in.keys.SignNext(in.Workspace, last, time.Now().UnixMilli(), func(l *contract.MachineList) {
			l.Machines = slices.DeleteFunc(l.Machines, func(o contract.Machine) bool { return o.ID == in.Remove })
			for _, m := range machines {
				if i := slices.IndexFunc(l.Machines, func(o contract.Machine) bool { return o.ID == m.ID }); i >= 0 {
					l.Machines[i].Files = m.Files
				} else {
					l.Machines = append(l.Machines, m)
				}
			}
		})
		if err != nil {
			return l, err
		}
		if err = in.api.PutList(ctx, l); err == nil || !contract.IsCode(err, contract.CodeConflict) || tries == 5 {
			return l, err
		}
	}
}
