package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// GPU is one card that claims can have. Index is the number nvidia-smi gives it.
type GPU struct {
	Index    int     `json:"index"`
	Name     string  `json:"name"`
	MemoryGB float64 `json:"memory_gb"` // 0: not known, or shared with the system as on a Mac
}

// gpuList is the "gpus" setting: "auto", or a list of cards.
type gpuList struct {
	Auto bool
	List []GPU
}

func (g gpuList) MarshalJSON() ([]byte, error) {
	if g.Auto {
		return []byte(`"auto"`), nil
	}
	return json.Marshal(append([]GPU{}, g.List...))
}

func (g *gpuList) UnmarshalJSON(b []byte) error {
	if string(b) == `"auto"` {
		*g = gpuList{Auto: true}
		return nil
	}
	var list []GPU
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&list); err != nil || list == nil {
		return errors.New(`gpus must be "auto" or a list such as [{"index": 0, "name": "my card", "memory_gb": 24}]; [] means none`)
	}
	*g = gpuList{List: list}
	return nil
}

func (g gpuList) check() error {
	seen := map[int]bool{}
	for _, c := range g.List {
		if c.Index < 0 || c.MemoryGB < 0 || seen[c.Index] {
			return errors.New("gpus: every index must be 0 or more and appear once, and memory_gb 0 or more")
		}
		seen[c.Index] = true
	}
	return nil
}

// detectGPUs finds NVIDIA cards, and the GPU of an Apple silicon Mac. Others must be listed in config.json.
func detectGPUs() ([]GPU, error) {
	if runtime.GOOS == "darwin" {
		if runtime.GOARCH == "arm64" {
			return []GPU{{Name: "Apple GPU"}}, nil
		}
		return nil, nil
	}
	smi := smiPath()
	if smi == "" {
		return nil, nil
	}
	out, err := runSMI(smi, "--query-gpu=index,name,memory.total", "--format=csv,noheader,nounits")
	if err != nil {
		return nil, fmt.Errorf("nvidia-smi: %w", err)
	}
	return parseGPUs(string(out)), nil
}

func runSMI(smi string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, smi, args...)
	hideWindow(cmd)
	return cmd.Output()
}

func parseGPUs(csv string) (found []GPU) {
	for _, l := range strings.Split(csv, "\n") {
		f := strings.Split(l, ",")
		if len(f) < 3 {
			continue
		}
		i, err := strconv.Atoi(strings.TrimSpace(f[0]))
		if err != nil {
			continue
		}
		// A "24 GB" card reports a little less than that.
		mb, _ := strconv.ParseFloat(strings.TrimSpace(f[len(f)-1]), 64)
		found = append(found, GPU{i, strings.TrimSpace(strings.Join(f[1:len(f)-1], ",")), math.Round(mb / 1024)})
	}
	return
}

// pick chooses cards for c from the given ones: the smallest that will do, so that the big ones stay
// free for whoever needs them.
func pick(c *Claim, from []GPU) (cards []int, ok bool) {
	var fit []GPU
	for _, g := range from {
		if c.GPUMem == 0 || g.MemoryGB >= c.GPUMem {
			fit = append(fit, g)
		}
	}
	if len(fit) < c.GPUs {
		return nil, false
	}
	slices.SortStableFunc(fit, func(a, b GPU) int {
		if a.MemoryGB != b.MemoryGB {
			return int(math.Copysign(1, a.MemoryGB-b.MemoryGB))
		}
		return a.Index - b.Index
	})
	for _, g := range fit[:c.GPUs] {
		cards = append(cards, g.Index)
	}
	slices.Sort(cards)
	return cards, true
}

func without(from []GPU, cards []int) (left []GPU) {
	for _, g := range from {
		if !slices.Contains(cards, g.Index) {
			left = append(left, g)
		}
	}
	return
}

// holder is who has a card.
func (s *Sched) holder(card int) *Claim {
	for _, c := range s.Claims {
		if c.State == active && slices.Contains(c.Cards, card) {
			return c
		}
	}
	return nil
}

func (s *Sched) freeGPUs(env Env) (free []GPU) {
	for _, g := range s.GPUs {
		if s.holder(g.Index) == nil && env.OwnerUse[g.Index] == "" {
			free = append(free, g)
		}
	}
	return
}

// gpusBusy says why c can't have the cards it asks for.
func (s *Sched) gpusBusy(c *Claim, env Env) string {
	if len(s.GPUs) == 1 {
		if h := s.holder(s.GPUs[0].Index); h != nil {
			return fmt.Sprintf("the GPU is held by %s on %s", h.Key, h.Host)
		}
		return "the owner is using the GPU: " + env.OwnerUse[s.GPUs[0].Index]
	}
	fit := 0
	for _, g := range s.freeGPUs(env) {
		if g.MemoryGB >= c.GPUMem {
			fit++
		}
	}
	why := fmt.Sprintf("needs %s, %d free", gpusAsked(c.GPUs, c.GPUMem), fit)
	for _, g := range s.GPUs {
		if use := env.OwnerUse[g.Index]; use != "" {
			why += fmt.Sprintf("; the owner is using GPU %d: %s", g.Index, use)
		}
	}
	return why
}

// forceCards finds cards for a claim that the owner starts now: free ones or, if there are too few,
// ones that others are using too.
func (s *Sched) forceCards(c *Claim, env Env) []int {
	if cards, ok := pick(c, s.freeGPUs(env)); ok {
		return cards
	}
	cards := []int{}
	for _, from := range [][]GPU{s.freeGPUs(env), s.GPUs} {
		for _, g := range from {
			if len(cards) < c.GPUs && g.MemoryGB >= c.GPUMem && !slices.Contains(cards, g.Index) {
				cards = append(cards, g.Index)
			}
		}
	}
	slices.Sort(cards)
	return cards
}

// possible reports whether c could start if nothing else ran. A claim may outlive a change of the settings.
func (s *Sched) possible(c *Claim) bool {
	_, ok := pick(c, s.GPUs)
	return ok && c.CPU <= s.Cores && c.RAMGB <= s.BudgetGB+tiny
}

func gpusAsked(n int, each float64) string {
	v := "1 GPU"
	if n > 1 {
		v = fmt.Sprintf("%d GPUs", n)
	}
	if each > 0 {
		v += fmt.Sprintf(" with %g GB", each)
		if n > 1 {
			v += " each"
		}
	}
	return v
}

// numbers writes card numbers as "0", "0 and 1" or, joined by commas, "0,1".
func numbers(cards []int, words bool) string {
	p := make([]string, len(cards))
	for i, c := range cards {
		p[i] = strconv.Itoa(c)
	}
	if n := len(p); words && n > 1 {
		return strings.Join(p[:n-1], ", ") + " and " + p[n-1]
	}
	return strings.Join(p, ",")
}

func gpusNamed(cards []int) string {
	if len(cards) == 1 {
		return "GPU " + numbers(cards, true)
	}
	return "GPUs " + numbers(cards, true)
}
