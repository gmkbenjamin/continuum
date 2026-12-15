//go:build windows

package proc

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	createNewProcessGroup = 0x00000200
	detachedProcess       = 0x00000008
	createNoWindow        = 0x08000000
)

func newCommand(ctx context.Context, name string, args ...string) (*exec.Cmd, error) {
	path, err := exec.LookPath(name)
	if err != nil || !IsWindowsBatch(path) {
		return exec.CommandContext(ctx, name, args...), nil
	}
	shell, err := WindowsCommandShell()
	if err != nil {
		return nil, err
	}
	line, err := WindowsCommandLine(path, append([]string{name}, args...), shell)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, shell)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line}
	return cmd, nil
}

// WindowsCommandShell resolves the interpreter used for Windows batch scripts.
func WindowsCommandShell() (string, error) {
	shell := os.Getenv("ComSpec")
	if shell == "" {
		shell = "cmd.exe"
	}
	return exec.LookPath(shell)
}

func hideWindow(cmd *exec.Cmd) {
	setWindowFlags(cmd, createNoWindow)
}

func detach(cmd *exec.Cmd) {
	setWindowFlags(cmd, createNewProcessGroup|detachedProcess)
}

// OwnSession keeps a signal meant for Continuum from reaching cmd. A hidden
// command (CommandContext) already has a console of its own, so Ctrl+C in
// Continuum's console doesn't reach it: nothing to add.
func OwnSession(cmd *exec.Cmd) {}

func setWindowFlags(cmd *exec.Cmd, flags uint32) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags = flags
}

// Alive reports whether pid exists.
func Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}

// Info returns the parent pid and executable name of pid.
func Info(pid int) (ppid int, name string, ok bool) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, "", false
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if int(e.ProcessID) == pid {
			return int(e.ParentProcessID), windows.UTF16ToString(e.ExeFile[:]), true
		}
	}
	return 0, "", false
}

func extraDirs(home string) []string {
	var dirs []string
	if home != "" {
		dirs = append(dirs,
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, "AppData", "Roaming", "npm"),
			filepath.Join(home, "AppData", "Local", "Programs"),
			filepath.Join(home, ".bun", "bin"),
		)
	}
	if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
		dirs = append(dirs, filepath.Join(localAppData, "Microsoft", "WinGet", "Links"))
	}
	return dirs
}

func candidates(dir, name string) []string {
	return []string{
		filepath.Join(dir, name+".exe"),
		filepath.Join(dir, name+".cmd"),
		filepath.Join(dir, name),
	}
}

// Process is one entry of List.
type Process struct {
	PID  int
	Args []string
	Line string
}

// List returns every process, reading full command lines for processes
// readable by the current user and falling back to the executable name.
func List() ([]Process, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	var ps []Process
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		pid := int(e.ProcessID)
		name := windows.UTF16ToString(e.ExeFile[:])
		if args := Args(pid); len(args) > 0 {
			ps = append(ps, Process{PID: pid, Args: args, Line: strings.Join(args, " ")})
		} else {
			ps = append(ps, Process{PID: pid, Args: []string{name}, Line: name})
		}
	}
	return ps, nil
}

// Cwd returns the working directory of pid on Windows when readable.
func Cwd(pid int) string { return winCwd(pid) }

// TTY is not meaningful on Windows.
func TTY(pid int) string { return "" }

// ForegroundCommand is not available on Windows.
func ForegroundCommand(tty string) string { return "" }

// State is not available on Windows.
func State(pid int) string { return "" }

// StartTime returns when pid started on Windows.
func StartTime(pid int) (time.Time, bool) {
	if pid <= 0 {
		return time.Time{}, false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return time.Time{}, false
	}
	defer windows.CloseHandle(h)
	var create, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &create, &exit, &kernel, &user); err != nil {
		return time.Time{}, false
	}
	return time.Unix(0, create.Nanoseconds()), true
}

// Node is one process in Tree.
type Node struct {
	PPID int
	Name string
}

// Tree returns every process's parent and executable name, from one
// snapshot. Hooks use it to tell an agent started by another agent. A parent
// id may belong to a process that has exited (its id may even be reused), so
// callers bound their walks up the tree.
func Tree() map[int]Node {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	tree := map[int]Node{}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		tree[int(e.ProcessID)] = Node{PPID: int(e.ParentProcessID), Name: windows.UTF16ToString(e.ExeFile[:])}
	}
	return tree
}
