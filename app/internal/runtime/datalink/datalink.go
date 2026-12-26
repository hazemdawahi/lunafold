package datalink

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datapipe"
)

// The files of a machine's folder that this package reads (data.md §6.2).
const (
	configFile = "config"
	publicFile = "key.pub"
	knownFile  = "known_hosts"
	// freshPrefix is before the machine's id in the name of a folder whose first try has not come back yet.
	freshPrefix = "new-"
)

// Options say which machine, and where things are.
type Options struct {
	Host   Host
	Script string // the text of deploy/data-key.sh
	Dir    string // ~/.lunafold/secrets/data

	LaptopID, MachineID string
	Container           string // the name of the machine's container on the host
}

// NoPath is why there is no straight way to a machine: the data stays where it is, and nothing else fails. Reason is one
// word:
//
//	jump                       the owner's ssh goes through another host or a program
//	address                    ssh's name for the host cannot stand in a config of its own
//	session                    the owner's session did not answer
//	missing, down, denied      Docker there: not installed, not running, or only with a password
//	container                  the machine's container does not run
//	home, folder, file, link, label, readonly, busy
//	                           what of ~/.ssh/authorized_keys is not as it must be (deploy/data-key.sh)
//	local                      this computer could not write its own files
//	unreached                  the first try did not reach the machine's runner
//	system                     this computer's system has no data pipe yet
type NoPath struct {
	Reason string
	Err    error // nil: Reason says it all
}

// hostWords are the reasons that a host can give. Any other text of it goes into no log and no error.
var hostWords = []string{"missing", "down", "denied", "home", "folder", "file", "link", "label", "readonly", "busy"}

func hostSays(word string) *NoPath {
	if slices.Contains(hostWords, word) {
		return &NoPath{Reason: word}
	}
	return &NoPath{"session", errors.New("the host answers with another word than the script's")}
}

func (e *NoPath) Error() string {
	if e.Err == nil {
		return "no straight way to this machine: " + e.Reason
	}
	return "no straight way to this machine: " + e.Reason + ": " + e.Err.Error()
}

func (e *NoPath) Unwrap() error { return e.Err }

// SSHAddress reads what `ssh -G` said of the owner's server: where his ssh goes, by his own configuration.
func SSHAddress(said string) Address {
	a := Address{Straight: true}
	for line := range strings.Lines(said) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch key {
		case "hostname":
			a.Host = value
		case "user":
			a.User = value
		case "port":
			a.Port, _ = strconv.Atoi(value)
		case "proxyjump", "proxycommand":
			a.Straight = a.Straight && value == "none"
		}
	}
	return a
}

// OwnNetwork reports whether host is in the network that this computer is in now, so that no provider counts the bytes: its
// address is in the subnet of one of the network cards, or it is one name with .local, which only a neighbour answers to. That an
// address is private says nothing: a server behind a VPN has one too, and so has the VPN's own card here.
func OwnNetwork(host string) bool {
	if a, err := netip.ParseAddr(host); err == nil {
		return slices.ContainsFunc(subnets(), func(p netip.Prefix) bool { return p.Contains(a.Unmap().WithZone("")) })
	}
	name, ok := strings.CutSuffix(strings.ToLower(strings.TrimSuffix(host, ".")), ".local")
	return ok && name != "" && !strings.Contains(name, ".")
}

// subnets are the networks that this computer's cards are in. A test sets others.
var subnets = func() (all []netip.Prefix) {
	cards, _ := net.Interfaces()
	for _, c := range cards {
		if c.Flags&net.FlagUp == 0 || c.Flags&net.FlagBroadcast == 0 || c.Flags&(net.FlagPointToPoint|net.FlagLoopback) != 0 || isTunnel(c.Name) {
			continue
		}
		addrs, _ := c.Addrs()
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				all = append(all, p.Masked())
			}
		}
	}
	return all
}

// isTunnel reports a card that a program made, and that can broadcast like a real one: of ZeroTier, of OpenVPN with a bridge.
func isTunnel(name string) bool {
	_, err := os.Stat("/sys/class/net/" + name + "/tun_flags") // Linux says it by itself
	return err == nil || slices.ContainsFunc([]string{"utun", "tun", "tap", "ppp", "ipsec", "wg", "zt", "feth", "tailscale", "ham"},
		func(kind string) bool { return strings.HasPrefix(name, kind) })
}

// Links are the machines that this computer has a key for that worked, for its report (data-moves.md §3.4). One that refused it
// lately is not among them, so its files take another way.
func Links(dir string) ([]contract.DataReach, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	var links []contract.DataReach
	for _, e := range entries {
		if !contract.IsDeviceID(e.Name()) {
			continue
		}
		folder := filepath.Join(dir, e.Name())
		if where, ok := address(folder); ok && !(datapipe.Host{Dir: folder}).Refused(time.Now()) {
			host, _, _ := strings.Cut(where, "\n")
			links = append(links, contract.DataReach{DeviceID: e.Name(), OwnNetwork: OwnNetwork(host)})
		}
	}
	return links, nil
}

// address is the part of a folder's config that says where the machine is, from the host's name on.
func address(folder string) (string, bool) {
	config, err := os.ReadFile(filepath.Join(folder, configFile))
	if err != nil {
		return "", false
	}
	_, rest, ok := strings.Cut(string(config), "HostName ")
	where, _, ends := strings.Cut(rest, "  HostKeyAlias ")
	return where, ok && ends
}

// Folders are the machines that this computer has a folder for, also one that leads nowhere any more. Each has the address in
// its config as the owner's ssh takes it, "" where there is none.
func Folders(dir string) (map[string]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	all := map[string]string{}
	for _, e := range entries {
		if contract.IsDeviceID(e.Name()) {
			where, _ := address(filepath.Join(dir, e.Name()))
			all[e.Name()] = ""
			if f := strings.Fields(where); len(f) == 5 && f[1] == "Port" && f[3] == "User" {
				all[e.Name()] = "ssh://" + f[4] + "@" + net.JoinHostPort(f[0], f[2])
			}
		}
	}
	return all, err
}

// Disconnect takes the line off the host and this computer's folder away. The folder goes in any case, and then the line of a
// host that did not answer opens nothing. Host nil: nobody can reach it. Without a folder nothing on the host is this
// machine's: a line there is that of the machine that came after it.
func Disconnect(ctx context.Context, o Options) error {
	if !contract.IsDeviceID(o.MachineID) {
		return contract.NewError(contract.CodeInvalidRequest, "this is not a device id")
	}
	folder, fresh := filepath.Join(o.Dir, o.MachineID), filepath.Join(o.Dir, freshPrefix+o.MachineID)
	var line error
	if _, err := os.Lstat(folder); err == nil && o.Host != nil {
		_, line = o.run(ctx, "remove", o.LaptopID)
	}
	return errors.Join(line, os.RemoveAll(folder), os.RemoveAll(fresh))
}

// facts are what the script said: each key with its values.
type facts map[string][]string

func (f facts) one(key string) string {
	if v := f[key]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// run runs the script on the host. An answer without an outcome was cut off. A login can print a text of its own before it.
func (o Options) run(ctx context.Context, args ...string) (facts, error) {
	out, err := o.Host.Run(ctx, o.Script, args, nil)
	said := facts{}
	for line := range strings.Lines(string(out)) {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			said[key] = append(said[key], value)
		}
	}
	switch word := said.one("outcome"); {
	case word == "ok":
		return said, nil
	case word != "":
		return nil, hostSays(word)
	case err == nil:
		err = errors.New("the answer was cut off")
	}
	return nil, &NoPath{Reason: "session", Err: err}
}
