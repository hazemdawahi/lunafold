package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/text/unicode/norm"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/envfile"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/node"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/restore"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/runner"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/statustext"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/values"
	"github.com/hazemdawahi/lunafold/app/internal/signing"
	lfsync "github.com/hazemdawahi/lunafold/app/internal/sync"
)

// runValues is `lunafold values send|forget|bring|allow|take-back|make` (values.md §7). None of them prints a value.
func runValues(ctx context.Context, e *Env, args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "send":
			return runValuesSend(ctx, e, args[1:])
		case "forget":
			return runValuesForget(ctx, e, args[1:])
		case "bring":
			return runValuesBring(ctx, e, args[1:])
		case "allow":
			return runValuesMay(ctx, e, args[1:], true)
		case "take-back":
			return runValuesMay(ctx, e, args[1:], false)
		case "make":
			return runValuesMake(e, args[1:])
		}
	}
	return usageError{"say what to do with your .env values, for example: lunafold values allow gpu-box shop"}
}

// leftOut says why an environment file is not sent, or stays as it is when values came for it, beside restore.Stays.
var leftOut = map[string]string{
	values.WhyInner:    "it belongs to a project inside this one: send it from there",
	values.WhyPast:     "it is from the project that was there before",
	values.WhyOpen:     "a quote in it never ends",
	values.WhyOpenText: "a quote in the file on the other computer never ends",
	values.WhyInTheWay: "something that is no file stands there",
	values.WhyReadOnly: "you may not change it",
	values.WhyEmpty:    "no name in it has a value",
}

func whyLeft(why string) string {
	return cmp.Or(leftOut[why], restore.Stays[why], "it cannot be written")
}

var outcomes = map[values.Outcome]string{
	values.Sent:    "sealed and sent",
	values.Same:    "sealed for it already",
	values.Other:   "it has the file of another computer; change the one here to send it",
	values.Held:    "it has another text, which stays. To bring it: lunafold yes --code",
	values.There:   "it has this file",
	values.Refused: "not taken, since something changed just now: run this again",
}

// valuesComputer is this computer's half of project values (values.md), for its own hub and by its signed list of machines.
func (e *Env) valuesComputer(ctx context.Context) (*values.Computer, error) {
	api, cfg, err := e.api(ctx)
	if err != nil {
		return nil, err
	}
	d := signing.Open(e.paths().StateDir)
	d.Hub = api
	return &values.Computer{API: api, Dir: e.paths().Root, DeploymentID: cfg.DeploymentID, DeviceID: cfg.DeviceID, Now: e.Now, Book: d}, nil
}

// runValuesSend is `lunafold values send [folder]`: it seals the environment files of the folder's project for each machine
// of the signed list that may have them, and for the recovery code (values.md §4, §12.2).
func runValuesSend(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args)
	if err == nil {
		err = onlyFlags(f)
	}
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return usageError{"expected one folder"}
	}
	c, err := e.valuesComputer(ctx)
	if err != nil {
		return err
	}
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	space, folder, err := spaceOf(cfg.Spaces, strings.Join(pos, "")) // without one: the current folder
	if err != nil {
		return err
	}
	if stays := node.Stays(space, folder); stays != "" {
		return errors.New(stays)
	}
	rep, err := c.Send(ctx, space, folder)
	project := rep.Project.Root
	if project == "" {
		project = space.Name
	}
	if len(rep.Files) > 0 {
		e.printf("%s\n", project)
	} else if err == nil {
		e.printf("%s has no environment file to send\n", project)
	}
	sealed := false
	for _, f := range rep.Files {
		e.printf("  %s: %s\n", f.Name, count(f.Values, "value"))
		for _, m := range slices.Concat([]values.MachineReport{{DeviceID: contract.ToRecovery, Name: "your recovery code"}}, rep.Machines, rep.Computers) {
			if o, ok := f.Outcomes[m.DeviceID]; ok {
				said := outcomes[o]
				if o == values.Refused && f.Ahead > 0 {
					said = "not taken yet: the last one is from a computer whose clock is " + count(int(math.Ceil(f.Ahead.Hours())), "hour") + " ahead. Run this again after that time"
				}
				e.printf("    %s: %s\n", m.Name, said)
				sealed = true
			}
		}
		if of, ok := values.Beside(f.Name); ok {
			e.printf("    it goes to no machine. Take over into %s what you need, then delete it\n", of)
		}
		if lfsync.Allowed(space.NeverSyncOverrides, path.Join(rep.Project.Root, f.Name)) {
			e.printf("    you let it sync (`lunafold spaces allow-secret`): your hub can read it, unless a .gitignore leaves it out\n")
		}
	}
	for _, l := range rep.Left {
		e.printf("  %s is not sent: %s\n", l.Name, whyLeft(l.Why))
	}
	if rep.Cut {
		e.printf("  the project has more than %d files and folders; an environment file further down may be missing here\n", contract.ValueScanEntriesMax)
	}
	for _, m := range rep.Machines {
		if !m.May && len(rep.Files) > 0 {
			e.printf("%s may not have them. To let it: lunafold values allow %s\n", restore.Clean(m.Name), shellWord(m.Name))
		}
	}
	if sealed {
		e.printf("your hub cannot read what is sealed\n")
	}
	return err
}

// runValuesForget is `lunafold values forget [folder]`: the hub deletes what it knows of the files of exactly this folder, and
// this computer sends them with the project around it from then on (values.md §4.6).
func runValuesForget(ctx context.Context, e *Env, args []string) error {
	f, pos, err := flags(args)
	if err == nil {
		err = onlyFlags(f)
	}
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		return usageError{"expected one folder"}
	}
	c, err := e.valuesComputer(ctx)
	if err != nil {
		return err
	}
	cfg, err := e.loadConfig()
	if err != nil {
		return err
	}
	space, folder, err := spaceOf(cfg.Spaces, strings.Join(pos, ""))
	if err != nil {
		return err
	}
	folder = norm.NFC.String(folder)
	if stays := node.Stays(space, folder); stays != "" {
		return errors.New(stays)
	}
	name := cmp.Or(folder, space.Name)
	answer, err := e.ask("Your hub deletes what it has of the .env files of " + name + ", also the copies that only your recovery code opens. Go on? [y/N] ")
	if err != nil {
		return err
	}
	if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
		e.printf("Nothing was changed.\n")
		return nil
	}
	if err := c.Forget(ctx, contract.ValuesProject{SpaceID: space.SpaceID, Root: folder}); err != nil {
		return err
	}
	e.printf("%s: your hub forgot its environment files. They go up again while one of your computers has them. A server that has the values keeps them until you type: lunafold values take-back <server>\n", name)
	return nil
}

func count(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return fmt.Sprintf("%d %s", n, what)
}

// spaceOf finds the workspace that holds a folder of this computer, and the folder's path in there. Both may be spelled in
// another way than the disk does, or lead through links.
func spaceOf(spaces []contract.LocalSpace, folder string) (contract.LocalSpace, string, error) {
	at, err := filepath.Abs(folder)
	if err == nil {
		at, err = filepath.EvalSymlinks(at)
	}
	if err != nil {
		return contract.LocalSpace{}, "", err
	}
	if st, err := os.Stat(at); err != nil || !st.IsDir() {
		return contract.LocalSpace{}, "", errors.New("not a folder")
	}
	var tops []string
	home, _ := os.UserHomeDir()
	for _, s := range spaces {
		tops = append(tops, statustext.Words{Home: home}.Folder(s.Path))
	}
	for in := ""; ; at = filepath.Dir(at) {
		st, err := os.Stat(at)
		if err != nil {
			return contract.LocalSpace{}, "", err
		}
		for _, s := range spaces {
			if top, err := os.Stat(s.Path); err == nil && os.SameFile(st, top) {
				return s, in, nil
			}
		}
		if at == filepath.Dir(at) {
			return contract.LocalSpace{}, "", errors.New("this folder is not in your workspace, which is " + strings.Join(tops, " and "))
		}
		in = path.Join(filepath.Base(at), in)
	}
}

// runValuesMake is `lunafold values make NAME... [--file path]`: random values that nobody sees (values.md §6.3).
func runValuesMake(e *Env, args []string) error {
	f, names, err := flags(args, "file")
	if err == nil {
		err = onlyFlags(f, "file")
	}
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return usageError{"expected the names of the values"}
	}
	file := f["file"]
	if file == "" {
		file = ".env"
	}
	if real, err := filepath.EvalSymlinks(file); err == nil {
		file = real // a link stays, and what it names is changed
	}
	name := filepath.Base(file)
	if !contract.IsValuesFile(name) {
		return errors.New("an environment file is named .env, .env.<something> or .dev.vars; others sync, and a value in them would be readable at your hub")
	}
	dir, err := filepath.Abs(filepath.Dir(file))
	if err == nil {
		dir, err = filepath.EvalSymlinks(dir)
	}
	if err != nil {
		return err
	}
	st, err := os.Stat(dir)
	if err != nil {
		return err
	}
	var owner *contract.FileOwner
	if os.Geteuid() == 0 { // for the agents' user, whose folder it is
		owner = ownerOf(st)
	}
	d, err := lfsync.OpenConfinedDir(dir, false, owner)
	if err != nil {
		return err
	}
	defer d.Close()
	// The index is read here, as for sending: git itself tells root nothing in a folder of another user.
	disk, err := os.OpenRoot("/")
	if err != nil {
		return err
	}
	tracked := envfile.Tracked(disk, filepath.Join(dir, name)[1:])
	disk.Close()
	if tracked {
		return errors.New("git tracks this file (or its index cannot be read), so the next commit would take the values along: use another one, such as --file .env.local")
	}
	var text []byte
	mode := os.FileMode(0o600)
	switch r, err := d.Open(name); {
	case err == nil:
		text, err = io.ReadAll(r)
		if info, serr := r.Stat(); serr == nil {
			mode = info.Mode().Perm()
		}
		r.Close()
		if err != nil {
			return err
		}
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	text, made, err := envfile.Make(text, names, e.onMachine())
	if err != nil {
		return err
	}
	if len(made) == 0 {
		e.printf("%s: there already\n", strings.Join(names, ", "))
		return nil
	}
	if err := d.WriteFile(name, text, false); err != nil {
		return err
	}
	if owner == nil { // one's own file keeps its mode; root changes none by a path in a folder of another user
		if err := os.Chmod(filepath.Join(dir, name), mode); err != nil {
			return err
		}
	}
	if err := d.SyncDir(""); err != nil {
		return err
	}
	e.printf("%s: new in %s\n", strings.Join(made, ", "), file)
	return nil
}

// onMachine reports whether this is a server's container: it has the runner's folder and nobody set up a computer here.
func (e *Env) onMachine() bool {
	if _, err := os.Stat(e.paths().ConfigFile); err == nil {
		return false
	}
	data := e.getenv(runner.EnvData)
	if data == "" {
		data = "/data"
	}
	st, err := os.Stat(filepath.Join(data, "state"))
	return err == nil && st.IsDir()
}
