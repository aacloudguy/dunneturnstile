package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const dataName = "dunneturnstile"

// memory returns the installed RAM and what the kernel says is available to new programs, in GB.
func memory() (total, free float64) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		log.Printf("memory: %v", err)
		return 0, 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		var kb float64
		if n, _ := fmt.Sscanf(l, "MemTotal: %f kB", &kb); n == 1 {
			total = kb / (1 << 20)
		}
		if n, _ := fmt.Sscanf(l, "MemAvailable: %f kB", &kb); n == 1 {
			free = kb / (1 << 20)
		}
	}
	return
}

func processes() (map[int]proc, error) {
	dirs, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	procs := map[int]proc{}
	for _, d := range dirs {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile(filepath.Join("/proc", d.Name(), "stat"))
		if err != nil {
			continue // it just ended
		}
		name, parent, ok := parseStat(string(stat))
		if !ok {
			continue
		}
		path, _ := os.Readlink(filepath.Join("/proc", d.Name(), "exe"))
		procs[pid] = proc{parent, name, path}
	}
	return procs, nil
}

// parseStat reads "pid (name) state ppid ...". The name may itself hold spaces and brackets.
func parseStat(s string) (name string, parent int, ok bool) {
	from, to := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if from < 0 || to < from {
		return
	}
	f := strings.Fields(s[to+1:])
	if len(f) < 2 {
		return
	}
	parent, err := strconv.Atoi(f[1])
	return s[from+1 : to], parent, err == nil
}

func smiPath() string {
	p, err := exec.LookPath("nvidia-smi")
	if err != nil {
		return ""
	}
	return p
}
