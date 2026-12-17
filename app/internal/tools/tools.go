//go:build tools

// Package tools pins the third-party modules the Lunafold app builders will
// need, so go.mod and go.sum list them before any code imports them. It is
// never built: `go mod tidy` reads it, `go build` and `go test` skip it.
//
// Every module path and version here was checked on proxy.golang.org.
// The ACP client is written by hand (contracts/stream.md, docs/research),
// so no ACP SDK is listed.
package tools

import (
	// Daemon WebSocket client to the router (/v1/ws/device).
	_ "github.com/coder/websocket"
	// File watching for local spaces (FSEvents/inotify).
	_ "github.com/fsnotify/fsnotify"
	// NFC path normalization (state.md path rules).
	_ "golang.org/x/text/unicode/norm"
	// Terminal handling for the agent wrapper.
	_ "golang.org/x/term"
	// Low-level syscalls (flock, xattr, signals).
	_ "golang.org/x/sys/unix"
	// errgroup for supervised goroutines.
	_ "golang.org/x/sync/errgroup"
	// Semantic-version comparison (agent CLI and tooling versions).
	_ "golang.org/x/mod/semver"
	// Pseudo-terminal for wrapped agent TUIs.
	_ "github.com/creack/pty"
	// Menu-bar item on macOS (cgo).
	_ "fyne.io/systray"
	// Keychain / Secret Service access (SecretStore).
	_ "github.com/zalando/go-keyring"
	// .gitignore / never-sync pattern matching.
	_ "github.com/go-git/go-git/v5/plumbing/format/gitignore"
	// Local sync index and outbox. (No chunking library: chunks are fixed-size, D-76.)
	_ "go.etcd.io/bbolt"
)
