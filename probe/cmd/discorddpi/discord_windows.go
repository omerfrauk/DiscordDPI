package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"discorddpi/probe/internal/launcher"
)

const (
	discordExe = "Discord.exe"

	queryLimitedInformation = 0x1000
	processTerminate        = 0x0001
	processCommandLine      = 60 // ProcessCommandLineInformation
	commandLineCapacity     = 1 << 16
	longPath                = 1 << 15

	quitTimeout = 10 * time.Second
	quitPoll    = 200 * time.Millisecond
)

var (
	ntQueryInformationProcess = syscall.NewLazyDLL("ntdll.dll").NewProc("NtQueryInformationProcess")
	queryFullProcessImageName = syscall.NewLazyDLL("kernel32.dll").NewProc("QueryFullProcessImageNameW")
)

// discord is the desktop app installed under root, normally %LOCALAPPDATA%\Discord.
type discord struct{ root string }

func (d discord) Installed() bool {
	_, _, err := d.command()
	return err == nil
}

// command returns the program that opens Discord and its leading arguments.
func (d discord) command() (string, []string, error) {
	update := filepath.Join(d.root, "Update.exe")
	if _, err := os.Stat(update); err == nil {
		return update, []string{"--processStart", discordExe, "--process-start-args"}, nil
	}
	versions, err := filepath.Glob(filepath.Join(d.root, "app-*", discordExe))
	if err != nil || len(versions) == 0 {
		return "", nil, errors.New("Discord is not installed")
	}
	return slices.MaxFunc(versions, compareVersions), nil, nil
}

// compareVersions orders paths like ...\app-1.0.9\Discord.exe by version.
func compareVersions(a, b string) int { return slices.Compare(version(a), version(b)) }

func version(path string) []int {
	name := strings.TrimPrefix(filepath.Base(filepath.Dir(path)), "app-")
	var numbers []int
	for part := range strings.SplitSeq(name, ".") {
		number, _ := strconv.Atoi(part) // anything else sorts as the oldest
		numbers = append(numbers, number)
	}
	return numbers
}

func proxyURL(port int) string { return fmt.Sprintf("http://127.0.0.1:%d", port) }

func proxyArgument(port int) string { return "--proxy-server=" + proxyURL(port) }

func (d discord) Launch(port int) error {
	program, args, err := d.command()
	if err != nil {
		return err
	}
	cmd := exec.Command(program, append(args, proxyArgument(port))...)
	cmd.Dir = d.root
	// Discord's updater reads these variables and not the argument.
	cmd.Env = append(os.Environ(), "HTTPS_PROXY="+proxyURL(port), "HTTP_PROXY="+proxyURL(port))
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func (d discord) State(port int) launcher.DiscordState {
	state := launcher.NotRunning
	for _, pid := range d.processes() {
		line := commandLine(pid)
		if strings.Contains(line, "--type=") {
			continue // a helper of the main process
		}
		if !slices.Contains(strings.Fields(strings.ReplaceAll(line, `"`, " ")), proxyArgument(port)) {
			return launcher.Unproxied
		}
		state = launcher.Proxied
	}
	return state
}

// Quit ends Discord's processes: closing its window would only hide it in the tray.
func (d discord) Quit(ctx context.Context) bool {
	deadline := time.After(quitTimeout)
	for {
		running := d.processes()
		if len(running) == 0 {
			return true
		}
		for _, pid := range running {
			terminate(pid)
		}
		select {
		case <-ctx.Done():
			return false
		case <-deadline:
			return len(d.processes()) == 0
		case <-time.After(quitPoll):
		}
	}
}

// processes returns every Discord.exe that runs from root.
func (d discord) processes() []uint32 {
	prefix := strings.ToLower(d.root) + `\`
	var found []uint32
	_ = eachProcess(func(entry *syscall.ProcessEntry32) {
		if strings.EqualFold(syscall.UTF16ToString(entry.ExeFile[:]), discordExe) &&
			strings.HasPrefix(strings.ToLower(imagePath(entry.ProcessID)), prefix) {
			found = append(found, entry.ProcessID)
		}
	})
	return found
}

func eachProcess(visit func(*syscall.ProcessEntry32)) error {
	snapshot, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(snapshot)
	entry := syscall.ProcessEntry32{}
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = syscall.Process32First(snapshot, &entry); err == nil; err = syscall.Process32Next(snapshot, &entry) {
		visit(&entry)
	}
	return nil
}

// running reports whether pid exists. Unlike opening the process, this also works
// for one that belongs to another user. When in doubt it says yes.
func running(pid uint32) bool {
	found := false
	err := eachProcess(func(entry *syscall.ProcessEntry32) { found = found || entry.ProcessID == pid })
	return found || err != nil
}

func imagePath(pid uint32) string {
	handle, err := syscall.OpenProcess(queryLimitedInformation, false, pid)
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(handle)
	buffer := make([]uint16, longPath)
	size := uint32(len(buffer))
	ok, _, _ := queryFullProcessImageName.Call(uintptr(handle), 0,
		uintptr(unsafe.Pointer(&buffer[0])), uintptr(unsafe.Pointer(&size)))
	if ok == 0 {
		return ""
	}
	return syscall.UTF16ToString(buffer[:size])
}

// unicodeString mirrors UNICODE_STRING; its text follows it in the same buffer.
type unicodeString struct {
	length, capacity uint16 // in bytes
	text             *uint16
}

func commandLine(pid uint32) string {
	handle, err := syscall.OpenProcess(queryLimitedInformation, false, pid)
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(handle)
	buffer := make([]uint64, commandLineCapacity/8) // uint64 for alignment
	var used uint32
	status, _, _ := ntQueryInformationProcess.Call(uintptr(handle), processCommandLine,
		uintptr(unsafe.Pointer(&buffer[0])), commandLineCapacity, uintptr(unsafe.Pointer(&used)))
	line := (*unicodeString)(unsafe.Pointer(&buffer[0]))
	if status != 0 || line.text == nil {
		return ""
	}
	return syscall.UTF16ToString(unsafe.Slice(line.text, line.length/2))
}

func terminate(pid uint32) {
	handle, err := syscall.OpenProcess(processTerminate, false, pid)
	if err != nil {
		return // already gone, or running as administrator: Quit notices
	}
	defer syscall.CloseHandle(handle)
	syscall.TerminateProcess(handle, 0)
}
