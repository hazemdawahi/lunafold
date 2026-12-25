package ports

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// procDir is where Linux shows its sockets and processes.
const procDir = "/proc"

func hasProc() bool {
	_, err := os.Stat(filepath.Join(procDir, "net", "tcp"))
	return err == nil
}

// procSockets reads the listening TCP sockets from <proc>/net/tcp and tcp6; a kernel without IPv6 has no tcp6.
func procSockets(proc string) ([]Socket, error) {
	var out []Socket
	for _, name := range []string{"tcp", "tcp6"} {
		data, err := os.ReadFile(filepath.Join(proc, "net", name))
		if errors.Is(err, fs.ErrNotExist) && name == "tcp6" {
			continue
		}
		if err != nil {
			return nil, err
		}
		for i, line := range strings.Split(string(data), "\n") {
			f := strings.Fields(line)
			if i == 0 || len(f) < 10 || f[3] != "0A" { // the title; 0A: listening
				continue
			}
			s, err := procSocket(f)
			if err != nil {
				return nil, fmt.Errorf("/proc/net/%s: %w", name, err)
			}
			out = append(out, s)
		}
	}
	return out, nil
}

// procSocket reads the fields of one line: local address (1), uid (7) and inode (9), see proc(5).
func procSocket(f []string) (Socket, error) {
	host, number, _ := strings.Cut(f[1], ":")
	ip, err := hex.DecodeString(host)
	port, perr := strconv.ParseUint(number, 16, 16)
	uid, uerr := strconv.ParseUint(f[7], 10, 32)
	inode, ierr := strconv.ParseUint(f[9], 10, 64)
	if err := errors.Join(err, perr, uerr, ierr); err != nil {
		return Socket{}, err
	}
	// Each four bytes are one number in the byte order of the machine, which is little endian on both of ours.
	for word := range slices.Chunk(ip, 4) {
		slices.Reverse(word)
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return Socket{}, fmt.Errorf("address %q", host)
	}
	return Socket{Addr: netip.AddrPortFrom(addr.Unmap(), uint16(port)), UID: uint32(uid), Inode: inode}, nil
}

// procLabels finds the programs that hold the sockets inodes in <proc>/<pid>/fd, as far as this user may look. Of several
// that share one, the oldest names it.
func procLabels(proc string, inodes []uint64) map[uint64]Label {
	links := map[string]uint64{}
	for _, inode := range inodes {
		links["socket:["+strconv.FormatUint(inode, 10)+"]"] = inode
	}
	found := map[uint64]Label{}
	entries, _ := os.ReadDir(proc)
	var pids []int
	for _, e := range entries {
		if pid, err := strconv.Atoi(e.Name()); err == nil {
			pids = append(pids, pid)
		}
	}
	slices.Sort(pids)
	for _, pid := range pids {
		dir := filepath.Join(proc, strconv.Itoa(pid))
		fds, _ := os.ReadDir(filepath.Join(dir, "fd"))
		for _, fd := range fds {
			link, _ := os.Readlink(filepath.Join(dir, "fd", fd.Name()))
			inode, ok := links[link]
			if _, known := found[inode]; !ok || known {
				continue
			}
			// The program's file, not the name in comm: a Node program calls itself MainThread there.
			var l Label
			if exe, err := os.Readlink(filepath.Join(dir, "exe")); err == nil {
				l.Program = filepath.Base(strings.TrimSuffix(exe, " (deleted)"))
			}
			cwd, _ := os.Readlink(filepath.Join(dir, "cwd"))
			l.Cwd = strings.TrimSuffix(cwd, " (deleted)")
			found[inode] = l
		}
		if len(found) == len(links) {
			break
		}
	}
	return found
}
