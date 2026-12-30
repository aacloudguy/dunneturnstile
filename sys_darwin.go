package main

import (
	"encoding/binary"
	"errors"
	"log"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const dataName = "DunneTurnstile"

// memory returns the installed RAM, and the share of it macOS says it can still hand out (as
// "memory_pressure" shows), in GB.
func memory() (total, free float64) {
	level, err := syscall.SysctlUint32("kern.memorystatus_level")
	raw, err2 := syscall.Sysctl("hw.memsize") // a number, but without its last byte if that is 0
	if err := errors.Join(err, err2); err != nil {
		log.Printf("memory: %v", err)
		return 0, 0
	}
	var b [8]byte
	copy(b[:], raw)
	total = float64(binary.LittleEndian.Uint64(b[:])) / (1 << 30)
	return total, total * float64(level) / 100
}

func processes() (map[int]proc, error) {
	out, err := exec.Command("/bin/ps", "-axo", "pid=,ppid=,comm=").Output()
	if err != nil {
		return nil, err
	}
	procs := map[int]proc{}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) < 3 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		parent, _ := strconv.Atoi(f[1])
		path := strings.Join(f[2:], " ")
		procs[pid] = proc{parent, filepath.Base(path), path}
	}
	return procs, nil
}

func smiPath() string { return "" } // no NVIDIA GPUs on a Mac
