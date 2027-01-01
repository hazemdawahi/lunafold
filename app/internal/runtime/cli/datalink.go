package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datalink"
)

const dataLinkUsage = "data-link connect --ssh <[user@]host> --machine <deviceId> | data-link disconnect [--ssh <[user@]host> --machine <deviceId>]... (deploy/data-key.sh on stdin)"

// dataKeyScriptMax is more than data-key.sh ever has.
const dataKeyScriptMax = 1 << 20

// dataLinkAnswer is what setup reads. Reason: a word of datalink.NoPath, or `older`, where the server or the hub does not
// know big files yet.
type dataLinkAnswer struct {
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
}

// dataLinkLeft is a line that stays on a server that nobody reached. It opens nothing: its key is gone.
type dataLinkLeft struct {
	Host string `json:"host"`
	Line string `json:"line"` // how the line ends
}

// runDataLink is `lunafold data-link connect` and `disconnect` (data-moves.md §10), which setup calls while the owner is at the
// keyboard: the key with which big files go straight to a server is put there, or taken away. It asks nothing, answers in one
// JSON object, and stands in no help text. That there is no way is an answer and no failure.
func runDataLink(ctx context.Context, e *Env, args []string) error {
	usage := usageError{"expected data-link connect or data-link disconnect"}
	if len(args) == 0 {
		return usage
	}
	servers, ok := dataServers(args[1:])
	connect := args[0] == "connect" && len(args) == 5
	if !ok || !connect && args[0] != "disconnect" {
		return usage
	}
	script, err := io.ReadAll(io.LimitReader(e.Stdin, dataKeyScriptMax))
	if err != nil {
		return err
	}
	o := datalink.Options{Script: string(script), Dir: filepath.Join(e.paths().SecretsDir, "data"), Container: "lunafold-machine"}
	if connect {
		o.MachineID = args[4]
		return e.printJSON(e.connectData(ctx, o, args[2]))
	}
	left, err := e.disconnectData(ctx, o, servers)
	if err != nil {
		return err
	}
	return e.printJSON(struct {
		Left []dataLinkLeft `json:"left"`
	}{left})
}

// dataServers reads each `--ssh <[user@]host> --machine <deviceId>`: the address of a server by its id.
func dataServers(args []string) (map[string]string, bool) {
	servers := map[string]string{}
	for ; len(args) >= 4 && args[0] == "--ssh" && args[2] == "--machine"; args = args[4:] {
		if !sshDestRE.MatchString(args[1]) || !contract.IsDeviceID(args[3]) {
			return nil, false
		}
		servers[args[3]] = args[1]
	}
	return servers, len(args) == 0
}

// connectData leaves a way that works as it is. The hub is asked first, so a server that does not know big files is left alone.
func (e *Env) connectData(ctx context.Context, o datalink.Options, dest string) dataLinkAnswer {
	if !e.bigFiles() {
		return dataLinkAnswer{Reason: "asleep"} // no key goes to a server for a way that nothing uses
	}
	api, cfg, err := e.api(ctx)
	if err != nil {
		return dataLinkAnswer{Reason: "local"}
	}
	ask, cancel := context.WithTimeout(ctx, contract.SetupHttpTimeoutMs*time.Millisecond)
	defer cancel()
	st, err := api.Status(ask)
	if err != nil {
		return dataLinkAnswer{Reason: "hub"}
	}
	if !slices.ContainsFunc(st.Devices, func(d contract.Device) bool {
		return d.DeviceID == o.MachineID && d.RevokedAt == nil && slices.Contains(d.Capabilities, contract.CapabilityData)
	}) {
		return dataLinkAnswer{Reason: "older"}
	}
	o.LaptopID = cfg.DeviceID
	if datalink.Works(ctx, o) {
		return dataLinkAnswer{OK: true}
	}

	// One connection for all of it, so that a password is asked for once: the add's own, or one that ends here. The folder's
	// name is short: a socket's path has a limit.
	here := *e
	if here.getenv(envSSHSocket) == "" {
		if dir, err := os.MkdirTemp("/tmp", "lunafold-"); err == nil {
			defer os.RemoveAll(dir)
			here.master = filepath.Join(dir, "s")
			here.sshOptions = []string{"-o", fmt.Sprintf("ControlPersist=%d", contract.AddLookTimeoutMs/1000)}
			defer func() {
				end, cancel := context.WithTimeout(context.WithoutCancel(ctx), contract.AddConnectTimeoutMs*time.Millisecond)
				defer cancel()
				_ = here.RunInput(end, strings.NewReader(""), io.Discard, io.Discard, "ssh", "-O", "exit", "-o", "ControlPath="+here.master, "--", dest)
			}()
		}
	}
	o.Host = sshHost{&here, dest}
	_, err = datalink.Connect(ctx, o)
	var no *datalink.NoPath
	switch {
	case err == nil:
		return dataLinkAnswer{OK: true}
	case errors.As(err, &no):
		return dataLinkAnswer{Reason: no.Reason}
	}
	return dataLinkAnswer{Reason: "local"}
}

// disconnectData ends every way of this computer. A server in `known` is reached at the owner's address, each other one at the
// address that its folder has. Nothing asks, and a server that does not answer is over in a moment.
func (e *Env) disconnectData(ctx context.Context, o datalink.Options, known map[string]string) ([]dataLinkLeft, error) {
	if cfg, err := e.loadConfig(); err == nil { // without it nobody knows the line, and the folders go all the same
		o.LaptopID = cfg.DeviceID
	}
	servers, err := datalink.Folders(o.Dir)
	if err != nil {
		return nil, err
	}
	for id, dest := range known {
		if _, there := servers[id]; there {
			servers[id] = dest
		}
	}
	quiet := *e
	quiet.Stderr = io.Discard
	quiet.sshOptions = []string{"-o", "BatchMode=yes", "-o", fmt.Sprintf("ConnectTimeout=%d", contract.AddConnectTimeoutMs/1000)}
	ctx, cancel := context.WithTimeout(ctx, 2*contract.AddConnectTimeoutMs*time.Millisecond)
	defer cancel()
	ids := slices.Sorted(maps.Keys(servers))
	failed := make([]error, len(ids))
	var all sync.WaitGroup
	for i, id := range ids {
		all.Go(func() {
			one := o
			one.MachineID = id
			if at := servers[id]; at != "" {
				one.Host = sshHost{&quiet, at}
			}
			failed[i] = datalink.Disconnect(ctx, one)
			if one.Host == nil {
				failed[i] = errors.Join(failed[i], errors.New("no address"))
			}
		})
	}
	all.Wait()
	left := []dataLinkLeft{}
	for i, id := range ids {
		if _, err := os.Lstat(filepath.Join(o.Dir, id)); err == nil {
			return nil, fmt.Errorf("the key for a server could not be deleted: %w", failed[i])
		}
		if failed[i] != nil {
			left = append(left, dataLinkLeft{Host: servers[id], Line: "lunafold-data:" + o.LaptopID})
		}
	}
	return left, nil
}

// sshHost is a server over the owner's own ssh.
type sshHost struct {
	e    *Env
	dest string
}

func (h sshHost) Run(ctx context.Context, script string, args []string, stdin []byte) ([]byte, error) {
	command := "sh -s --"
	for _, a := range args {
		if strings.ContainsAny(a, "'\\!\n") {
			return nil, contract.NewError(contract.CodeInvalidRequest, "this cannot stand in a command")
		}
		command += " '" + a + "'"
	}
	var out bytes.Buffer
	err := h.e.ssh(ctx, false, h.dest, command, io.MultiReader(strings.NewReader(script), bytes.NewReader(stdin)), &out)
	return out.Bytes(), err
}

func (h sshHost) Address(ctx context.Context) (datalink.Address, error) {
	said, err := h.e.Command(ctx, "ssh", "-G", "--", h.dest)
	return datalink.SSHAddress(said), err
}
