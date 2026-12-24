package sync

import (
	"encoding/binary"
	"strings"
	"unicode/utf16"
)

// The rules of the Windows watcher that need no Windows: what a full buffer of ReadDirectoryChangesW says, and which
// paths of the space it is about (D-426).

// What happened to an entry (FILE_ACTION_*).
const (
	entryRemoved    = 2
	entryModified   = 3
	entryRenamedOld = 4 // the name before; the name after is an event of its own
)

// changedName is one event: a path below the watched folder, with `\` between its names.
type changedName struct {
	name   string
	action uint32
}

// changedNames reads the FILE_NOTIFY_INFORMATION records in buf: where the next one starts, the action, the length of the
// name in bytes, the name in UTF-16. It gives none when a record is damaged: the caller then scans everything, as after
// lost events.
func changedNames(buf []byte) []changedName {
	var list []changedName
	for len(buf) >= 12 {
		next, size := binary.LittleEndian.Uint32(buf), binary.LittleEndian.Uint32(buf[8:])
		if size == 0 || size%2 != 0 || uint64(size) > uint64(len(buf)-12) {
			return nil
		}
		units := make([]uint16, size/2)
		for i := range units {
			units[i] = binary.LittleEndian.Uint16(buf[12+2*i:])
		}
		list = append(list, changedName{name: string(utf16.Decode(units)), action: binary.LittleEndian.Uint32(buf[4:])})
		if next == 0 {
			return list
		}
		if next < 12+size || uint64(next) > uint64(len(buf)) {
			return nil
		}
		buf = buf[next:]
	}
	return nil
}

// toldPaths turns events into paths of the space, each once, with `/` and long names. long gives the long form of a path
// that has short names in it, if its entry is there; isDir asks the disk whether a path is a folder.
func toldPaths(events []changedName, long func(p string) (string, bool), isDir func(p string) bool, skip func(rel string) bool) []string {
	var told []string
	seen := map[string]bool{}
	for _, ev := range events {
		p := longName(ev, long)
		rel := strings.ReplaceAll(p, `\`, "/")
		if seen[rel] || skip != nil && skippedBelow(rel, skip) {
			continue
		}
		// A folder's own times change with every entry in it, and that entry has an event.
		if ev.action == entryModified && strings.Count(p, `\`) == strings.Count(ev.name, `\`) && p != "" && isDir(p) {
			continue
		}
		seen[rel] = true
		told = append(told, rel)
	}
	return told
}

// longName is the path of ev with long names. A program that opened a file by its short name is told of by that name,
// under which the scan would take the file for a new one. Where nobody can say the long name any more, it is the nearest
// folder above whose name is known, "" for the space itself.
func longName(ev changedName, long func(p string) (string, bool)) string {
	p := ev.name
	if shortName(p[strings.LastIndexByte(p, '\\')+1:]) && (ev.action == entryRemoved || ev.action == entryRenamedOld) {
		p = folderOf(p) // another file may have the short name by now
	}
	for p != "" {
		short := false
		for name := range strings.SplitSeq(p, `\`) {
			short = short || shortName(name)
		}
		if !short {
			break
		}
		if l, ok := long(p); ok {
			return l
		}
		p = folderOf(p)
	}
	return p
}

func folderOf(p string) string { return p[:max(strings.LastIndexByte(p, '\\'), 0)] }

// skippedBelow reports whether rel is in a folder that skip leaves out. The folder itself is told, as on Linux: skip
// answers for folders only, and rel can be a file of that name.
func skippedBelow(rel string, skip func(rel string) bool) bool {
	for d := parentOf(rel); d != ""; d = parentOf(d) {
		if skip(d) {
			return true
		}
	}
	return false
}

// lastNames is the end of the path p with as many names as rel has.
func lastNames(p, rel string) string {
	names, n := strings.Split(p, `\`), strings.Count(rel, `\`)+1
	return strings.Join(names[max(len(names)-n, 0):], `\`)
}
