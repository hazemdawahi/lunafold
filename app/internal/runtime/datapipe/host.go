package datapipe

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// The files of a Host's folder (data.md §6.2). ssh-keygen leaves the public part of the key beside it.
const (
	keyFile        = "key"
	knownHostsFile = "known_hosts"
	configFile     = "config"
	refusedFile    = "refused" // the machine refused the key when this was written
)

// Address is where ssh finds a machine. It comes from the laptop's own files, never from the router.
type Address struct {
	Host string
	Port int
	User string
}

// Host is a machine this laptop has a data pipe to.
type Host struct {
	Dir string // ~/.lunafold/secrets/data/<the machine's deviceId>
}

// What may stand in the ssh config, in known_hosts and in the key's line (data.md §6.1, §6.2). Nothing here can start with a
// dash, end a line or a quote, or be a token of ssh's.
var (
	hostForm      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]*$`)
	userForm      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9._-]*$`)
	keyForm       = regexp.MustCompile(`^([a-z0-9@.-]+ [A-Za-z0-9+/]+=*)( .*)?$`)
	containerForm = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	noFolder      = regexp.MustCompile(`["\\\x00-\x1f\x7f]|\$\{`)
)

func isDevice(id string) bool {
	ulid, ok := strings.CutPrefix(id, contract.IDPrefixDevice)
	return ok && contract.IsULID(ulid)
}

// NewHost writes what ssh needs to reach a machine: a key of its own, the machine's host keys as they were read when it was
// added (lines of its /etc/ssh/ssh_host_*_key.pub), and the config. A key that is there stays; the rest is written anew.
func NewHost(ctx context.Context, dir, machineID string, a Address, hostKeys []string) (Host, error) {
	known := ""
	for _, k := range hostKeys {
		m := keyForm.FindStringSubmatch(strings.TrimSpace(k))
		if m == nil {
			return Host{}, contract.NewError(contract.CodeInvalidRequest, "this is not a host key")
		}
		known += machineID + " " + m[1] + "\n"
	}
	switch {
	case known == "":
		return Host{}, contract.NewError(contract.CodeInvalidRequest, "a machine needs its host key")
	case !isDevice(machineID):
		return Host{}, contract.NewError(contract.CodeInvalidRequest, "this is not a device id")
	case !hostForm.MatchString(a.Host) || !userForm.MatchString(a.User) || a.Port < 1 || a.Port > 65535:
		return Host{}, contract.NewError(contract.CodeInvalidRequest, "this address cannot stand in an ssh config")
	case !filepath.IsAbs(dir) || noFolder.MatchString(dir):
		return Host{}, contract.NewError(contract.CodeInvalidRequest, "the folder's path cannot stand in an ssh config")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Host{}, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return Host{}, err
	}
	h := Host{Dir: dir}
	if err := h.makeKey(ctx); err != nil {
		return Host{}, err
	}
	if err := h.write(knownHostsFile, known); err != nil {
		return Host{}, err
	}
	if err := os.Remove(filepath.Join(dir, refusedFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Host{}, err
	}
	return h, h.write(configFile, sshConfig(dir, machineID, a))
}

// Refused reports whether the machine refused the key less than dataRefusedKeyMs ago, so that nobody tries it now.
func (h Host) Refused(now time.Time) bool {
	was, err := os.Stat(filepath.Join(h.Dir, refusedFile))
	return err == nil && now.Sub(was.ModTime()).Abs() < contract.DataRefusedKeyMs*time.Millisecond
}

// refuse notes that the machine refused the key now. A folder that is gone stays gone.
func (h Host) refuse(now time.Time) {
	name := filepath.Join(h.Dir, refusedFile)
	if os.WriteFile(name, nil, 0o600) == nil {
		_ = os.Chtimes(name, now, now)
	}
}

// sshConfig is the whole of what ssh reads (data.md §6.2).
func sshConfig(dir, machineID string, a Address) string {
	dir = strings.ReplaceAll(dir, "%", "%%")
	return fmt.Sprintf(`Host data
  HostName %s
  Port %d
  User %s
  HostKeyAlias %s
  IdentityFile "%s/%s"
  IdentitiesOnly yes
  IdentityAgent none
  UserKnownHostsFile "%s/%s"
  GlobalKnownHostsFile /dev/null
  StrictHostKeyChecking yes
  UpdateHostKeys no
  BatchMode yes
  PreferredAuthentications publickey
  RequestTTY no
  ConnectTimeout %d
  Ciphers ^aes128-gcm@openssh.com
  LogLevel ERROR
`, a.Host, a.Port, a.User, machineID, dir, keyFile, dir, knownHostsFile, contract.DataPipeOpenMs/1000)
}

// makeKey makes the key unless it is there. Its name appears last, so a key that is there is whole.
func (h Host) makeKey(ctx context.Context) error {
	key, fresh := filepath.Join(h.Dir, keyFile), filepath.Join(h.Dir, "new-"+keyFile)
	if _, err := os.Lstat(key); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, left := range []string{fresh, fresh + ".pub"} { // ssh-keygen asks before it writes over a file
		if err := os.Remove(left); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if out, err := exec.CommandContext(ctx, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "lunafold-data", "-f", fresh).CombinedOutput(); err != nil {
		return fmt.Errorf("ssh-keygen: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if err := os.Rename(fresh+".pub", key+".pub"); err != nil {
		return err
	}
	return os.Rename(fresh, key)
}

func (h Host) write(name, text string) error {
	fresh := filepath.Join(h.Dir, "new-"+name)
	if err := os.WriteFile(fresh, []byte(text), 0o600); err != nil {
		return err
	}
	return os.Rename(fresh, filepath.Join(h.Dir, name))
}

// KeyLine is the line for the authorized_keys of the host's user (data.md §6.1): this key may start the runner's end of the
// pipe in the container, and nothing else. sudo: that user reaches docker only through sudo, which must not ask.
func (h Host) KeyLine(laptopID, container string, sudo bool) (string, error) {
	pub, err := os.ReadFile(filepath.Join(h.Dir, keyFile+".pub"))
	if err != nil {
		return "", err
	}
	key := keyForm.FindStringSubmatch(strings.TrimSpace(string(pub)))
	if key == nil || !isDevice(laptopID) || !containerForm.MatchString(container) {
		return "", contract.NewError(contract.CodeInvalidRequest, "this cannot stand in authorized_keys")
	}
	docker := "docker"
	if sudo {
		docker = "sudo -n docker"
	}
	return fmt.Sprintf(`restrict,command="%s exec -i %s lunafold runner data-pipe" %s lunafold-data:%s`, docker, container, key[1], laptopID), nil
}
