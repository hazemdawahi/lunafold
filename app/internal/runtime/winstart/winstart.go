// Package winstart is how Lunafold starts by itself on a Windows PC (D-427, D-860, D-861; config.md §7): the user's Run
// value at sign-in, a scheduled task for every other start, his Path, and what an update leaves. All of it is the user's
// own: nothing needs an administrator, nothing opens a window, and everything may run twice or be cut anywhere and run
// again. What it writes is decided here, on any system; the calls are in winstart_windows.go.
package winstart

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf16"
)

// maxRunValue is Windows' own limit for a command in the Run key.
// https://learn.microsoft.com/en-us/windows/win32/setupapi/run-and-runonce-registry-keys
const maxRunValue = 260

// arguments make lunafoldw.exe the supervisor.
const arguments = "daemon --supervise"

// RunValue is the command that Windows runs at sign-in.
func RunValue(program string) (string, error) {
	if strings.Contains(program, `"`) || !(len(program) > 2 && program[1:3] == `:\` || strings.HasPrefix(program, `\\`)) {
		return "", fmt.Errorf("not the full path of a program: %s", program)
	}
	v := `"` + program + `" ` + arguments
	if n := len(utf16.Encode([]rune(v))); n > maxRunValue {
		return "", fmt.Errorf("Windows starts a program at sign-in only if its command has at most %d characters, and this one has %d: %s. "+
			"Use a Windows account whose folder has a shorter path", maxRunValue, n, v)
	}
	return v, nil
}

// TaskName is the task's name. Tasks of all users are in one folder, so it has the user's SID.
func TaskName(sid string) string { return "Lunafold-" + sid }

// TaskXML is the task: no trigger, as the user while he is signed in, on battery too, for as long as it takes. It starts
// once more while one of its programs runs: a daemon that was stopped can still be on its way out, and Windows would drop
// the start without a word (IgnoreNew). Of two supervisors only one stays. 4 is normal priority for the processor, the
// disk and the memory; without the line a task gets 7, which is below.
// https://learn.microsoft.com/en-us/windows/win32/taskschd/tasksettings-priority
func TaskXML(sid, program string) []byte {
	var path bytes.Buffer
	_ = xml.EscapeText(&path, []byte(program)) // a Buffer takes everything
	text := `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <Triggers />
  <Principals>
    <Principal id="Author">
      <UserId>` + sid + `</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>Parallel</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>4</Priority>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>` + path.String() + `</Command>
      <Arguments>` + arguments + `</Arguments>
    </Exec>
  </Actions>
</Task>
`
	out := []byte{0xff, 0xfe}
	for _, u := range utf16.Encode([]rune(text)) {
		out = binary.LittleEndian.AppendUint16(out, u)
	}
	return out
}

// WithDir puts dir first in the value of Path, unless an entry names it already (false). expand resolves %NAME%.
func WithDir(path, dir string, expand func(string) string) (string, bool) {
	if _, there := WithoutDir(path, dir, expand); there {
		return path, false
	}
	if path == "" {
		return dir, true
	}
	return dir + ";" + path, true
}

// WithoutDir takes out the entries that name dir (false: there is none). Every other one stays as it is written.
func WithoutDir(path, dir string, expand func(string) string) (string, bool) {
	var keep []string
	entries := strings.Split(path, ";")
	for _, e := range entries {
		if !strings.EqualFold(plainDir(expand(e)), plainDir(dir)) {
			keep = append(keep, e)
		}
	}
	return strings.Join(keep, ";"), len(keep) < len(entries)
}

// plainDir is a folder without what a Path entry may have around it.
func plainDir(entry string) string {
	entry = strings.TrimSpace(entry)
	if len(entry) > 1 && entry[0] == '"' && entry[len(entry)-1] == '"' {
		entry = entry[1 : len(entry)-1]
	}
	return strings.TrimRight(strings.ReplaceAll(entry, "/", `\`), `\`)
}

// asideMark is between a program's name and a number: setup renames a program that runs before it puts the next one there.
const asideMark = ".old-"

// RemoveOld deletes what an update put aside. One that still runs stays for the next time.
func RemoveOld(program string) {
	entries, _ := os.ReadDir(filepath.Dir(program))
	// Looked at after the list: between the two renames of an update the old one is still needed.
	if _, err := os.Lstat(program); err != nil {
		return
	}
	for _, e := range entries {
		if n, ok := strings.CutPrefix(e.Name(), filepath.Base(program)+asideMark); ok {
			if _, err := strconv.Atoi(n); err == nil {
				_ = os.Remove(filepath.Join(filepath.Dir(program), e.Name()))
			}
		}
	}
}
