package ports

import (
	"context"
	"errors"
	"maps"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// A Mac has no /proc, and only the tests run a machine there: lsof says the same about this user's programs. The kernel's
// address of a socket stands for its inode.

// lsof returns the open files that args choose, each with its fields by lsof's letters (p, c, u, t, d, n).
func lsof(args ...string) ([]map[byte]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), ms(contract.PortLabelTimeoutMs))
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/lsof", append([]string{"-nPwa"}, args...)...).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && len(exit.Stderr) == 0 {
		err = nil // it did not find all it was asked for, as a process that just ended: what it found counts
	}
	if err != nil {
		return nil, err
	}
	var files []map[byte]string
	process := map[byte]string{}
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		switch k, v := line[0], line[1:]; k {
		case 'p':
			process = map[byte]string{k: v}
		case 'c', 'u':
			process[k] = v
		case 'f':
			files = append(files, maps.Clone(process))
		default:
			if len(files) > 0 {
				files[len(files)-1][k] = v
			}
		}
	}
	return files, nil
}

func lsofListening(fields string) ([]map[byte]string, error) {
	return lsof("-u", strconv.Itoa(os.Getuid()), "-iTCP", "-sTCP:LISTEN", fields)
}

func lsofSockets() ([]Socket, error) {
	files, err := lsofListening("-Fputdn")
	if err != nil {
		return nil, err
	}
	var out []Socket
	for _, f := range files {
		host, number, err := net.SplitHostPort(f['n'])
		if host == "*" && f['t'] == "IPv4" {
			host = "0.0.0.0"
		} else if host == "*" {
			host = "::"
		}
		addr, aerr := netip.ParseAddr(host)
		port, perr := strconv.ParseUint(number, 10, 16)
		uid, uerr := strconv.ParseUint(f['u'], 10, 32)
		inode, ierr := strconv.ParseUint(f['d'], 0, 64)
		if errors.Join(err, aerr, perr, uerr, ierr) == nil {
			out = append(out, Socket{Addr: netip.AddrPortFrom(addr.Unmap(), uint16(port)), UID: uint32(uid), Inode: inode})
		}
	}
	return out, nil
}

func lsofLabels(inodes []uint64) map[uint64]Label {
	found, holds := map[uint64]Label{}, map[string][]uint64{}
	files, _ := lsofListening("-Fpcd")
	for _, f := range files {
		if inode, err := strconv.ParseUint(f['d'], 0, 64); err == nil && slices.Contains(inodes, inode) {
			found[inode] = Label{Program: f['c']}
			holds[f['p']] = append(holds[f['p']], inode)
		}
	}
	if len(holds) == 0 {
		return found
	}
	files, _ = lsof("-d", "cwd", "-p", strings.Join(slices.Collect(maps.Keys(holds)), ","), "-Fpn")
	for _, f := range files {
		for _, inode := range holds[f['p']] {
			found[inode] = Label{Program: found[inode].Program, Cwd: f['n']}
		}
	}
	return found
}
