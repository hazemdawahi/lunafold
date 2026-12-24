package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
)

// endLeft waits until no process has mark in its command line, its environment, its program's path or its folder. What is
// still there after agentExitWaitMs is named and ended. In a container mark is "": every process counts but the first one
// and this one, however it hides, and none is ended here, since the container ends them all.
func endLeft(ctx context.Context, mark string) (string, error) {
	for end := time.Now().Add(contract.AgentExitWaitMs * time.Millisecond); ; time.Sleep(200 * time.Millisecond) {
		found, err := marked(ctx, mark)
		if err != nil {
			return "", fmt.Errorf("the processes cannot be read: %w", err)
		}
		if len(found) == 0 {
			return "", nil
		}
		if time.Now().Before(end) {
			continue
		}
		var name string
		for pid, command := range found {
			name = command
			if p, err := os.FindProcess(pid); err == nil && mark != "" {
				_ = p.Kill()
			}
		}
		for tries := 0; mark != "" && len(found) > 0 && tries < 50; tries++ { // it takes a moment to be gone
			time.Sleep(100 * time.Millisecond)
			if found, err = marked(ctx, mark); err != nil {
				return "", fmt.Errorf("the processes cannot be read: %w", err)
			}
		}
		return name, nil
	}
}

// marked are the processes with mark, by their number, each with its command.
func marked(ctx context.Context, mark string) (map[int]string, error) {
	found := map[int]string{}
	if runtime.GOOS == "linux" {
		dirs, err := filepath.Glob("/proc/[0-9]*")
		for _, dir := range dirs {
			pid, _ := strconv.Atoi(filepath.Base(dir))
			command, _ := os.ReadFile(filepath.Join(dir, "cmdline"))
			environ, _ := os.ReadFile(filepath.Join(dir, "environ"))
			program, _ := os.Readlink(filepath.Join(dir, "exe"))
			cwd, _ := os.Readlink(filepath.Join(dir, "cwd"))
			if pid != 1 && pid != os.Getpid() && strings.Contains(string(command)+"\n"+string(environ)+"\n"+program+"\n"+cwd, mark) {
				found[pid] = filepath.Base(program)
			}
		}
		return found, err
	}
	argv := []string{"/bin/ps", "-axEww", "-o", "pid=,command="}
	if runtime.GOOS == "windows" {
		argv = []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
			`Get-CimInstance Win32_Process | ForEach-Object { "$($_.ProcessId) $($_.ExecutablePath) $($_.CommandLine)" }`}
	}
	out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).Output()
	if err != nil {
		return nil, err
	}
	lines := bufio.NewScanner(bytes.NewReader(out))
	lines.Buffer(nil, len(out)+1)
	for lines.Scan() {
		number, rest, _ := strings.Cut(strings.TrimSpace(lines.Text()), " ")
		pid, err := strconv.Atoi(number)
		if err != nil || pid == os.Getpid() || !strings.Contains(rest, mark) {
			continue
		}
		command, _, _ := strings.Cut(rest, " ")
		found[pid] = filepath.Base(command)
	}
	return found, lines.Err()
}
