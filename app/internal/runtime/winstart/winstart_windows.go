package winstart

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/proc"
)

// places are where everything goes. A test has places of its own.
type places struct {
	run, chosen, env string // keys below HKEY_CURRENT_USER; chosen: what the user switched under Startup apps in Settings
	sid              string
	task             string
}

const runName = "Lunafold"

func own() (places, error) {
	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return places{}, fmt.Errorf("who is signed in: %w", err)
	}
	sid := me.User.Sid.String()
	const current = `Software\Microsoft\Windows\CurrentVersion`
	return places{run: current + `\Run`, chosen: current + `\Explorer\StartupApproved\Run`, env: "Environment", sid: sid, task: TaskName(sid)}, nil
}

// Install writes the Run value for program, the full path of lunafoldw.exe, and registers the task. false: Windows
// refused the task, there is none now, and Start fails (D-860). ctx bounds what Windows' own program for tasks takes.
func Install(ctx context.Context, program string) (task bool, err error) {
	p, err := own()
	if err != nil {
		return false, err
	}
	return p.install(ctx, program)
}

// Start has Windows run the task, so the program outlives this one, its terminal and the agent session around them. No
// error means that Windows took the order, not that the program runs: whoever needs it waits for its answer.
func Start(ctx context.Context) error {
	p, err := own()
	if err != nil {
		return err
	}
	return p.start(ctx)
}

// HasTask reports whether this user's task is registered.
func HasTask(ctx context.Context) (bool, error) {
	p, err := own()
	if err != nil {
		return false, err
	}
	return p.hasTask(ctx)
}

// Remove takes away the Run value, the task and the Path entry of program's folder. What is not there is no error. It
// does not stop at one that it cannot remove, and names each of them.
func Remove(ctx context.Context, program string) error {
	p, err := own()
	if err != nil {
		return err
	}
	return p.remove(ctx, program)
}

// PathAdd puts dir first in the user's Path (false: it was there) and tells the open programs. One that is open keeps
// its old Path all the same, unless it listens.
func PathAdd(dir string) (bool, error) {
	p, err := own()
	if err != nil {
		return false, err
	}
	return p.pathAdd(dir)
}

func (p places) install(ctx context.Context, program string) (bool, error) {
	value, err := RunValue(program)
	if err != nil {
		return false, err
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, p.run, registry.SET_VALUE)
	if err != nil {
		return false, fmt.Errorf("the start at sign-in: %w", err)
	}
	defer k.Close()
	if err := k.SetStringValue(runName, value); err != nil {
		return false, fmt.Errorf("the start at sign-in: %w", err)
	}
	if p.register(ctx, program) == nil {
		return true, nil
	}
	_ = schtasks(ctx, "/delete", "/tn", p.task, "/f") // one from before could start another program
	return false, ctx.Err()
}

func (p places) register(ctx context.Context, program string) error {
	f, err := os.CreateTemp("", "lunafold-task-*.xml")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(TaskXML(p.sid, program))
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return schtasks(ctx, "/create", "/tn", p.task, "/xml", f.Name(), "/f")
}

func (p places) start(ctx context.Context) error { return schtasks(ctx, "/run", "/tn", p.task) }

func (p places) remove(ctx context.Context, program string) error {
	var left []error
	if err := p.removeRun(program); err != nil {
		left = append(left, fmt.Errorf(`the value %s in HKEY_CURRENT_USER\%s is still there: %w`, runName, p.run, err))
	}
	if err := p.removeTask(ctx); err != nil {
		left = append(left, fmt.Errorf("the scheduled task %s is still there: %w", p.task, err))
	}
	if err := p.pathRemove(filepath.Dir(program)); err != nil {
		left = append(left, fmt.Errorf("%s is still in your Path: %w", filepath.Dir(program), err))
	}
	return errors.Join(left...)
}

// removeRun leaves a value of the same name that starts another program: it is not ours. With ours goes what the user chose
// for it: one that he had switched off would stay off after another setup.
func (p places) removeRun(program string) error {
	have, err := p.runValue()
	if err != nil || have != "" && !strings.HasPrefix(strings.ToLower(have), strings.ToLower(`"`+program+`"`)) {
		return err
	}
	return errors.Join(deleteRunName(p.run), deleteRunName(p.chosen))
}

// deleteRunName deletes the value Lunafold of key; one that is not there is no error.
func deleteRunName(key string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.SET_VALUE)
	if err == nil {
		defer k.Close()
		err = k.DeleteValue(runName)
	}
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return err
}

// runValue is "" when there is none, or one that is no text.
func (p places) runValue() (string, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, p.run, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer k.Close()
	v, _, err := k.GetStringValue(runName)
	if errors.Is(err, registry.ErrNotExist) || errors.Is(err, registry.ErrUnexpectedType) {
		return "", nil
	}
	return v, err
}

func (p places) removeTask(ctx context.Context) error {
	err := schtasks(ctx, "/delete", "/tn", p.task, "/f")
	if err == nil {
		return nil
	}
	if there, herr := p.hasTask(ctx); herr != nil || !there {
		return herr // its status does not tell "no such task" from "not allowed"
	}
	return fmt.Errorf("%w. Delete it in Task Scheduler as administrator", err)
}

func (p places) hasTask(ctx context.Context) (bool, error) {
	err := schtasks(ctx, "/query", "/tn", p.task)
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && ctx.Err() == nil {
		return false, nil
	}
	return err == nil, err
}

// schtasks runs Windows' own program for tasks, by its full path: a folder in Path could hold another. What it prints is
// in the PC's language and code page, so only its status counts.
func schtasks(ctx context.Context, args ...string) error {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	if err := proc.Command(ctx, filepath.Join(dir, "schtasks.exe"), args...).Run(); err != nil {
		return fmt.Errorf("schtasks.exe %s: %w", args[0], err)
	}
	return nil
}

func (p places) pathAdd(dir string) (bool, error) {
	path, kind, err := p.path()
	if err != nil {
		return false, err
	}
	path, changed := WithDir(path, dir, expand)
	if changed {
		if err := p.setPath(path, kind); err != nil {
			return false, err
		}
	}
	tellOpenPrograms() // also when nothing changed: a call before this one can have been cut here
	return changed, nil
}

func (p places) pathRemove(dir string) error {
	path, kind, err := p.path()
	if err != nil {
		return err
	}
	path, changed := WithoutDir(path, dir, expand)
	if !changed {
		return nil
	}
	if err := p.setPath(path, kind); err != nil {
		return err
	}
	tellOpenPrograms()
	return nil
}

// path is the user's Path as it is stored, and its kind. One that is no text is an error, so nobody writes over it.
func (p places) path() (string, uint32, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, p.env, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return "", registry.EXPAND_SZ, nil
	}
	if err != nil {
		return "", 0, fmt.Errorf("your Path: %w", err)
	}
	defer k.Close()
	v, kind, err := k.GetStringValue("Path")
	if errors.Is(err, registry.ErrNotExist) {
		return "", registry.EXPAND_SZ, nil // the kind Windows itself gives it
	}
	if err != nil {
		return "", 0, fmt.Errorf("your Path: %w", err)
	}
	return v, kind, nil
}

func (p places) setPath(path string, kind uint32) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, p.env, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("your Path: %w", err)
	}
	defer k.Close()
	switch {
	case path == "":
		err = k.DeleteValue("Path")
	case kind == registry.SZ:
		err = k.SetStringValue("Path", path)
	default:
		err = k.SetExpandStringValue("Path", path)
	}
	if err != nil {
		return fmt.Errorf("your Path: %w", err)
	}
	return nil
}

func expand(entry string) string {
	if !strings.Contains(entry, "%") {
		return entry
	}
	v, err := registry.ExpandString(entry)
	if err != nil {
		return entry
	}
	return v
}

var sendMessageTimeout = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")

// tellOpenPrograms tells every open window that the user's variables changed. Explorer then gives new programs the new
// ones. A window that hangs is left out.
// https://learn.microsoft.com/en-us/windows/win32/procthread/environment-variables
func tellOpenPrograms() {
	const (
		hwndBroadcast   = 0xffff
		wmSettingChange = 0x001a
		smtoAbortIfHung = 0x0002
	)
	what, err := windows.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	_, _, _ = sendMessageTimeout.Call(hwndBroadcast, wmSettingChange, 0, uintptr(unsafe.Pointer(what)),
		smtoAbortIfHung, contract.WindowsSettingNoticeMs, 0)
}
