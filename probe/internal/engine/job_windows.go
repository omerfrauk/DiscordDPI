package engine

import (
	"os"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"
)

const (
	createNoWindow           = 0x08000000
	jobExtendedLimitInfo     = 9
	jobKillOnClose           = 0x2000
	processSetQuotaTerminate = 0x0100 | 0x0001
)

var (
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	createJobObject    = kernel32.NewProc("CreateJobObjectW")
	setInformationJob  = kernel32.NewProc("SetInformationJobObject")
	assignProcessToJob = kernel32.NewProc("AssignProcessToJobObject")
	jobOnce            sync.Once
	job                uintptr
)

// jobLimits mirrors JOBOBJECT_EXTENDED_LIMIT_INFORMATION.
type jobLimits struct {
	perProcessTime, perJobTime int64
	flags                      uint32
	minWorkingSet              uintptr
	maxWorkingSet              uintptr
	activeProcesses            uint32
	affinity                   uintptr
	priority, scheduling       uint32
	ioCounters                 [6]uint64
	memory                     [4]uintptr
}

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

// tieToParent puts the process in a job that Windows ends together with this
// app, even if this app crashes. Failing is harmless: Stop still kills it.
func tieToParent(process *os.Process) {
	jobOnce.Do(func() {
		handle, _, _ := createJobObject.Call(0, 0)
		if handle == 0 {
			return
		}
		limits := jobLimits{flags: jobKillOnClose}
		ok, _, _ := setInformationJob.Call(handle, jobExtendedLimitInfo,
			uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits))
		if ok != 0 {
			job = handle // stays open until this app exits
		}
	})
	if job == 0 {
		return
	}
	handle, err := syscall.OpenProcess(processSetQuotaTerminate, false, uint32(process.Pid))
	if err != nil {
		return
	}
	defer syscall.CloseHandle(handle)
	assignProcessToJob.Call(job, uintptr(handle))
}
