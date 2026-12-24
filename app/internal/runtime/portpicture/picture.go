// Package portpicture takes a picture of a page that a program on this machine serves on its loopback, for a screen that cannot
// reach that program (contracts/DECISIONS.md D-854, D-855). It fetches its browser once. Nothing calls it yet.
package portpicture

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// User is a user of this machine.
type User struct{ UID, GID uint32 }

// Options say where the browser lies and how long things may take. One Taker works in a Dir.
type Options struct {
	Dir     string  // the browser's home, as Dir/<version>/; every folder above it lets User through
	LibDir  string  // a folder with libraries that only the browser needs; "": none
	Release Release // from Pinned
	Browser string  // the path of this program instead of a fetched one
	// User is the browser's, for a caller that is root, and nobody else's: all that runs as this user ends after each picture.
	// nil: the browser runs as the caller.
	User         *User
	TempDir      string // holds one folder for each picture while it is taken, and none of another Taker; "": the system's
	Client       *http.Client
	FetchTimeout time.Duration
	Total        time.Duration // one picture, without the fetch and the wait for its turn
	LoadWait     time.Duration // from the page's answer to the picture, at most
	QuietFor     time.Duration // so long without a request, and the page counts as ready
	MaxBytes     int64         // of one picture
	Clock        func() time.Time
	Log          *slog.Logger
}

// Request is what to take: the screen of a phone with this width and height that shows the page at /.
type Request struct {
	Port          int
	Width, Height int
	Scale         float64 // pixels for each point of the width
	Dark          bool
}

func (s Request) check() error {
	bad := func(field, reason string) error {
		return contract.Errorf(contract.CodeInvalidRequest, "%s %s", field, reason).
			WithDetails(map[string]any{"field": field, "reason": reason})
	}
	switch {
	case s.Port < 1 || s.Port > 65535:
		return bad("port", "is no port")
	case s.Width < 1 || s.Height < 1 || !(s.Scale > 0):
		return bad("size", "is empty")
	}
	return nil
}

// Picture is what the page looked like. Title comes from the page: show it as text only.
type Picture struct {
	Data          []byte
	MimeType      string
	Width, Height int // in pixels
	Title         string
	Status        int // of the page's answer, such as 500
	TakenAt       time.Time
}

// What can go wrong. Each is a *contract.Error; the ones with the code unavailable tell themselves apart by details.reason.
var (
	ErrUnsupported error = contract.NewError(contract.CodeNotSupported, "This machine cannot take a picture of a page.").
			WithDetails(map[string]any{"capability": "picture"})
	ErrFetch    error = contract.NewError(contract.CodeInstallFailed, "The browser that takes the picture could not be downloaded.")
	ErrNoRoom   error = contract.NewError(contract.CodeInsufficientStorage, "The disk has no room for the browser that takes the picture.")
	ErrClosed         = unavailable("port_closed", "Nothing listens on this port any more.")
	ErrNoAnswer       = unavailable("no_page", "This port does not show a web page.")
	ErrAway           = unavailable("page_left", "The page leads to another address, away from this machine.")
	ErrSlow           = unavailable("too_slow", "The page took too long.")
	ErrBrowser        = unavailable("browser_ended", "The browser that takes the picture ended too early.")
	ErrTooLarge error = contract.NewError(contract.CodeTooLarge, "The picture is too large.")
)

func unavailable(reason, message string) error {
	return contract.NewError(contract.CodeUnavailable, message).WithDetails(map[string]any{"reason": reason})
}

// Taker takes pictures, one at a time.
type Taker struct {
	o    Options
	turn chan struct{} // holds one: the picture that is taken now
	// Only who has the turn reads and writes these three.
	noSandbox bool // the browser said that it has no sandbox here
	renewed   bool // a fetched browser that did not start is gone
	tidy      bool // older versions, and what a killed process left, are gone

	mu    sync.Mutex
	fetch *fetch // the one under way
}

// New makes a Taker. It starts nothing.
func New(o Options) *Taker {
	if o.Client == nil {
		o.Client = http.DefaultClient
	}
	if o.Clock == nil {
		o.Clock = time.Now
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	return &Taker{o: o, turn: make(chan struct{}, 1)}
}

// Take opens the page and returns its picture. A second call waits for its turn. When ctx ends, Take returns its error; the
// browser is gone by then, but a fetch goes on for the next call.
func (t *Taker) Take(ctx context.Context, s Request) (Picture, error) {
	if err := s.check(); err != nil {
		return Picture{}, err
	}
	began := time.Now()
	p, err := t.take(ctx, s)
	if ctx.Err() != nil {
		return Picture{}, ctx.Err()
	}
	log := t.o.Log.With("ms", time.Since(began).Milliseconds())
	if err != nil {
		known := new(contract.Error)
		if !errors.As(err, &known) {
			log.Warn("picture: the browser failed", "error", err)
			err = ErrBrowser
		} else {
			log.Info("picture: none", "code", known.Code, "reason", known.Details["reason"])
		}
		return Picture{}, err
	}
	log.Info("picture: taken", "bytes", len(p.Data), "status", p.Status)
	return p, nil
}

func (t *Taker) take(ctx context.Context, s Request) (Picture, error) {
	if !supported {
		return Picture{}, ErrUnsupported
	}
	if err := t.listens(ctx, s.Port); err != nil { // before a fetch for nothing
		return Picture{}, err
	}
	program, err := t.program(ctx)
	if err != nil {
		return Picture{}, err
	}
	select {
	case t.turn <- struct{}{}:
		defer func() { <-t.turn }()
	case <-ctx.Done():
		return Picture{}, ctx.Err()
	}
	ctx, cancel := context.WithTimeoutCause(ctx, t.o.Total, ErrSlow)
	defer cancel()
	p, err := t.open(ctx, program, s)
	if errors.Is(err, errNoSandbox) && !t.noSandbox {
		t.o.Log.Info("picture: the browser has no sandbox here, its own user stands in for it")
		t.noSandbox = true
		p, err = t.open(ctx, program, s)
	}
	if (errors.Is(err, errStart) || errors.Is(err, syscall.ENOEXEC)) && t.o.Browser == "" && !t.renewed {
		// A file of it may be damaged: the next call fetches it. Once, for a new one may not start either.
		t.renewed = true
		t.remove(filepath.Join(t.o.Dir, t.o.Release.Version))
	}
	switch {
	case ctx.Err() != nil && err != nil:
		return Picture{}, context.Cause(ctx)
	case errors.Is(err, syscall.ENOSPC):
		return Picture{}, ErrNoRoom
	case err != nil:
		return Picture{}, err
	}
	if !t.tidy && t.o.Browser == "" {
		t.tidy = true
		t.dropOlder()
	}
	return p, nil
}

func (t *Taker) remove(dir string) {
	if err := os.RemoveAll(dir); err != nil {
		t.o.Log.Warn("picture: a folder is still there", "error", err)
	}
}

// listens reports ErrClosed when no program listens on the port, at neither address of localhost.
func (t *Taker) listens(ctx context.Context, port int) error {
	ctx, cancel := context.WithTimeoutCause(ctx, t.o.Total, ErrSlow)
	defer cancel()
	for _, host := range []string{"127.0.0.1", "::1"} {
		conn, err := new(net.Dialer).DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
		if err == nil {
			return conn.Close()
		}
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
	}
	return ErrClosed
}

// tries are the ways to make a picture small enough, the best first.
var tries = []struct {
	scale   float64
	quality int
}{{1, 80}, {1, 60}, {1, 40}, {0.5, 60}, {0.25, 60}}

// open starts the browser, takes the picture and ends the browser.
func (t *Taker) open(ctx context.Context, program string, s Request) (Picture, error) {
	b, err := t.start(ctx, program)
	if err != nil {
		return Picture{}, err
	}
	p := &page{ctx: ctx, b: b, open: map[string]bool{}}
	picture, err := p.picture(s, t.o)
	if cerr := b.close(); cerr != nil {
		t.o.Log.Warn("picture: the browser's folder is still there", "error", cerr)
	}
	if errors.Is(err, errEnded) && p.target == "" { // before it saw a page, so its words hold nothing of one
		if strings.Contains(b.said.String(), "No usable sandbox") {
			return Picture{}, errNoSandbox
		}
		return Picture{}, fmt.Errorf("%w: %.300q", errStart, b.said.String())
	}
	return picture, err
}

func (p *page) picture(s Request, o Options) (Picture, error) {
	if err := p.attach(); err != nil {
		return Picture{}, err
	}
	screen := func(scale float64) error {
		return p.call("Emulation.setDeviceMetricsOverride", params{
			"width": s.Width, "height": s.Height, "deviceScaleFactor": s.Scale * scale, "mobile": true}, nil)
	}
	if err := screen(1); err != nil {
		return Picture{}, err
	}
	scheme := "light"
	if s.Dark {
		scheme = "dark"
	}
	if err := p.call("Emulation.setEmulatedMedia", params{
		"features": []params{{"name": "prefers-color-scheme", "value": scheme}}}, nil); err != nil {
		return Picture{}, err
	}
	if err := p.navigate("http://localhost:" + strconv.Itoa(s.Port) + "/"); err != nil {
		return Picture{}, err
	}
	if err := p.settle(o.LoadWait, o.QuietFor); err != nil {
		return Picture{}, err
	}
	scale := 1.0
	for _, try := range tries {
		if try.scale != scale {
			scale = try.scale
			if err := screen(scale); err != nil {
				return Picture{}, err
			}
		}
		var shot struct{ Data []byte }
		if err := p.call("Page.captureScreenshot", params{"format": "jpeg", "quality": try.quality}, &shot); err != nil {
			return Picture{}, err
		}
		if int64(len(shot.Data)) > o.MaxBytes {
			continue
		}
		size, err := jpeg.DecodeConfig(bytes.NewReader(shot.Data))
		if err != nil {
			return Picture{}, err
		}
		title, err := p.title()
		if err != nil {
			return Picture{}, err
		}
		return Picture{Data: shot.Data, MimeType: "image/jpeg", Width: size.Width, Height: size.Height,
			Title: title, Status: p.status, TakenAt: o.Clock()}, nil
	}
	return Picture{}, ErrTooLarge
}
