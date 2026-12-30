package main

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// proc is one entry of the process list.
type proc struct {
	parent     int
	name, path string // path may be empty if the system won't tell
}

// ownerCheck answers "is the owner using the GPU?": is a process on the GPU that lives under
// steamapps, was launched by Steam, or is named in owner_programs. nvidia-smi is only started when
// such a process exists at all.
type ownerCheck struct {
	mu   sync.Mutex
	at   time.Time
	last map[int]string
}

func (o *ownerCheck) check(maxAge time.Duration, programs []string) map[int]string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.at.IsZero() || time.Since(o.at) >= maxAge {
		o.last = ownerUse(programs)
		o.at = time.Now()
	}
	return o.last
}

var steamClient = regexp.MustCompile(`(?i)^(steam|steamwebhelper|steamservice|steamerrorreporter)(\.exe)?$`)
var smiLine = regexp.MustCompile(`(?m)^\|\s+(\d+)\s+\S+\s+\S+\s+(\d+)\s`)

func bareName(name string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".exe")
}

// ownerCandidates picks the processes that would count as the owner's if they are on the GPU.
func ownerCandidates(procs map[int]proc, programs []string) map[int]string {
	bySteam := func(id int) bool {
		for range 20 {
			parent := procs[id].parent
			p, ok := procs[parent]
			if !ok || parent == 0 || parent == id {
				return false
			}
			if steamClient.MatchString(p.name) {
				return true
			}
			id = parent
		}
		return false
	}
	named := map[string]bool{}
	for _, p := range programs {
		named[bareName(p)] = true
	}
	found := map[int]string{}
	for id, p := range procs {
		if id == 0 || steamClient.MatchString(p.name) {
			continue
		}
		if named[bareName(p.name)] || strings.Contains(strings.ToLower(p.path), "steamapps") || bySteam(id) {
			found[id] = strings.TrimSuffix(p.name, ".exe")
		}
	}
	return found
}

// everyGPU stands for all cards, when there is no telling which one the owner is using.
const everyGPU = -1

// onGPU keeps the candidates that nvidia-smi's process table lists, by card.
func onGPU(candidates map[int]string, smi string) map[int]string {
	using := map[int][]string{}
	for _, m := range smiLine.FindAllStringSubmatch(smi, -1) {
		card, _ := strconv.Atoi(m[1])
		id, _ := strconv.Atoi(m[2])
		if name := candidates[id]; name != "" && !slices.Contains(using[card], name) {
			using[card] = append(using[card], name)
		}
	}
	use := map[int]string{}
	for card, names := range using {
		slices.Sort(names)
		use[card] = strings.Join(names, ", ")
	}
	return use
}

func ownerUse(programs []string) map[int]string {
	smi := smiPath()
	if smi == "" {
		return nil // no way to tell
	}
	procs, err := processes()
	if err != nil {
		return map[int]string{everyGPU: "unknown (process list unavailable)"}
	}
	candidates := ownerCandidates(procs, programs)
	if len(candidates) == 0 {
		return nil
	}
	out, err := runSMI(smi)
	if err != nil {
		return map[int]string{everyGPU: "unknown (nvidia-smi failed: " + err.Error() + ")"}
	}
	return onGPU(candidates, string(out))
}
