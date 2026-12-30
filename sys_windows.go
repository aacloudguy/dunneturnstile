package main

import (
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

const serviceName = "DunneTurnstile"

func defaultDataDir() string { return filepath.Join(os.Getenv("ProgramData"), serviceName) }

// clientDir is where the client keeps what it knows of other computers: with the person, not the service.
func clientDir() string {
	if d := os.Getenv("DUNNETURNSTILE_DATA"); d != "" {
		return d
	}
	return filepath.Join(os.Getenv("AppData"), serviceName)
}

// tighten closes the service's secrets to other accounts where nothing did yet, such as when it is run by hand:
// files in ProgramData are otherwise readable by everyone. What the installer has set up stays as it is, and it
// then opens owner.key to the person at the desktop.
func tighten(dir string) {
	me := ""
	if u, err := windows.GetCurrentProcessToken().GetTokenUser(); err == nil {
		me = "(A;;FA;;;" + u.User.Sid.String() + ")"
	}
	// The system and administrators in full, the service's account to read and change, and whoever runs this.
	want, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;0x1301bf;;;LS)" + me)
	if err != nil {
		return
	}
	dacl, _, err := want.DACL()
	if err != nil {
		return
	}
	for _, f := range []string{"owner.key", "tls.key", "devices.json"} {
		path := filepath.Join(dir, f)
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			continue // not there yet
		}
		if c, _, err := sd.Control(); err != nil || c&windows.SE_DACL_PROTECTED != 0 {
			continue
		}
		if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
			log.Printf("%s could not be closed to other accounts: %v", path, err)
		}
	}
}

var globalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

// memory returns the installed RAM and the physical memory that is free, in GB.
func memory() (total, free float64) {
	var m struct {
		length, load                                                               uint32
		total, avail, totalPage, availPage, totalVirtual, availVirtual, extVirtual uint64
	}
	m.length = uint32(unsafe.Sizeof(m))
	if r, _, err := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&m))); r == 0 {
		log.Printf("GlobalMemoryStatusEx: %v", err)
		return 0, 0
	}
	return float64(m.total) / (1 << 30), float64(m.avail) / (1 << 30)
}

func processes() (map[int]proc, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	procs := map[int]proc{}
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		procs[int(e.ProcessID)] = proc{int(e.ParentProcessID), windows.UTF16ToString(e.ExeFile[:]), exePath(e.ProcessID)}
	}
	return procs, nil
}

func exePath(id uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, id)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func alive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED) // it exists, but isn't ours to look at
	}
	defer windows.CloseHandle(h)
	const stillActive = 259
	var code uint32
	return windows.GetExitCodeProcess(h, &code) == nil && code == stillActive
}

// smiPath asks for nvidia-smi in the system folder only, so a service never runs one from elsewhere.
func smiPath() string {
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return ""
	}
	p := filepath.Join(sys, "nvidia-smi.exe")
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

func hideWindow(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }

type service struct{ dir string }

func (s service) Execute(_ []string, req <-chan svc.ChangeRequest, st chan<- svc.Status) (bool, uint32) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, s.dir) }()
	st <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case err := <-done:
			log.Printf("stopped: %v", err)
			return false, 1 // the service manager restarts it
		case r := <-req:
			switch r.Cmd {
			case svc.Interrogate:
				st <- r.CurrentStatus
			case svc.Stop, svc.Shutdown:
				st <- svc.Status{State: svc.StopPending}
				cancel()
				<-done
				return false, 0
			}
		}
	}
}

// runServer runs as a Windows service when started by the service manager, else in the console.
func runServer(dir string) error {
	if is, _ := svc.IsWindowsService(); !is {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return serve(ctx, dir)
	}
	os.MkdirAll(dir, 0o755)
	path := filepath.Join(dir, "dunneturnstile.log")
	if st, err := os.Stat(path); err == nil && st.Size() > 1<<20 {
		os.Rename(path, path+".old")
	}
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		log.SetOutput(f)
	}
	return svc.Run(serviceName, service{dir})
}

// tieToUs makes the job's processes end if this client is killed, so a claim never outlives it.
func tieToUs(p *os.Process) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	if h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(p.Pid)); err == nil {
		windows.AssignProcessToJobObject(job, h)
		windows.CloseHandle(h)
	}
	// job is left open: Windows closes it when this process ends
}

// stopJob: Ctrl+C reaches the command by itself. When the console closes, the command is ended here
// and tieToUs takes the rest of its processes with us.
func stopJob(pid int, s syscall.Signal) {
	if s == syscall.SIGINT {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		p.Kill()
	}
}

// endJob: Windows has no polite way to end a program without a window.
func endJob(pid int) { stopJob(pid, syscall.SIGTERM) }
