package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"discorddpi/probe/internal/engine"
	"discorddpi/probe/internal/hosts"
	"discorddpi/probe/internal/launcher"
	"discorddpi/probe/internal/relay"
	"discorddpi/probe/internal/scan"
)

const (
	// redirectFlag starts this program as the helper that owns the hosts lines.
	redirectFlag = "--redirect"
	// relayIP is an unusual loopback address, so other local servers are not in the way.
	relayIP   = "127.68.80.73"
	relayPort = "443"

	helperTimeout = 20 * time.Second
	helperPoll    = 200 * time.Millisecond
	parentPoll    = time.Second

	seeMaskNoCloseProcess = 0x40
	seeMaskNoAsync        = 0x100
	errorCancelled        = syscall.Errno(1223) // the user said no
	apartmentThreaded     = 0x2
	waitInfinite          = 0xFFFFFFFF
	waitObject            = 0
)

// updaterHosts are what Discord's updater connects to. Since version 1.0.9273 it
// takes no proxy setting from its environment or arguments.
var updaterHosts = []string{"updates.discord.com", "stable.dl2.discordapp.net"}

var (
	shellExecuteEx     = syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteExW")
	coInitializeEx     = syscall.NewLazyDLL("ole32.dll").NewProc("CoInitializeEx")
	coUninitialize     = syscall.NewLazyDLL("ole32.dll").NewProc("CoUninitialize")
	getSystemDirectory = syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemDirectoryW")
)

// redirect sends Discord's updater through the engine. Only the launcher uses it.
type redirect struct {
	port   atomic.Int32 // the engine's current port
	served bool
	helper syscall.Handle
}

// start is quick when the redirect is up already; otherwise Windows asks the user.
func (r *redirect) start(ctx context.Context, port int) error {
	r.port.Store(int32(port))
	if err := r.serve(); err != nil {
		return err
	}
	if r.helper != 0 {
		if !ended(r.helper) {
			return r.waitForLines(ctx) // it may have been too slow last time
		}
		syscall.CloseHandle(r.helper)
		r.helper = 0
	}
	helper, err := runElevated(redirectFlag + " " + strconv.Itoa(os.Getpid()))
	if err != nil {
		return err
	}
	r.helper = helper
	return r.waitForLines(ctx)
}

func (r *redirect) serve() error {
	if r.served {
		return nil
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort(relayIP, relayPort))
	if err != nil {
		return err
	}
	r.served = true
	forward := &relay.Relay{
		Hosts:   updaterHosts,
		Resolve: scan.LookupDoH,
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return engine.DialerFor(int(r.port.Load()))(ctx, network, addr)
		},
	}
	go forward.Serve(context.Background(), listener) // ends with this program
	return nil
}

func (r *redirect) waitForLines(ctx context.Context) error {
	path, err := hostsPath()
	if err != nil {
		return err
	}
	want := hosts.Block(os.Getpid(), relayIP, updaterHosts)
	timeout := time.After(helperTimeout)
	for {
		if content, err := os.ReadFile(path); err == nil && strings.Contains(string(content), want) {
			return nil
		}
		if ended(r.helper) {
			return errors.New("the hosts file could not be changed")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout:
			return errors.New("the hosts file was not changed in time")
		case <-time.After(helperPoll):
		}
	}
}

// ended reports whether the process has exited.
func ended(process syscall.Handle) bool {
	event, err := syscall.WaitForSingleObject(process, 0)
	return err != nil || event == waitObject
}

// shellExecuteInfo mirrors SHELLEXECUTEINFOW.
type shellExecuteInfo struct {
	size, mask                        uint32
	window                            uintptr
	verb, file, parameters, directory *uint16
	show                              int32
	instance, idList                  uintptr
	class                             *uint16
	classKey                          uintptr
	hotKey                            uint32
	icon                              uintptr
	process                           syscall.Handle
}

// runElevated starts this program again as administrator, after Windows asked the user.
func runElevated(parameters string) (syscall.Handle, error) {
	program, err := os.Executable()
	if err != nil {
		return 0, err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if result, _, _ := coInitializeEx.Call(0, apartmentThreaded); int32(result) >= 0 {
		defer coUninitialize.Call()
	}
	info := shellExecuteInfo{
		mask: seeMaskNoCloseProcess | seeMaskNoAsync,
		verb: text("runas"), file: text(program), parameters: text(parameters), show: swHide,
	}
	info.size = uint32(unsafe.Sizeof(info))
	ok, _, err := shellExecuteEx.Call(uintptr(unsafe.Pointer(&info)))
	switch {
	case ok == 0 && errors.Is(err, errorCancelled):
		return 0, launcher.ErrPermission
	case ok == 0:
		return 0, err
	case info.process == 0:
		return 0, errors.New("no helper process")
	}
	return info.process, nil
}

func hostsPath() (string, error) {
	buffer := make([]uint16, syscall.MAX_PATH)
	length, _, err := getSystemDirectory.Call(uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	if length == 0 || int(length) > len(buffer) {
		return "", err
	}
	return filepath.Join(syscall.UTF16ToString(buffer), "drivers", "etc", "hosts"), nil
}

// runHelper is the administrator part. It adds the lines and removes them once the
// app is gone, also when the app crashed. Its only input is the app's process ID.
func runHelper(argument string) error {
	parent, err := strconv.ParseUint(argument, 10, 32)
	if err != nil {
		return fmt.Errorf("process id: %w", err)
	}
	path, err := hostsPath()
	if err != nil {
		return err
	}
	return holdLines(path, uint32(parent))
}

func holdLines(path string, parent uint32) error {
	// The helper of an app that has just closed may still be cleaning up.
	mutex, _, err := createMutex.Call(0, 0, pointer(text(`Global\DiscordDPIHosts`)))
	if mutex == 0 {
		return err
	}
	defer syscall.CloseHandle(syscall.Handle(mutex))
	runtime.LockOSThread() // a mutex belongs to a thread
	defer runtime.UnlockOSThread()
	if _, err := syscall.WaitForSingleObject(syscall.Handle(mutex), waitInfinite); err != nil {
		return err
	}
	defer releaseMutex.Call(mutex)

	block := hosts.Block(int(parent), relayIP, updaterHosts)
	if err := rewrite(path, func(old []byte) ([]byte, error) { return hosts.Add(old, block) }); err != nil {
		return err
	}
	for running(parent) {
		time.Sleep(parentPoll)
	}
	return rewrite(path, func(old []byte) ([]byte, error) { return hosts.Remove(old), nil })
}

// rewrite changes the file in place, which keeps its permissions.
func rewrite(path string, change func([]byte) ([]byte, error)) error {
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	changed, err := change(old)
	if err != nil {
		return err
	}
	return os.WriteFile(path, changed, 0o644)
}
