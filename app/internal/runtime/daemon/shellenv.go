//go:build darwin || linux

package daemon

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/jobs/store"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// envCall is `lunafold __env <marker>`, which only shellEnv starts.
const envCall = "__env"

// EnvCall runs that call, with the arguments of this program: it prints the environment as one JSON text between two lines
// with the marker. A list of bytes: a value need not be UTF-8.
func EnvCall(args []string, out io.Writer) bool {
	if len(args) != 2 || args[0] != envCall {
		return false
	}
	list := [][]byte{}
	for _, kv := range os.Environ() {
		list = append(list, []byte(kv))
	}
	text, _ := json.Marshal(list)
	fmt.Fprintf(out, "\n%s\n%s\n%s\n", args[1], text, args[1]) // in one write: something of the start files can still talk
	return true
}

// shellEnv is the environment of the owner's own terminal, from his shell (config.md §7). It is kept in memory and nowhere
// else, and no log, error or message has a word of it.
type shellEnv struct {
	program string // this one
	home    string
	own     func() []string // the daemon's environment
	clock   contract.Clock
	log     *slog.Logger
	limit   time.Duration   // runShellEnvMs
	life    context.Context // of the daemon: nothing that the shell started outlives it

	turn chan struct{} // it guards what follows, and one shell at a time runs
	kept []string
	at   time.Time
	seen string // startFiles then

	mu  sync.Mutex
	hid []string // what secrets returns
}

func newShellEnv(program, home string, own func() []string, clock contract.Clock, log *slog.Logger) *shellEnv {
	return &shellEnv{program: program, home: home, own: own, clock: clock, log: log, limit: contract.RunShellEnvMs * time.Millisecond,
		life: context.Background(), turn: make(chan struct{}, 1)}
}

// until ends what the shell leaves behind with the daemon.
func (e *shellEnv) until(life context.Context) {
	e.turn <- struct{}{}
	e.life = life
	<-e.turn
}

// get returns the environment for a command. asked is false when the shell gave none: then it is the daemon's own.
func (e *shellEnv) get(ctx context.Context) (env []string, asked bool, err error) {
	select {
	case e.turn <- struct{}{}:
		defer func() { <-e.turn }()
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
	now := time.UnixMilli(e.clock.Now().UnixMilli()) // the clock on the wall: the other one can stand still in a sleep
	age := now.Sub(e.at)
	if e.kept != nil && age >= 0 && age < contract.RunShellEnvKeepMs*time.Millisecond && e.seen == e.startFiles(e.kept) {
		return slices.Clone(e.kept), true, nil
	}
	e.kept = nil
	got, err := e.ask(ctx)
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	if err != nil {
		e.log.Warn("the owner's shell gave no environment", "error", err.Error())
		env = forCommand(e.own())
		e.hide(env)
		return env, false, nil
	}
	e.kept, e.at, e.seen = forCommand(got), now, e.startFiles(got)
	e.hide(e.kept)
	return slices.Clone(e.kept), true, nil
}

func (e *shellEnv) hide(env []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, v := range store.EnvSecrets(env) {
		if !slices.Contains(e.hid, v) {
			e.hid = append(e.hid, v)
		}
	}
}

// secrets are the values in all environments that get returned that no output of a job may show: a command keeps the one that it
// began with. The outputs of all jobs ask for them, so nobody waits here for a shell that is being asked.
func (e *shellEnv) secrets() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.hid)
}

// agentKeys never reach a kept command (jobs.md §4).
var agentKeys = []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"}

// forCommand takes out what is Lunafold's or the agent's, and what is only true of the shell that was asked.
func forCommand(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return strings.HasPrefix(name, "LUNAFOLD_") || slices.Contains(agentKeys, name) || slices.Contains([]string{"PWD", "OLDPWD", "SHLVL", "_"}, name)
	})
}

// valueOf is the last value of a name.
func valueOf(env []string, name string) string {
	for _, kv := range slices.Backward(env) {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v
		}
	}
	return ""
}

// inFront puts folders before the PATH of env.
func inFront(env, folders []string) []string {
	if len(folders) == 0 {
		return env
	}
	path := strings.Join(folders, ":")
	if old := valueOf(env, "PATH"); old != "" {
		path += ":" + old
	}
	return append(slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "PATH=") }), "PATH="+path)
}

// startFiles tells the state of all files that a shell reads at its start: another text means that one of them changed.
func (e *shellEnv) startFiles(env []string) string {
	zsh, fish := cmp.Or(valueOf(env, "ZDOTDIR"), e.home), filepath.Join(cmp.Or(valueOf(env, "XDG_CONFIG_HOME"), filepath.Join(e.home, ".config")), "fish")
	var files []string
	for _, name := range []string{".zshenv", ".zprofile", ".zshrc", ".zlogin"} {
		files = append(files, filepath.Join(zsh, name))
	}
	for _, name := range []string{".zshenv", ".profile", ".bash_profile", ".bash_login", ".bashrc"} {
		files = append(files, filepath.Join(e.home, name))
	}
	files = append(files, filepath.Join(fish, "config.fish"), filepath.Join(fish, "fish_variables"), "/etc/environment", "/etc/profile", "/etc/bashrc",
		"/etc/bash.bashrc", "/etc/zshenv", "/etc/zprofile", "/etc/zshrc", "/etc/zlogin", "/etc/paths", "/etc/fish/config.fish")
	for _, folder := range []string{filepath.Join(fish, "conf.d"), "/etc/fish/conf.d", "/etc/profile.d", "/etc/paths.d", "/etc/zsh"} {
		in, _ := os.ReadDir(folder)
		for _, f := range in {
			files = append(files, filepath.Join(folder, f.Name()))
		}
	}
	var b strings.Builder
	for _, file := range files {
		if st, err := os.Stat(file); err == nil {
			fmt.Fprintln(&b, file, st.Size(), st.ModTime().UnixNano())
		}
	}
	return b.String()
}

var errNoAnswer = errors.New("it did not answer")

// ask starts the shell, which has a session of its own and no terminal.
func (e *shellEnv) ask(ctx context.Context) ([]string, error) {
	shell := e.shell(ctx)
	if shell == "" {
		return nil, errors.New("there is none")
	}
	marker := "lunafold-" + rand.Text()
	program := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`").Replace(e.program)
	cmd := exec.Command(shell, "-i", "-l", "-c", `"`+program+`" `+envCall+" "+marker)
	cmd.Dir, cmd.Env = e.home, forCommand(e.own())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	from, to, err := os.Pipe()
	if err != nil {
		return nil, errNoAnswer
	}
	cmd.Stdout = to
	err = cmd.Start()
	to.Close()
	if err != nil {
		from.Close()
		return nil, errors.New("it did not start")
	}
	type answer struct {
		env []string
		err error
	}
	said := make(chan answer, 1)
	go func() {
		env, err := readEnv(from, marker)
		said <- answer{env, err}
		_, _ = io.Copy(io.Discard, from) // whoever still talks is not to wait for a reader
	}()
	limit, cancel := context.WithTimeout(e.life, e.limit)
	end := func() {
		cancel()
		endSession(cmd.Process.Pid)
		_ = cmd.Wait() // only now: its number is its session's as long as nobody waited for it
		from.Close()
	}
	select {
	case a := <-said:
		// What the start files left in the background has the rest of the time, such as a zcompile: half of its file would harm.
		go func() { <-limit.Done(); end() }()
		return a.env, a.err
	case <-limit.Done():
	case <-ctx.Done():
	}
	end()
	return nil, errNoAnswer
}

// envMax is far more than any system gives a program.
const envMax = 64 << 20

// readEnv finds what EnvCall wrote in everything that a shell and its start files say, and keeps nothing else.
func readEnv(from io.Reader, marker string) ([]string, error) {
	in := bufio.NewReaderSize(from, 64<<10)
	for whole := true; ; {
		line, err := in.ReadSlice('\n')
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return nil, errNoAnswer
		}
		if whole && err == nil && string(bytes.TrimSpace(line)) == marker {
			break
		}
		whole = err == nil
	}
	var list [][]byte
	if json.NewDecoder(io.LimitReader(in, envMax)).Decode(&list) != nil || len(list) == 0 { // the error could name a part of it
		return nil, errNoAnswer
	}
	env := make([]string, len(list))
	for i, kv := range list {
		env[i] = string(kv)
	}
	return env, nil
}

// shell is the owner's: SHELL, else the one of his account.
func (e *shellEnv) shell(ctx context.Context) string {
	if s := valueOf(e.own(), "SHELL"); filepath.IsAbs(s) {
		return s
	}
	me, err := user.Current()
	if err != nil {
		return ""
	}
	ask := []string{"getent", "passwd", me.Uid}
	if runtime.GOOS == "darwin" {
		ask = []string{"/usr/bin/dscl", ".", "-read", "/Users/" + me.Username, "UserShell"}
	}
	ctx, cancel := context.WithTimeout(ctx, e.limit)
	defer cancel()
	out, _ := proc.Output(ctx, time.Second, os.Environ(), ask[0], ask[1:]...)
	s := strings.TrimSpace(string(out))
	if s = strings.TrimSpace(s[strings.LastIndexByte(s, ':')+1:]); !filepath.IsAbs(s) {
		return ""
	}
	return s
}

// endSession ends every process of a session. fish gives each program a group of its own, so the group alone is not enough.
func endSession(sid int) {
	for range 3 { // one that is starting another one just now
		found := false
		for _, pid := range processes() {
			if s, err := unix.Getsid(pid); err == nil && s == sid && pid != os.Getpid() {
				found = unix.Kill(pid, unix.SIGKILL) == nil && pid != sid || found
			}
		}
		if !found {
			return
		}
	}
}
