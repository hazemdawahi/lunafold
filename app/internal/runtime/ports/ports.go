// Package ports finds the ports that the agents' programs listen on, with program and folder (machine.md §1.9), and
// connects forwarded connections to them (stream.md §12.3). The machine's own read of its sockets decides; names are
// labels.
package ports

import (
	"context"
	"log/slog"
	"net"
	"net/netip"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/internal/logsafe"
)

// Socket is a TCP socket that listens.
type Socket struct {
	Addr  netip.AddrPort
	UID   uint32
	Inode uint64
}

// Config configures a Watcher.
type Config struct {
	// UID is the user the agents run as.
	UID    uint32
	Spaces func() []contract.LocalSpace
	// Own is a program that is not listed: Lunafold's, where a test runs both ends on one computer. "": none.
	Own string
	// Report sends a device.status now, ahead of the regular one.
	Report func()
	Clock  contract.Clock
	Logger *slog.Logger
	// Read returns every listening socket; nil: from /proc, or from lsof on a system without it.
	Read func() ([]Socket, error)
	// Labels names the programs that hold sockets (Helper); nil: no names.
	Labels func(ctx context.Context, inodes []uint64) (map[uint64]Label, error)
}

// Watcher keeps the list of ports of device.status.
type Watcher struct {
	cfg Config

	mu        sync.Mutex
	reads     int
	ports     map[uint16]*port
	list      []contract.ListeningPort // nil before two reads
	known     []contract.ListeningPort // the list of the last status, or of one asked for
	forwarded map[int]bool
	asking    bool        // the helper runs
	reported  []time.Time // when a status went out ahead, in the last portReportWindowMs
	failing   bool
	tasks     sync.WaitGroup
}

// port is what the reads showed of one port.
type port struct {
	inode  uint64
	seen   time.Time // when a read showed it last
	steady bool      // two reads in a row showed it
	label  Label     // of this socket, or of the one before it while the helper has not named this one
	asked  int       // how often the helper was asked about this socket
}

// New returns a Watcher; it reads nothing before Run or Dial.
func New(cfg Config) *Watcher {
	if cfg.Clock == nil {
		cfg.Clock = contract.SystemClock
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.Read == nil {
		cfg.Read = lsofSockets
		if hasProc() {
			cfg.Read = func() ([]Socket, error) { return procSockets(procDir) }
		}
	}
	return &Watcher{cfg: cfg, ports: map[uint16]*port{}}
}

// Run reads the sockets every portScanIntervalMs until ctx ends.
func (w *Watcher) Run(ctx context.Context) error {
	tick := w.cfg.Clock.NewTicker(ms(contract.PortScanIntervalMs))
	defer tick.Stop()
	defer w.tasks.Wait()
	for {
		w.scan(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C():
		}
	}
}

// List returns the ports for the device.status that goes out now: nil before two reads, empty when nothing listens.
func (w *Watcher) List() []contract.ListeningPort {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.known = w.list
	return w.list
}

// Set takes the router's list of forwards (forwards.changed): a port that somebody opened is never cut off the list, and
// its changes go out at once.
func (w *Watcher) Set(m contract.ForwardsChangedMsg) {
	forwarded := map[int]bool{}
	for _, f := range m.Forwards {
		forwarded[f.Port] = true
	}
	w.mu.Lock()
	w.forwarded = forwarded
	w.mu.Unlock()
}

// Dial connects to the program of the agents' user that listens on port at this moment: by a loopback address, never a
// name or another one. not_found: there is none, or it does not answer within tunnelDialTimeoutMs.
func (w *Watcher) Dial(ctx context.Context, port int) (*net.TCPConn, error) {
	ctx, cancel := context.WithTimeout(ctx, ms(contract.TunnelDialTimeoutMs))
	defer cancel()
	all, err := w.cfg.Read()
	if err != nil {
		return nil, contract.NewError(contract.CodeUnavailable, "the listening sockets are not readable")
	}
	if port > 0 && port <= 65535 {
		at, _ := w.byAddress(all).reach(w.cfg.UID, uint16(port))
		for _, a := range at {
			if c, err := new(net.Dialer).DialContext(ctx, "tcp", a.String()); err == nil {
				return c.(*net.TCPConn), nil
			}
		}
	}
	return nil, contract.NewError(contract.CodeNotFound, "no program of the agents answers on this port")
}

type table map[netip.AddrPort]Socket

func (w *Watcher) byAddress(all []Socket) table {
	t := table{}
	for _, s := range all {
		// Programs that share an address are one user's. If ever not, the other user's counts.
		if old, ok := t[s.Addr]; !ok || old.UID == w.cfg.UID {
			t[s.Addr] = s
		}
	}
	return t
}

// takers are, for 127.0.0.1 and for ::1, the addresses whose socket gets a connection to it, the first one that listens.
var takers = [][]netip.Addr{
	{netip.AddrFrom4([4]byte{127, 0, 0, 1}), netip.IPv4Unspecified(), netip.IPv6Unspecified()},
	{netip.IPv6Loopback(), netip.IPv6Unspecified()},
}

// reach returns the loopback addresses at which a connection to port gets to a program of uid, and the socket of the
// first of them.
func (t table) reach(uid uint32, port uint16) (at []netip.AddrPort, inode uint64) {
	for _, order := range takers {
		for _, a := range order {
			s, ok := t[netip.AddrPortFrom(a, port)]
			if !ok {
				continue
			}
			if s.UID == uid {
				if at = append(at, netip.AddrPortFrom(order[0], port)); len(at) == 1 {
					inode = s.Inode
				}
			}
			break
		}
	}
	return at, inode
}

// scan takes one read of the sockets into the list and has new ones named.
func (w *Watcher) scan(ctx context.Context) {
	all, err := w.cfg.Read()
	if err != nil {
		if !w.failing {
			w.cfg.Logger.Warn("listening ports not readable", "error", logsafe.Err(err))
		}
		w.failing = true
		return
	}
	w.failing = false
	t, now := w.byAddress(all), w.cfg.Clock.Now()
	var ask []uint64
	w.update(func() {
		w.reads++
		shown := map[uint16]bool{}
		for a := range t {
			n := a.Port()
			at, inode := t.reach(w.cfg.UID, n)
			if len(at) == 0 || shown[n] {
				continue
			}
			shown[n] = true
			p := w.ports[n]
			if p == nil {
				p = &port{}
				w.ports[n] = p
			} else {
				p.steady = true
			}
			if p.inode != inode {
				p.inode, p.asked = inode, 0
			}
			p.seen = now
			if p.asked < contract.PortLabelTries {
				ask = append(ask, inode)
			}
		}
		for n, p := range w.ports {
			if !shown[n] && (!p.steady || now.Sub(p.seen) >= ms(contract.PortGoneAfterMs)) {
				delete(w.ports, n)
			}
		}
		if w.asking || w.cfg.Labels == nil {
			ask = nil
		}
		w.asking = w.asking || len(ask) > 0
	})
	if len(ask) > 0 {
		w.tasks.Go(func() { w.name(ctx, ask) })
	}
}

// name asks the helper about sockets.
func (w *Watcher) name(ctx context.Context, inodes []uint64) {
	labels, err := w.cfg.Labels(ctx, inodes)
	if err != nil && ctx.Err() == nil {
		w.cfg.Logger.Info("programs of listening ports not found", "error", logsafe.Err(err))
	}
	w.update(func() {
		w.asking = false
		for _, p := range w.ports {
			if l, ok := labels[p.inode]; ok {
				p.label, p.asked = l, contract.PortLabelTries
			} else if slices.Contains(inodes, p.inode) {
				p.asked++
			}
		}
	})
}

// update runs change and makes the list anew. When the last status does not show what the apps do now, another goes out
// ahead of the regular one, at most portReportsMax times per portReportWindowMs: a server that crashes in a loop must not
// cost more.
func (w *Watcher) update(change func()) {
	spaces := w.cfg.Spaces()
	w.mu.Lock()
	change()
	if w.reads >= 2 {
		w.list = w.listLocked(spaces)
	}
	report := w.list != nil && (w.known == nil || !reflect.DeepEqual(w.appsLocked(w.list), w.appsLocked(w.known)))
	if report {
		now := w.cfg.Clock.Now()
		w.reported = slices.DeleteFunc(w.reported, func(at time.Time) bool { return now.Sub(at) >= ms(contract.PortReportWindowMs) })
		if report = len(w.reported) < contract.PortReportsMax; report {
			w.reported, w.known = append(w.reported, now), w.list
		}
	}
	w.mu.Unlock()
	if report {
		w.cfg.Report()
	}
}

// appsLocked are the ports of list that somebody opened or may want to open. Tests and tools open others without end, most
// of them where the system gives out ports; those wait for the regular status.
func (w *Watcher) appsLocked(list []contract.ListeningPort) (apps []contract.ListeningPort) {
	for _, p := range list {
		if w.forwarded[p.Port] || p.SpaceID != nil && p.Port < contract.PortSystemFirst {
			apps = append(apps, p)
		}
	}
	return apps
}

// listLocked is the list as stream.md §7.8 wants it, those of a program in a space first.
func (w *Watcher) listLocked(spaces []contract.LocalSpace) []contract.ListeningPort {
	list := []contract.ListeningPort{}
	for n, p := range w.ports {
		program := p.label.Program
		if !p.steady || program != "" && program == w.cfg.Own {
			continue
		}
		item := contract.ListeningPort{Port: int(n)}
		if program = program[:min(len(program), 32)]; programName.MatchString(program) {
			item.Program = &program
		}
		item.SpaceID, item.Cwd = folder(p.label.Cwd, spaces)
		list = append(list, item)
	}
	slices.SortFunc(list, func(a, b contract.ListeningPort) int {
		if (a.SpaceID == nil) != (b.SpaceID == nil) {
			if a.SpaceID != nil {
				return -1
			}
			return 1
		}
		return a.Port - b.Port
	})
	for i := len(list) - 1; i >= 0 && len(list) > contract.PortsListMax; i-- {
		if !w.forwarded[list[i].Port] { // a cut list would close what somebody opened
			list = slices.Delete(list, i, i+1)
		}
	}
	return list
}

var programName = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,32}$`)

// folder finds dir in the spaces of this machine: the one with the longest root, and the path in it. Nil outside of them, in a
// project that is kept on one computer, and for a path that no file of ours can have.
func folder(dir string, spaces []contract.LocalSpace) (spaceID, cwd *string) {
	longest := 0
	for _, s := range spaces {
		root := filepath.Clean(s.Path) + "/"
		rel, ok := strings.CutPrefix(dir+"/", root)
		if !ok || len(root) <= longest {
			continue
		}
		longest = len(root)
		rel = norm.NFC.String(strings.TrimSuffix(rel, "/"))
		spaceID, cwd = nil, nil
		if rel == "" || validPath(rel) && !s.Outside(rel) {
			spaceID, cwd = &s.SpaceID, &rel
		}
	}
	return spaceID, cwd
}

func validPath(p string) bool {
	return len(p) <= contract.PathMaxBytes && utf8.ValidString(p) && p != "." && path.Clean(p) == p && filepath.IsLocal(p) &&
		!strings.ContainsFunc(p, func(r rune) bool { return r < ' ' || r == 0x7f || r == '\\' })
}

func ms(v int64) time.Duration { return time.Duration(v) * time.Millisecond }
