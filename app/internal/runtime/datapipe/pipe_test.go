package datapipe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/contract/fakes"
)

// data.md §6.6: many small files and one big one, there and back, over one connection.
func TestTransfersOnOneConnection(t *testing.T) {
	big := newVersion(t, "data/train.bin", 1, 9*mib+5)
	pack := newVersion(t, "data", 2, append(slices.Repeat([]int{700, 0, 9000}, 40), 5*mib)...)
	empty := newVersion(t, "data/none.bin", 3, 0)
	w := newWorld(t, newShelf(big, empty), newShelf(pack))
	w.serve()
	p := w.pipe()
	for _, c := range []struct {
		v        version
		from, to string
		taker    *shelf
	}{{big, laptopID, machineID, w.machine}, {pack, machineID, laptopID, w.laptop}, {empty, laptopID, machineID, w.machine}} {
		if err := p.Run(ctxFor(t, time.Minute), w.transfer(c.v.set, c.from, c.to)); err != nil {
			t.Fatalf("%s: %v", c.v.set.Path, err)
		}
		c.taker.checkWhole(t, c.v)
	}
	if n := w.dialled(); n != 1 {
		t.Errorf("%d connections for three transfers", n)
	}
}

// data.md §6.5: a machine that cannot prove itself has read the id of a transfer and nothing else.
func TestAMachineThatIsNotTheOneLearnsNothing(t *testing.T) {
	v := newVersion(t, "secret-project/train.bin", 1, 3*mib)
	tr := contract.DataTransfer{TransferID: contract.NewID(contract.IDPrefixDataTransfer, time.Now()), Set: v.set, From: laptopID, To: machineID, Secret: newChallenge()}
	challenge := newChallenge()
	for name, answer := range map[string]func(hello contract.DataPipeMessage) contract.DataPipeMessage{
		"another secret": func(h contract.DataPipeMessage) contract.DataPipeMessage {
			mac, _ := contract.DataPipeMAC(newChallenge(), contract.DeviceMachine, h.TransferID, h.Challenge, challenge)
			return contract.DataPipeMessage{Type: contract.DataPipeProof, Challenge: challenge, Mac: mac}
		},
		"no secret": func(contract.DataPipeMessage) contract.DataPipeMessage {
			return contract.DataPipeMessage{Type: contract.DataPipeProof, Challenge: challenge}
		},
		"the laptop's side of the proof": func(h contract.DataPipeMessage) contract.DataPipeMessage {
			mac, _ := contract.DataPipeMAC(tr.Secret, contract.DeviceLaptop, h.TransferID, h.Challenge, challenge)
			return contract.DataPipeMessage{Type: contract.DataPipeProof, Challenge: challenge, Mac: mac}
		},
		"no proof but a wish": func(contract.DataPipeMessage) contract.DataPipeMessage {
			return contract.DataPipeMessage{Type: contract.DataPipeWant, Manifest: true}
		},
	} {
		t.Run(name, func(t *testing.T) {
			mine, theirs := net.Pipe()
			p := NewPipe(PipeOptions{Host: Host{Dir: "/nowhere"}, Self: laptopID, Store: newShelf(v),
				Start: func(string, ...string) (io.ReadWriteCloser, error) { return mine, nil }})
			got := make(chan []byte)
			go func() {
				var read bytes.Buffer
				line := io.TeeReader(theirs, &read)
				hello := readMessageOf(t, line)
				if _, err := theirs.Write(messageOf(t, answer(hello))); err != nil {
					t.Error(err)
				}
				io.Copy(io.Discard, line)
				got <- read.Bytes()
			}()
			err := p.Run(ctxFor(t, time.Minute), tr)
			if !contract.IsCode(err, contract.CodeUnauthorized) {
				t.Errorf("Run: %v, want unauthorized", err)
			}
			read := <-got
			m := readMessageOf(t, bytes.NewReader(read))
			if len(m.Challenge) != 64 || m.V == nil || *m.V != 1 || m.TransferID != tr.TransferID {
				t.Errorf("the hello is %+v", m)
			}
			v1, only := int64(1), contract.DataPipeMessage{Type: contract.DataPipeHello, TransferID: m.TransferID, Challenge: m.Challenge}
			only.V = &v1
			if want := messageOf(t, only); !bytes.Equal(read, want) {
				t.Errorf("the machine read %q, more than the hello %q", read, want)
			}
			for _, secret := range []string{"train", "secret-project", v.set.ManifestID, spaceID, tr.Secret} {
				if bytes.Contains(read, []byte(secret)) {
					t.Errorf("the machine read %q", secret)
				}
			}
		})
	}
}

// lineTo opens the machine's socket, as whoever has the key can.
func (w *world) lineTo(t *testing.T) net.Conn {
	t.Helper()
	nc, err := net.Dial("unix", w.dir+"/"+socketName)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nc.Close() })
	return nc
}

// rest is what is left on the line until the other side closes it.
func rest(t *testing.T, r io.Reader) (msgs []contract.DataPipeMessage, bytesFrames int) {
	t.Helper()
	for {
		kind, b, err := readFrameOf(r)
		if err != nil {
			return msgs, bytesFrames
		}
		if kind == frameBytes {
			bytesFrames++
			continue
		}
		msgs = append(msgs, readMessageOf(t, bytes.NewReader(frameOf(kind, b))))
	}
}

// noWord reports a line that ended without the last word on it. On Windows the end can overtake that word: what was sent to the other
// side and not read there resets the line.
func noWord(msgs []contract.DataPipeMessage) bool { return runtime.GOOS == "windows" && len(msgs) == 0 }

// data.md §6.5: whoever cannot prove to be the laptop gets a code and no manifest.
func TestALaptopThatIsNotTheOneGetsNothing(t *testing.T) {
	v := newVersion(t, "runs/last.pt", 1, 3*mib)
	w, tr := pull(t, v)
	others := w.transfer(v.set, contract.NewID(contract.IDPrefixDevice, time.Now()), laptopID)
	w.clock = quickClock
	w.serve()
	hello := func(version int64, id string) contract.DataPipeMessage {
		return contract.DataPipeMessage{Type: contract.DataPipeHello, V: &version, TransferID: id, Challenge: newChallenge()}
	}
	for _, c := range []struct {
		name  string
		first contract.DataPipeMessage
		want  contract.ErrorCode
	}{
		{"a wrong secret", hello(1, tr.TransferID), contract.CodeUnauthorized},
		{"an id nobody knows", hello(1, contract.NewID(contract.IDPrefixDataTransfer, time.Now())), contract.CodeNotFound},
		{"a transfer of other devices", hello(1, others.TransferID), contract.CodeNotFound},
		{"a later version", hello(2, tr.TransferID), contract.CodeUnsupportedVersion},
		{"no hello", contract.DataPipeMessage{Type: contract.DataPipeWant, Manifest: true}, contract.CodeInvalidRequest},
	} {
		t.Run(c.name, func(t *testing.T) {
			nc := w.lineTo(t)
			nc.Write(messageOf(t, c.first))
			if c.want == contract.CodeUnauthorized {
				m := readMessageOf(t, nc)
				if m.Type != contract.DataPipeProof {
					t.Fatalf("the machine answered %+v", m)
				}
				mac, _ := contract.DataPipeMAC(newChallenge(), contract.DeviceLaptop, tr.TransferID, c.first.Challenge, m.Challenge)
				nc.Write(messageOf(t, contract.DataPipeMessage{Type: contract.DataPipeProof, Mac: mac}))
			}
			msgs, pieces := rest(t, nc)
			if noWord(msgs) && pieces == 0 {
				return
			}
			if len(msgs) != 1 || msgs[0].Type != contract.DataPipeFail || msgs[0].Code != c.want || pieces != 0 {
				t.Errorf("got %+v and %d frames of bytes, want one fail %s", msgs, pieces, c.want)
			}
		})
	}
}

// tap is a line that writes down what goes over it, and is cut after so many bytes in one direction.
type tap struct {
	net.Conn
	mu            sync.Mutex
	sent, got     bytes.Buffer
	cutSent, cutG int // -1: never
}

func (l *tap) Write(p []byte) (int, error) { return l.pass(p, &l.sent, l.cutSent, l.Conn.Write) }
func (l *tap) Read(p []byte) (int, error)  { return l.pass(p, &l.got, l.cutG, l.Conn.Read) }

func (l *tap) pass(p []byte, log *bytes.Buffer, cut int, do func([]byte) (int, error)) (int, error) {
	l.mu.Lock()
	if cut >= 0 {
		p = p[:min(len(p), cut-log.Len())]
	}
	l.mu.Unlock()
	if len(p) == 0 {
		l.Conn.Close()
		return 0, io.ErrUnexpectedEOF
	}
	n, err := do(p)
	l.mu.Lock()
	log.Write(p[:n])
	l.mu.Unlock()
	return n, err
}

// frameStarts are the places on the line where a frame starts, and the end.
func frameStarts(line []byte) []int {
	at := []int{0}
	for r := bytes.NewReader(line); ; {
		if _, _, err := readFrameOf(r); err != nil {
			return at
		}
		at = append(at, len(line)-r.Len())
	}
}

// data.md §5.3, §6.7: cut before each frame, in both directions and in the middle of a piece, a transfer goes on by itself at
// the next piece that is not counted.
func TestACutAnywhereGoesOn(t *testing.T) {
	v := newVersion(t, "data", 1, append(slices.Repeat([]int{900, 40}, 5), 4*mib+9)...)
	for name, make := range map[string]func(testing.TB, version) (*world, contract.DataTransfer){"push": push, "pull": pull} {
		run := func(t *testing.T, cutSent, cutGot int) (sent, got []byte) {
			w, tr := make(t, v)
			w.clock = quickClock
			var first *tap
			w.line = func(nc net.Conn) io.ReadWriteCloser {
				if first != nil {
					return nc
				}
				first = &tap{Conn: nc, cutSent: cutSent, cutG: cutGot}
				return first
			}
			w.serve()
			p := w.pipe()
			err := p.Run(ctxFor(t, time.Minute), tr)
			if isLost(err) { // nothing came before the cut: that is the caller's to try again
				err = p.Run(ctxFor(t, time.Minute), tr)
			}
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			taker := w.machine
			if tr.To == laptopID {
				taker = w.laptop
			}
			taker.checkWhole(t, v)
			first.mu.Lock()
			defer first.mu.Unlock()
			return bytes.Clone(first.sent.Bytes()), bytes.Clone(first.got.Bytes())
		}
		sent, got := run(t, -1, -1)
		for _, at := range frameStarts(sent) {
			t.Run(fmt.Sprintf("%s/sent-%d", name, at), func(t *testing.T) { t.Parallel(); run(t, at, -1) })
		}
		for _, at := range frameStarts(got) {
			t.Run(fmt.Sprintf("%s/got-%d", name, at), func(t *testing.T) { t.Parallel(); run(t, -1, at) })
		}
		// The middle of the biggest piece, and of a head.
		line, cut := sent, func(t *testing.T, at int) { run(t, at, -1) }
		if name == "pull" {
			line, cut = got, func(t *testing.T, at int) { run(t, -1, at) }
		}
		for _, at := range []int{len(line) / 2, frameStarts(line)[3] + 2} {
			t.Run(fmt.Sprintf("%s/middle-%d", name, at), func(t *testing.T) { t.Parallel(); cut(t, at) })
		}
	}
}

// data.md §6.7: a line that is cut again and again before anything comes is given up, so that another path can take over.
func TestAPathThatBringsNothingIsGivenUp(t *testing.T) {
	v := newVersion(t, "data/a.bin", 1, 9*mib)
	for name, make := range map[string]func(testing.TB, version) (*world, contract.DataTransfer){"push": push, "pull": pull} {
		t.Run(name, func(t *testing.T) {
			w, tr := make(t, v)
			w.clock = quickClock
			w.line = func(nc net.Conn) io.ReadWriteCloser { // the first piece never comes through
				if tr.From == laptopID {
					return &tap{Conn: nc, cutSent: 2 * mib, cutG: -1}
				}
				return &tap{Conn: nc, cutSent: -1, cutG: 2 * mib}
			}
			w.serve()
			if err := w.pipe().Run(ctxFor(t, time.Minute), tr); !isLost(err) || !contract.IsCode(err, contract.CodeUnavailable) {
				t.Fatalf("Run: %v, want a lost connection", err)
			}
			// The side that gives finds out one connection later whether the last one brought something.
			if n := w.dialled(); n > 2 {
				t.Errorf("%d connections that brought nothing", n)
			}
		})
	}
}

// data.md §6.4: a fail reaches the other side by its code, without a path, and neither side keeps the connection.
func TestAFailIsToldByItsCode(t *testing.T) {
	v := newVersion(t, "runs/last.pt", 1, 9*mib)
	full := func(n int) error {
		if n == 1 {
			return contract.NewError(contract.CodeInsufficientStorage, "/secret/path does not fit")
		}
		return nil
	}
	for _, c := range []struct {
		name  string
		make  func(testing.TB, version) (*world, contract.DataTransfer)
		spoil func(w *world)
		want  contract.ErrorCode
	}{
		{"the machine lacks it", pull, func(w *world) { clear(w.machine.has) }, contract.CodeNotFound},
		{"the laptop lacks it", push, func(w *world) { clear(w.laptop.has) }, contract.CodeNotFound},
		{"the machine is full", push, func(w *world) { w.machine.taken = full }, contract.CodeInsufficientStorage},
		{"the laptop is full", pull, func(w *world) { w.laptop.taken = full }, contract.CodeInsufficientStorage},
		{"it changed on the machine", pull, func(w *world) { spoilPiece(w.machine) }, contract.CodeConflict},
		{"it changed on the laptop", push, func(w *world) { spoilPiece(w.laptop) }, contract.CodeConflict},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, tr := c.make(t, v) // with the real clock: a quick one would give up a line on which a slow machine is silent for a moment
			var line *tap
			w.line = func(nc net.Conn) io.ReadWriteCloser { line = &tap{Conn: nc, cutSent: -1, cutG: -1}; return line }
			c.spoil(w)
			stop := w.serve()
			if err := w.pipe().Run(ctxFor(t, time.Minute), tr); !contract.IsCode(err, c.want) || isLost(err) {
				t.Errorf("Run: %v, want %s", err, c.want)
			}
			if n := w.dialled(); n != 1 {
				t.Errorf("%d connections", n)
			}
			stop()
			line.mu.Lock()
			defer line.mu.Unlock()
			if both := append(line.sent.Bytes(), line.got.Bytes()...); bytes.Contains(both, []byte("/secret")) || !bytes.Contains(both, []byte(c.want)) {
				t.Errorf("on the line: a path %v, the code %v", bytes.Contains(both, []byte("/secret")), bytes.Contains(both, []byte(c.want)))
			}
		})
	}
}

func spoilPiece(s *shelf) {
	for _, v := range s.has {
		v.pieces[2] = bytes.Clone(v.pieces[2])
		v.pieces[2][7]++
	}
}

// After a source that changed, the version that settles next goes over a new connection of the same pipe.
func TestTheNextVersionGoesAfterAConflict(t *testing.T) {
	old, next := newVersion(t, "runs/last.pt", 1, 9*mib), newVersion(t, "runs/last.pt", 2, 9*mib)
	w, tr := push(t, old)
	spoilPiece(w.laptop)
	w.laptop.has[next.set.ManifestID] = next
	w.serve()
	p := w.pipe()
	if err := p.Run(ctxFor(t, time.Minute), tr); !contract.IsCode(err, contract.CodeConflict) {
		t.Fatalf("Run: %v, want conflict", err)
	}
	if err := p.Run(ctxFor(t, time.Minute), w.transfer(next.set, laptopID, machineID)); err != nil {
		t.Fatal(err)
	}
	w.machine.checkWhole(t, next)
}

// A path that no data set may hold is refused by the side that gives, before a name leaves, and by the side that takes.
func TestAPathThatMayNotTravel(t *testing.T) {
	bad := func(t *testing.T, name string) version {
		v := newVersion(t, "data", 1, 10, 20)
		sum := contract.SHA256Hex([]byte("x"))
		v.text = fmt.Appendf(nil, "lfm1\nfile 1 - 5 %s\n%s 1\n", name, sum)
		v.pieces = [][]byte{[]byte("x")}
		v.set.ManifestID, v.set.Size, v.set.Files = contract.SHA256Hex(fmt.Appendf(nil, "lfm1\nfile 1 - %s\n%s 1\n", name, sum)), 1, 1
		return v
	}
	for name, want := range map[string]contract.ErrorCode{"../out": contract.CodeInvalidPath, "a/../../out": contract.CodeInvalidPath, "/etc/passwd": contract.CodeInvalidPath,
		".git/config": contract.CodeProtectedPath, ".claude/settings.json": contract.CodeProtectedPath, "a/.env": contract.CodeNeverSyncedPath, "id_ed25519": contract.CodeNeverSyncedPath} {
		t.Run("gives/"+strings.ReplaceAll(name, "/", "_"), func(t *testing.T) {
			v := bad(t, name)
			w, tr := push(t, v)
			var line *tap
			w.line = func(nc net.Conn) io.ReadWriteCloser { line = &tap{Conn: nc, cutSent: -1, cutG: -1}; return line }
			w.serve()
			if err := w.pipe().Run(ctxFor(t, time.Minute), tr); !contract.IsCode(err, want) {
				t.Errorf("Run: %v, want %s", err, want)
			}
			line.mu.Lock()
			defer line.mu.Unlock()
			if bytes.Contains(line.sent.Bytes(), []byte(name)) {
				t.Error("the name left the laptop")
			}
		})
		t.Run("takes/"+strings.ReplaceAll(name, "/", "_"), func(t *testing.T) {
			v := bad(t, name)
			err := hostile(t, v, func(nc net.Conn) {
				readMessageOf(t, nc) // the wish for the manifest
				nc.Write(frameOf(frameBytes, v.text))
				nc.Write(frameOf(frameBytes, nil))
			})
			if !contract.IsCode(err, want) {
				t.Errorf("Run: %v, want %s", err, want)
			}
		})
	}
}

// hostile runs a pull of v from a machine that has the secret and then does what the test says. Nothing may have been taken.
func hostile(t *testing.T, v version, does func(nc net.Conn)) error {
	t.Helper()
	mine, theirs := net.Pipe()
	laptop := newShelf()
	p := NewPipe(PipeOptions{Host: Host{Dir: "/nowhere"}, Self: laptopID, Store: laptop, Clock: quickClock,
		Start: func(string, ...string) (io.ReadWriteCloser, error) { return mine, nil }})
	tr := contract.DataTransfer{TransferID: contract.NewID(contract.IDPrefixDataTransfer, time.Now()), Set: v.set, From: machineID, To: laptopID, Secret: newChallenge()}
	done := make(chan struct{})
	go func() {
		defer close(done)
		hello, challenge := readMessageOf(t, theirs), newChallenge()
		mac, _ := contract.DataPipeMAC(tr.Secret, contract.DeviceMachine, tr.TransferID, hello.Challenge, challenge)
		theirs.Write(messageOf(t, contract.DataPipeMessage{Type: contract.DataPipeProof, Challenge: challenge, Mac: mac}))
		readMessageOf(t, theirs) // the laptop's proof
		does(theirs)
		io.Copy(io.Discard, theirs)
	}()
	err := p.Run(ctxFor(t, time.Minute), tr)
	p.Close()
	theirs.Close()
	<-done
	if len(laptop.has) != 0 || laptop.opened() != 0 {
		t.Errorf("the laptop holds %d versions, and %d ends are open", len(laptop.has), laptop.opened())
	}
	return err
}

// data.md §6.4: a machine that does not keep to the protocol is left, and nothing it sent counts.
func TestAHostileMachine(t *testing.T) {
	v := newVersion(t, "data/a.bin", 1, 9*mib)
	manifest := func(nc net.Conn) {
		readMessageOf(t, nc)
		nc.Write(frameOf(frameBytes, v.text))
		nc.Write(frameOf(frameBytes, nil))
		readMessageOf(t, nc) // the wish for all three pieces
	}
	for _, c := range []struct {
		name string
		want contract.ErrorCode
		does func(nc net.Conn)
	}{
		{"a frame that is too long", contract.CodeInvalidRequest, func(nc net.Conn) {
			manifest(nc)
			nc.Write([]byte{frameBytes, 0, 0x40, 0, 1})
		}},
		{"a manifest without an end", contract.CodeInvalidRequest, func(nc net.Conn) {
			readMessageOf(t, nc)
			for {
				if _, err := nc.Write(frameOf(frameBytes, v.text)); err != nil {
					return
				}
			}
		}},
		{"a message in place of a piece", contract.CodeInvalidRequest, func(nc net.Conn) {
			manifest(nc)
			nc.Write(messageOf(t, contract.DataPipeMessage{Type: contract.DataPipeWant, Manifest: true}))
		}},
		{"a message that is none", contract.CodeInvalidRequest, func(nc net.Conn) {
			manifest(nc)
			nc.Write(frameOf(frameMessage, []byte("{")))
		}},
		{"another piece", contract.CodeDigestMismatch, func(nc net.Conn) {
			manifest(nc)
			nc.Write(frameOf(frameBytes, v.pieces[1]))
		}},
		{"a fail without a code", contract.CodeInternal, func(nc net.Conn) {
			nc.Write(frameOf(frameMessage, []byte(`{"type":"fail","message":"/etc/passwd"}`)))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := hostile(t, v, c.does); !contract.IsCode(err, c.want) || isLost(err) || strings.Contains(err.Error(), "passwd") {
				t.Errorf("Run: %v, want %s", err, c.want)
			}
		})
	}
}

// A piece that nobody asked for ends the connection too.
func TestAPieceNobodyAskedFor(t *testing.T) {
	v := newVersion(t, "data/a.bin", 1, 3*mib)
	w, tr := push(t, v)
	w.clock = quickClock
	w.serve()
	nc := w.lineTo(t)
	proveTo(t, nc, tr)
	readMessageOf(t, nc) // the wish for the manifest
	nc.Write(frameOf(frameBytes, v.text))
	nc.Write(frameOf(frameBytes, nil))
	readMessageOf(t, nc)
	nc.Write(frameOf(frameBytes, v.pieces[0]))
	nc.Write(frameOf(frameBytes, v.pieces[0]))
	if msgs, _ := rest(t, nc); len(msgs) != 2 || msgs[0].Type != contract.DataPipeDone || msgs[1].Code != contract.CodeInvalidRequest {
		t.Errorf("the machine said %+v", msgs)
	}
}

// proveTo is the laptop's part of opening tr.
func proveTo(t *testing.T, nc net.Conn, tr contract.DataTransfer) {
	t.Helper()
	v, mine := int64(1), newChallenge()
	nc.Write(messageOf(t, contract.DataPipeMessage{Type: contract.DataPipeHello, V: &v, TransferID: tr.TransferID, Challenge: mine}))
	m := readMessageOf(t, nc)
	mac, err := contract.DataPipeMAC(tr.Secret, contract.DeviceLaptop, tr.TransferID, mine, m.Challenge)
	if err != nil {
		t.Fatal(err)
	}
	nc.Write(messageOf(t, contract.DataPipeMessage{Type: contract.DataPipeProof, Mac: mac}))
}

// A side that asks for pieces the version does not have gets none.
func TestAWishForPiecesThatAreNotThere(t *testing.T) {
	v := newVersion(t, "runs/last.pt", 1, 9*mib)
	for _, c := range []struct{ from, count int64 }{{0, 4}, {3, 1}, {-1, 1}, {0, 0}, {1, 1<<63 - 1}, {1<<63 - 1, 1}} {
		w, tr := pull(t, v)
		w.clock = quickClock
		w.serve()
		nc := w.lineTo(t)
		proveTo(t, nc, tr)
		nc.Write(messageOf(t, contract.DataPipeMessage{Type: contract.DataPipeWant, From: &c.from, Count: &c.count}))
		if msgs, pieces := rest(t, nc); len(msgs) != 1 || msgs[0].Code != contract.CodeInvalidRequest || pieces != 0 {
			t.Errorf("%+v: %+v and %d pieces", c, msgs, pieces)
		}
	}
}

// data.md §6.4: the manifest and each piece go once on a connection, so a side that asks again, or for what lies behind it, gets no more.
func TestAWishGoesForward(t *testing.T) {
	v := newVersion(t, "runs/last.pt", 1, 13*mib)
	manifest := contract.DataPipeMessage{Type: contract.DataPipeWant, Manifest: true}
	piece := func(from, count int64) contract.DataPipeMessage {
		return contract.DataPipeMessage{Type: contract.DataPipeWant, From: &from, Count: &count}
	}
	for name, c := range map[string]struct {
		wants  []contract.DataPipeMessage
		pieces int // that come before the fail
	}{
		"the manifest twice": {[]contract.DataPipeMessage{manifest, manifest}, 0},
		"a piece twice":      {[]contract.DataPipeMessage{piece(1, 1), piece(1, 1)}, 1},
		"a piece before it":  {[]contract.DataPipeMessage{piece(2, 1), piece(0, 1)}, 1},
		"a part of the last": {[]contract.DataPipeMessage{piece(0, 2), piece(1, 2)}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			w, tr := pull(t, v)
			w.clock = quickClock
			w.serve()
			nc := w.lineTo(t)
			proveTo(t, nc, tr)
			go func() {
				for _, m := range c.wants {
					nc.Write(messageOf(t, m))
				}
			}()
			msgs, frames := rest(t, nc)
			if c.pieces == 0 {
				frames -= 3 // the text in two parts, and its end
			}
			if len(msgs) != 1 || msgs[0].Code != contract.CodeInvalidRequest || frames != c.pieces {
				t.Errorf("%+v and %d pieces, want %d and a fail", msgs, frames, c.pieces)
			}
		})
	}
}

// data.md §6.5: whoever has the key and no secret costs the machine little. It reads small frames only, four such connections are
// there at a time, and its log does not grow.
func TestWhoeverHasNoSecretCostsLittle(t *testing.T) {
	v := newVersion(t, "runs/last.pt", 1, 3*mib)
	var log bytes.Buffer
	w, _ := pull(t, v)
	w.log = slog.New(slog.NewTextHandler(&log, nil))
	stop := w.serve()
	for _, big := range [][]byte{frameOf(frameBytes, make([]byte, contract.DataPipeFirstFrameMaxBytes+1)), frameOf(9, make([]byte, mib)),
		messageOf(t, contract.DataPipeMessage{Type: contract.DataPipeHello, TransferID: strings.Repeat("x", mib)})} {
		nc := w.lineTo(t)
		go nc.Write(big)
		if msgs, _ := rest(t, nc); !noWord(msgs) && (len(msgs) != 1 || msgs[0].Code != contract.CodeUnauthorized) {
			t.Errorf("%d bytes before the proof: %+v", len(big), msgs)
		}
	}
	stop()

	w, tr := pull(t, v)
	w.log = slog.New(slog.NewTextHandler(&log, nil))
	stop = w.serve()
	held := make([]net.Conn, contract.DataPipeUnprovenMax+1)
	closed := make(chan int, len(held))
	for i := range held {
		held[i] = w.lineTo(t)
		go func(nc net.Conn) {
			if _, err := io.ReadFull(nc, make([]byte, 1)); err == io.EOF {
				closed <- i
			}
		}(held[i])
	}
	select {
	case i := <-closed: // the last one, but Windows takes them in an order of its own
		held = slices.Delete(held, i, i+1)
	case <-time.After(openMax / 2): // the others are there for longer
		t.Error("one more connection is not closed")
	}
	held[0].Close()
	p := w.pipe()
	for ctx := ctxFor(t, time.Minute); ; time.Sleep(10 * time.Millisecond) { // until the machine has seen that one of them went
		if err := p.Run(ctx, tr); err == nil {
			break
		} else if !isLost(err) {
			t.Fatal(err)
		}
	}
	w.laptop.checkWhole(t, v)
	stop()
	if n := strings.Count(log.String(), "\n"); n != 1 || !strings.Contains(log.String(), tr.TransferID) {
		t.Errorf("the log has %d lines: %.300s", n, log.String())
	}
}

// data.md §6.5: before its proof whatever answers at the machine's address can hang up, and say that it has no such transfer or speaks
// another version. It cannot say why the version does not go.
func TestAWordBeforeTheProof(t *testing.T) {
	v := newVersion(t, "data/a.bin", 1, 3*mib)
	for told, want := range map[contract.ErrorCode]contract.ErrorCode{
		contract.CodeNotFound:            contract.CodeNotFound,
		contract.CodeUnsupportedVersion:  contract.CodeUnsupportedVersion,
		contract.CodeConflict:            contract.CodeUnauthorized,
		contract.CodeInsufficientStorage: contract.CodeUnauthorized,
		contract.CodeInvalidRequest:      contract.CodeUnauthorized,
		"no code of ours":                contract.CodeUnauthorized,
	} {
		mine, theirs := net.Pipe()
		p := NewPipe(PipeOptions{Host: Host{Dir: "/nowhere"}, Self: laptopID, Store: newShelf(v), Clock: quickClock,
			Start: func(string, ...string) (io.ReadWriteCloser, error) { return mine, nil }})
		go func() {
			readMessageOf(t, theirs)
			theirs.Write(messageOf(t, contract.DataPipeMessage{Type: contract.DataPipeFail, Code: told}))
			io.Copy(io.Discard, theirs)
		}()
		err := p.Run(ctxFor(t, time.Minute), contract.DataTransfer{TransferID: contract.NewID(contract.IDPrefixDataTransfer, time.Now()),
			Set: v.set, From: laptopID, To: machineID, Secret: newChallenge()})
		if !contract.IsCode(err, want) {
			t.Errorf("told %q: %v, want %s", told, err, want)
		}
		theirs.Close()
	}
}

// contracts/README.md §2: a kind of frame, a type of message and a field that this version does not know are passed over.
func TestALaterVersionOfTheProtocol(t *testing.T) {
	v := newVersion(t, "data/a.bin", 1, 3*mib)
	w, tr := push(t, v)
	w.serve()
	nc := w.lineTo(t)
	nc.Write(frameOf(9, []byte("from later")))
	nc.Write(frameOf(frameMessage, []byte(`{"type":"weather","sun":true}`)))
	proveTo(t, nc, tr)
	readMessageOf(t, nc)
	nc.Write(frameOf(frameBytes, v.text))
	nc.Write(frameOf(9, nil))
	nc.Write(frameOf(frameBytes, nil))
	readMessageOf(t, nc)
	nc.Write(frameOf(frameBytes, v.pieces[0]))
	if m := readMessageOf(t, nc); m.Type != contract.DataPipeDone || m.Whole == nil || !*m.Whole {
		t.Errorf("the machine said %+v", m)
	}
	w.machine.checkWhole(t, v)
}

// data.md §6.4: "enough for now" is no failure of the path, and no version that is whole.
func TestEnoughForNow(t *testing.T) {
	v := newVersion(t, "data/a.bin", 1, 3*mib)
	w, tr := pull(t, v)
	w.clock = quickClock
	w.serve()
	nc := w.lineTo(t)
	proveTo(t, nc, tr)
	no := false
	nc.Write(messageOf(t, contract.DataPipeMessage{Type: contract.DataPipeDone, Whole: &no}))
	if msgs, _ := rest(t, nc); len(msgs) != 1 || msgs[0].Code != contract.CodeUnavailable {
		t.Errorf("the machine said %+v", msgs)
	}
}

// A laptop comes back long before the machine knows that the old line is dead. The transfer goes on over the new one where the
// old one stopped, and what the old one brings after that does not count.
func TestTheNewerConnectionWins(t *testing.T) {
	v := newVersion(t, "data/a.bin", 1, 40*mib)
	w, tr := push(t, v)
	w.clock = quickClock
	w.serve()
	old := w.lineTo(t)
	proveTo(t, old, tr)
	readMessageOf(t, old)
	old.Write(frameOf(frameBytes, v.text))
	old.Write(frameOf(frameBytes, nil))
	readMessageOf(t, old)
	old.Write(frameOf(frameBytes, v.pieces[0]))
	old.Write(frameOf(frameBytes, v.pieces[1])) // and then nothing, with the line still open
	if err := w.pipe().Run(ctxFor(t, 20*time.Second), tr); err != nil {
		t.Fatal(err)
	}
	w.machine.checkWhole(t, v)
	old.Write(frameOf(frameBytes, v.pieces[2]))
	if msgs, _ := rest(t, old); !noWord(msgs) && (len(msgs) == 0 || msgs[len(msgs)-1].Code != contract.CodeInvalidState) {
		t.Errorf("the old line got %+v", msgs)
	}
	w.machine.checkWhole(t, v)
}

// Run ends at once with its context, saves what came, and the next Run goes on there.
func TestRunEndsWithItsContext(t *testing.T) {
	v := newVersion(t, "runs/last.pt", 1, 40*mib)
	w, tr := pull(t, v)
	w.serve()
	p := w.pipe()
	ctx, cancel := context.WithCancel(context.Background())
	w.laptop.taken = func(n int) error {
		if n == 5 {
			cancel()
		}
		return nil
	}
	if err := p.Run(ctx, tr); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run: %v", err)
	}
	if c := w.laptop.coming[v.set.ManifestID]; c.by != nil || c.have < 5 {
		t.Fatalf("saved %d pieces, open %v", c.have, c.by != nil)
	}
	w.laptop.taken = nil
	if err := p.Run(ctxFor(t, time.Minute), tr); err != nil {
		t.Fatal(err)
	}
	w.laptop.checkWhole(t, v)
}

// Close is how a laptop that wakes gets rid of a line that is dead: the transfer goes on over a new one.
func TestCloseDuringATransfer(t *testing.T) {
	v := newVersion(t, "runs/last.pt", 1, 40*mib)
	w, tr := pull(t, v)
	w.clock = quickClock
	w.serve()
	p := w.pipe()
	w.laptop.taken = func(n int) error {
		if n == 5 {
			p.Close()
		}
		return nil
	}
	if err := p.Run(ctxFor(t, time.Minute), tr); err != nil {
		t.Fatal(err)
	}
	w.laptop.checkWhole(t, v)
	if n := w.dialled(); n != 2 {
		t.Errorf("%d connections, want 2", n)
	}
}

// Two transfers at once on one pipe wait for each other.
func TestOneTransferAfterAnother(t *testing.T) {
	a, b := newVersion(t, "data/a.bin", 1, 30*mib), newVersion(t, "data/b.bin", 2, 30*mib)
	w := newWorld(t, newShelf(a), newShelf(b))
	w.serve()
	p := w.pipe()
	var wg sync.WaitGroup
	for _, tr := range []contract.DataTransfer{w.transfer(a.set, laptopID, machineID), w.transfer(b.set, machineID, laptopID)} {
		wg.Go(func() {
			if err := p.Run(ctxFor(t, time.Minute), tr); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	w.machine.checkWhole(t, a)
	w.laptop.checkWhole(t, b)
	if n := w.dialled(); n != 1 {
		t.Errorf("%d connections", n)
	}
	if err := p.Run(ctxFor(t, time.Minute), w.transfer(a.set, machineID, machineID)); !contract.IsCode(err, contract.CodeInvalidRequest) {
		t.Errorf("a transfer of others: %v", err)
	}
}

// until moves the clock on until fn says so, slowly enough for the goroutines that wait for it, and returns how long it took.
func until(t *testing.T, c *fakes.Clock, fn func() bool) time.Duration {
	t.Helper()
	start := c.Now()
	for range 4000 {
		if fn() {
			return c.Now().Sub(start)
		}
		c.Advance(100 * time.Millisecond)
		time.Sleep(time.Millisecond)
	}
	t.Fatal("it never happened")
	return 0
}

// untilBy is until, but the clock goes on for at most limit. Then it stands still, and a busy computer gets a minute for what is due.
func untilBy(t *testing.T, c *fakes.Clock, limit time.Duration, fn func() bool) time.Duration {
	t.Helper()
	start := c.Now()
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if fn() {
			return c.Now().Sub(start)
		}
		if c.Now().Sub(start) < limit {
			c.Advance(100 * time.Millisecond)
		}
	}
	t.Fatal("it never happened")
	return 0
}

// about: a busy computer is late, never early.
func about(took, want time.Duration) bool { return took >= want && took < want+20*time.Second }

func over(c *conn) func() bool {
	return func() bool {
		select {
		case <-c.gone:
			return true
		default:
			return false
		}
	}
}

// data.md §6.4: a quiet side sends pings, and a side that hears nothing at all for offlineAfterMs closes.
func TestPingsAndSilence(t *testing.T) {
	clock := fakes.NewClock(time.Now())
	mine, theirs := net.Pipe()
	c := newConn(mine, clock)
	var mu sync.Mutex
	pings := 0
	go func() {
		b := make([]byte, 5)
		for {
			if _, err := io.ReadFull(theirs, b); err != nil {
				return
			}
			mu.Lock()
			if bytes.Equal(b, frameOf(framePing, nil)) {
				pings++
			}
			mu.Unlock()
		}
	}()
	if took := until(t, clock, over(c)); !about(took, silentMax) {
		t.Errorf("a silent line lived %s, want %s", took, silentMax)
	}
	mu.Lock()
	defer mu.Unlock()
	if !isLost(c.why) || pings < 2 {
		t.Errorf("it ended with %v after %d pings", c.why, pings)
	}
}

// A slow line in the middle of a piece is not silent: only bytes that do not come count.
func TestASlowLineIsNotSilent(t *testing.T) {
	clock := fakes.NewClock(time.Now())
	mine, theirs := net.Pipe()
	c := newConn(mine, clock)
	go io.Copy(io.Discard, theirs)
	theirs.Write([]byte{frameBytes, 0, 0, 0, 10})
	for i := range 10 {
		start := clock.Now()
		until(t, clock, func() bool { return clock.Now().Sub(start) > silentMax-5*time.Second || over(c)() })
		if over(c)() {
			t.Fatalf("closed after %d bytes: %v", i, c.why)
		}
		theirs.Write([]byte{byte(i)})
	}
	if f, err := c.next(0, true); err != nil || len(f.b) != 10 {
		t.Errorf("the piece: %v, %v", f.b, err)
	}
	c.end(nil)
}

// data.md §6.4: a piece may take far longer than dataPipeIdleMs as long as its bytes come.
func TestASlowPieceArrives(t *testing.T) {
	clock := fakes.NewClock(time.Now())
	v := newVersion(t, "data/a.bin", 1, 3*mib)
	mine, theirs := net.Pipe()
	c := newConn(mine, clock)
	c.prove()
	laptop, ended := newShelf(), make(chan error, 1)
	go func() {
		ended <- c.transfer(context.Background(), contract.DataTransfer{Set: v.set, To: laptopID}, laptopID, laptop, new(progress))
	}()
	readMessageOf(t, theirs)
	theirs.Write(frameOf(frameBytes, v.text))
	theirs.Write(frameOf(frameBytes, nil))
	readMessageOf(t, theirs)
	go io.Copy(io.Discard, theirs)
	began := clock.Now()
	for line := frameOf(frameBytes, v.pieces[0]); len(line) > 0 && !over(c)(); {
		n := min(len(line), mib/4)
		theirs.Write(line[:n])
		line = line[n:]
		at := clock.Now()
		until(t, clock, func() bool { return clock.Now().Sub(at) > silentMax-5*time.Second || over(c)() })
	}
	if err := <-ended; err != nil || clock.Now().Sub(began) < 2*idleMax {
		t.Errorf("after %s: %v", clock.Now().Sub(began), err)
	}
	laptop.checkWhole(t, v)
	c.end(nil)
}

// Time that this side spends on its own disk is not the other side's silence.
func TestABusyDiskIsNotSilence(t *testing.T) {
	clock := fakes.NewClock(time.Now())
	mine, theirs := net.Pipe()
	c := newConn(mine, clock)
	go io.Copy(io.Discard, theirs)
	for range 4 * readAhead {
		go theirs.Write(frameOf(frameBytes, []byte("piece"))) // more than what waits for a busy side
	}
	start := clock.Now()
	until(t, clock, func() bool { return len(c.in) == readAhead && clock.Now().Sub(start) > 3*silentMax || over(c)() })
	if over(c)() {
		t.Fatalf("closed: %v", c.why)
	}
	c.end(nil)
}

// data.md §6.6: a machine that only pings does not hold a transfer for ever.
func TestEndlessPings(t *testing.T) {
	clock := fakes.NewClock(time.Now())
	v := newVersion(t, "data/a.bin", 1, 9*mib)
	mine, theirs := net.Pipe()
	c := newConn(mine, clock)
	ended := make(chan error, 1)
	go func() {
		ended <- c.transfer(context.Background(), contract.DataTransfer{Set: v.set, To: laptopID}, laptopID, newShelf(), new(progress))
	}()
	go io.Copy(io.Discard, theirs)
	go func() {
		for {
			if _, err := theirs.Write(frameOf(framePing, nil)); err != nil {
				return
			}
		}
	}()
	took := until(t, clock, over(c))
	if err := <-ended; !isLost(err) || !about(took, idleMax) {
		t.Errorf("after %s: %v", took, err)
	}
}

// data.md §6.6: the machine closes a connection on which nothing was asked for dataPipeIdleMs, and the next transfer opens a
// new one.
func TestAnIdlePipeCloses(t *testing.T) {
	clock := fakes.NewClock(time.Now())
	a, b := newVersion(t, "data/a.bin", 1, 3*mib), newVersion(t, "data/b.bin", 2, 3*mib)
	w := newWorld(t, newShelf(a, b), newShelf())
	w.clock = clock
	w.serve()
	p := w.pipe()
	if err := p.Run(ctxFor(t, time.Minute), w.transfer(a.set, laptopID, machineID)); err != nil {
		t.Fatal(err)
	}
	if took := until(t, clock, func() bool { return p.kept() == nil }); !about(took, idleMax) {
		t.Errorf("the pipe stayed %s", took)
	}
	if err := p.Run(ctxFor(t, time.Minute), w.transfer(b.set, laptopID, machineID)); err != nil {
		t.Fatal(err)
	}
	w.machine.checkWhole(t, b)
	if n := w.dialled(); n != 2 {
		t.Errorf("%d connections, want 2", n)
	}
}

// data.md §6.6: between two transfers the machine has nothing to say but an empty ping, and the laptop too closes a connection that
// nobody uses.
func TestAPipeThatRests(t *testing.T) {
	v := newVersion(t, "data/a.bin", 1, 3*mib)
	for _, c := range []struct {
		name string
		says []byte
		want time.Duration
	}{
		{"a machine that only pings", frameOf(framePing, nil), idleMax},
		{"a ping with bytes", frameOf(framePing, make([]byte, mib)), 0},
		{"a piece", frameOf(frameBytes, v.pieces[0]), 0},
		{"a wish", messageOf(t, contract.DataPipeMessage{Type: contract.DataPipeWant, Manifest: true}), 0},
		{"a kind from later", frameOf(9, make([]byte, mib)), 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			clock := fakes.NewClock(time.Now())
			mine, theirs := net.Pipe()
			conn := newConn(mine, clock)
			conn.prove()
			conn.rest(true)
			go io.Copy(io.Discard, theirs)
			go func() {
				for {
					if _, err := theirs.Write(c.says); err != nil {
						return
					}
				}
			}()
			if took := until(t, clock, over(conn)); !about(took, c.want) || c.want == 0 && took > pingAfter {
				t.Errorf("it stayed %s, want %s", took, c.want)
			}
		})
	}
}

// A line that died while it was kept costs a third of dataPipeOpenMs, and then a new one is opened.
func TestAKeptLineThatIsDead(t *testing.T) {
	clock := fakes.NewClock(time.Now())
	a, b := newVersion(t, "data/a.bin", 1, 3*mib), newVersion(t, "data/b.bin", 2, 3*mib)
	w := newWorld(t, newShelf(a, b), newShelf())
	w.clock = clock
	dead := &deaf{gone: make(chan struct{})}
	w.line = func(nc net.Conn) io.ReadWriteCloser {
		if dead.Conn != nil {
			return nc
		}
		dead.Conn = nc
		return dead
	}
	w.serve()
	p := w.pipe()
	if err := p.Run(ctxFor(t, time.Minute), w.transfer(a.set, laptopID, machineID)); err != nil {
		t.Fatal(err)
	}
	close(dead.gone)
	done := make(chan error, 1)
	go func() { done <- p.Run(ctxFor(t, time.Minute), w.transfer(b.set, laptopID, machineID)) }()
	if took := untilBy(t, clock, openMax*2/3, func() bool { return w.dialled() == 2 }); took < openMax/3 {
		t.Errorf("a new line after %s", took)
	}
	if err := <-done; err != nil {
		t.Error(err)
	}
	w.machine.checkWhole(t, b)
}

// deaf is a line on which nothing arrives any more once gone is closed, as after a sleep.
type deaf struct {
	net.Conn
	gone chan struct{}
}

func (d *deaf) Write(p []byte) (int, error) {
	select {
	case <-d.gone:
		return len(p), nil
	default:
		return d.Conn.Write(p)
	}
}
