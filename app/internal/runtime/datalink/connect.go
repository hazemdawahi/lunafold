//go:build darwin || linux

package datalink

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/datapipe"
)

const openMax = contract.DataPipeOpenMs * time.Millisecond

// Connect opens the straight way to a machine whose host the owner adds now: a key of its own, its line on the host, and one
// first try. Every error is a *NoPath, after which neither side has anything of it. There is no second try: a host that
// counts failed sign-ins (fail2ban, PerSourcePenalties of sshd_config(5)) would lock the owner out.
func Connect(ctx context.Context, o Options) (contract.DataReach, error) {
	a, err := o.Host.Address(ctx)
	switch {
	case err != nil:
		return contract.DataReach{}, &NoPath{"address", err}
	case !a.Straight:
		return contract.DataReach{}, &NoPath{Reason: "jump"}
	case !contract.IsDeviceID(o.MachineID) || !contract.IsDeviceID(o.LaptopID):
		return contract.DataReach{}, &NoPath{"address", contract.NewError(contract.CodeInvalidRequest, "this is not a device id")}
	}
	said, err := o.run(ctx, "look", o.Container)
	if err != nil {
		return contract.DataReach{}, err
	}
	docker := said.one("docker")
	switch {
	case docker != "plain" && docker != "sudo":
		return contract.DataReach{}, hostSays(docker)
	case said.one("container") != "running":
		return contract.DataReach{}, &NoPath{Reason: "container"}
	}

	// The folder gets its name after the first try, so Links never names a machine that was not reached.
	folder, fresh := filepath.Join(o.Dir, o.MachineID), filepath.Join(o.Dir, freshPrefix+o.MachineID)
	if err := os.RemoveAll(fresh); err != nil {
		return contract.DataReach{}, noPath(err)
	}
	defer os.RemoveAll(fresh)
	to := datapipe.Address{Host: a.Host, Port: a.Port, User: a.User}
	h, err := datapipe.NewHost(ctx, fresh, o.MachineID, to, said["hostkey"])
	if err != nil {
		return contract.DataReach{}, noPath(err)
	}
	line, err := h.KeyLine(o.LaptopID, o.Container, docker == "sudo")
	if err != nil {
		return contract.DataReach{}, noPath(err)
	}

	added, err := o.run(ctx, "add", line)
	if err == nil {
		err = o.forget(fresh, nil)
	}
	if err == nil {
		err = tryOnce(ctx, h, o.LaptopID, o.MachineID)
	}
	if err == nil {
		err = o.forget(fresh, added["replaced"])
	}
	if err == nil {
		if err = os.Rename(fresh, folder); err == nil { // its config still has the old path in it
			_, err = datapipe.NewHost(ctx, folder, o.MachineID, to, said["hostkey"])
		}
	}
	if err == nil {
		return contract.DataReach{DeviceID: o.MachineID, OwnNetwork: OwnNetwork(a.Host)}, nil
	}
	no := noPath(err)
	if no.Reason == "session" || added != nil {
		// Also when the owner has stopped the add, and where the answer to it was lost.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), openMax)
		defer cancel()
		_, _ = o.run(ctx, "remove", o.LaptopID) // a line that stays opens nothing: its key goes now
		_ = os.RemoveAll(folder)
	}
	return contract.DataReach{}, no
}

// Works reports whether the way that this computer has to a machine still leads to its runner.
func Works(ctx context.Context, o Options) bool {
	folder := filepath.Join(o.Dir, o.MachineID)
	_, there := address(folder)
	return there && contract.IsDeviceID(o.MachineID) && tryOnce(ctx, datapipe.Host{Dir: folder}, o.LaptopID, o.MachineID) == nil
}

// noPath gives an error that has no word yet its word: what cannot stand in ssh's config is the address, and the rest are
// files of this computer.
func noPath(err error) *NoPath {
	var no *NoPath
	switch {
	case errors.As(err, &no):
		return no
	case contract.IsCode(err, contract.CodeInvalidRequest):
		return &NoPath{"address", err}
	}
	return &NoPath{"local", err}
}

// forget removes the folders whose way the new line has ended: this machine's old one, one of the same host and user, and
// those of the replaced keys, which the host does not have any more. It can also name the key of another server, so its host
// keys have to be the same, and the first try has shown by then that they are its own.
func (o Options) forget(fresh string, replaced []string) error {
	here, _ := address(fresh)
	host := hostKeys(fresh)
	entries, err := os.ReadDir(o.Dir)
	for _, e := range entries {
		if !contract.IsDeviceID(e.Name()) {
			continue
		}
		folder := filepath.Join(o.Dir, e.Name())
		where, _ := address(folder)
		key, _ := os.ReadFile(filepath.Join(folder, publicFile))
		over := e.Name() == o.MachineID || where == here
		for _, k := range replaced {
			over = over || strings.Contains(string(key), " "+k+" ") && slices.Equal(hostKeys(folder), host)
		}
		if over {
			err = errors.Join(err, os.RemoveAll(folder))
		}
	}
	return err
}

// hostKeys are the public keys that a folder knows its host by. The name before each is the machine's id.
func hostKeys(folder string) (keys []string) {
	known, _ := os.ReadFile(filepath.Join(folder, knownFile))
	for line := range strings.Lines(string(known)) {
		_, key, _ := strings.Cut(strings.TrimSpace(line), " ")
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// tryOnce asks the machine for a transfer that nobody knows. Only its runner answers that there is none.
func tryOnce(ctx context.Context, h datapipe.Host, laptopID, machineID string) error {
	ctx, cancel := context.WithTimeout(ctx, openMax)
	defer cancel()
	var secret [32]byte
	_, _ = rand.Read(secret[:])
	p := datapipe.NewPipe(datapipe.PipeOptions{Host: h, Self: laptopID})
	defer p.Close()
	err := p.Run(ctx, contract.DataTransfer{TransferID: contract.NewID(contract.IDPrefixDataTransfer, time.Now()),
		From: laptopID, To: machineID, Secret: hex.EncodeToString(secret[:])})
	if contract.IsCode(err, contract.CodeNotFound) {
		return nil
	}
	return &NoPath{"unreached", err}
}
