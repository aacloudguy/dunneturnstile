package main

import (
	"bytes"
	"encoding/binary"
	"net/url"
	"strings"
	"time"

	"fyne.io/systray"
	"golang.org/x/sys/windows"
)

const trayRows = 16

func runTray(base string) {
	name, _ := windows.UTF16PtrFromString(`Local\DunneTurnstileTray`)
	if _, err := windows.CreateMutex(nil, false, name); err == windows.ERROR_ALREADY_EXISTS {
		return
	}
	systray.Run(func() { trayMain(newClient(base, true, dataDir())) }, func() {})
}

type row struct {
	item                     *systray.MenuItem
	first, start, stop, free *systray.MenuItem
	claim                    line
}

type click struct {
	row    int
	action string
}

func trayMain(c client) {
	systray.SetIcon(trayIcon(nil, false))
	systray.SetTooltip("DunneTurnstile: connecting")
	head := systray.AddMenuItem("Connecting...", "")
	head.Disable()
	systray.AddSeparator()
	updates := make(chan []line, 1)
	clicks := make(chan click)
	rows := make([]*row, trayRows)
	for i := range rows {
		it := systray.AddMenuItem("", "")
		r := &row{item: it, first: it.AddSubMenuItem("Move to the front of the line", ""), start: it.AddSubMenuItem("Start it now...", ""),
			stop: it.AddSubMenuItem("Stop this job...", ""), free: it.AddSubMenuItem("Take this claim away...", "")}
		rows[i] = r
		it.Hide()
		for action, m := range map[string]*systray.MenuItem{"move": r.first, "start": r.start, "stop": r.stop, "free": r.free} {
			go func() {
				for range m.ClickedCh {
					clicks <- click{i, action}
				}
			}()
		}
	}
	systray.AddSeparator()
	page := systray.AddMenuItem("Open the status page", "")
	quit := systray.AddMenuItem("Close this icon (the service keeps running)", "")
	go watch(c, updates)
	for {
		select {
		case <-page.ClickedCh:
			go openPage(c.pageURL())
		case <-quit.ClickedCh:
			systray.Quit()
			return
		case i := <-clicks:
			go ownerAction(c, rows[i.row].claim, i.action)
		case lines := <-updates:
			head.SetTitle(menuText(lines[0].text))
			for i, r := range rows {
				if i+1 >= len(lines) {
					r.item.Hide()
					continue
				}
				r.claim = lines[i+1]
				r.item.SetTitle(menuText(r.claim.text))
				show(r.first, r.claim.waiting)
				show(r.start, r.claim.waiting)
				show(r.stop, r.claim.canStop)
				r.item.Show()
			}
		}
	}
}

func show(m *systray.MenuItem, yes bool) {
	if yes {
		m.Show()
	} else {
		m.Hide()
	}
}

func menuText(v string) string { return strings.ReplaceAll(clip(v, 110), "&", "&&") }

// watch long-polls: it wakes on a change, or once in a while to refresh the times.
func watch(c client, updates chan []line) {
	since := -1
	for {
		s, err := c.fetchStatus(since, 30)
		if err != nil {
			systray.SetIcon(trayIcon(nil, false))
			systray.SetTooltip("DunneTurnstile: the service is not running")
			updates <- []line{{text: "The DunneTurnstile service is not running"}}
			since = -1
			time.Sleep(5 * time.Second)
			continue
		}
		since = s.Change
		gauges := []float64{float64(s.CPUClaimed) / float64(max(s.Cores, 1)), s.RAMClaimed / max(s.RAMBudgetGB, 0.1)}
		if n := len(s.GPUs); n > 0 {
			gauges = append(gauges, float64(s.gpusInUse())/float64(n))
		}
		queued := false
		for _, c := range s.Claims {
			queued = queued || c.State == waiting
		}
		systray.SetIcon(trayIcon(gauges, queued))
		lines := s.lines()
		tip := make([]string, len(lines))
		for i, l := range lines {
			tip[i] = l.text
		}
		systray.SetTooltip(clipLines(strings.Join(tip, "\n"), 120))
		updates <- lines
	}
}

func clipLines(v string, n int) string { // Windows allows 127 characters
	if r := []rune(v); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return v
}

var questions = map[string][2]string{
	"start": {"Start this job now?", "It starts beside everything that is already running, even if there is not enough for all."},
	"stop":  {"Stop this job?", "Its unfinished work may be lost. The next in line then gets its turn."},
	"free":  {"Take this claim away?", "This lets the next in line start. It does not stop a job that is already running."},
}

func ownerAction(c client, l line, action string) {
	title, _ := windows.UTF16PtrFromString("DunneTurnstile")
	if q, ok := questions[action]; ok {
		text, _ := windows.UTF16PtrFromString(q[0] + "\n\n" + l.text + "\n\n" + q[1])
		const yes = 6
		if ret, _ := windows.MessageBox(0, text, title, windows.MB_YESNO|windows.MB_ICONWARNING|windows.MB_SETFOREGROUND); ret != yes {
			return
		}
	}
	a, err := c.post("/owner/"+action, url.Values{"id": {l.id}, "to": {"first"}})
	if err != nil {
		a.Error = err.Error()
	}
	if a.Error != "" {
		text, _ := windows.UTF16PtrFromString(a.Error)
		windows.MessageBox(0, text, title, windows.MB_OK|windows.MB_ICONERROR|windows.MB_SETFOREGROUND)
	}
}

// trayIcon draws one upright gauge each for cores, RAM and, if there are any, the GPUs. The height of
// the fill says how much is claimed, so nothing depends on colour. A bar across the top means
// someone is waiting. Without gauges it draws a cross: no service.
func trayIcon(gauges []float64, queued bool) []byte {
	const n = 32
	type bgra [4]byte
	// The house navy, steel blue, line and gold, so it reads on light and on dark taskbars.
	navy, steel, edge, gold := bgra{0x3D, 0x23, 0x12, 255}, bgra{0xF5, 0xC3, 0x9C, 255}, bgra{0x99, 0x7C, 0x6B, 255}, bgra{0x66, 0xC7, 0xF2, 255}
	var b bytes.Buffer
	w := func(v ...any) {
		for _, x := range v {
			binary.Write(&b, binary.LittleEndian, x)
		}
	}
	const pixels, mask = n * n * 4, n * 4
	w(uint16(0), uint16(1), uint16(1), uint8(n), uint8(n), uint8(0), uint8(0), uint16(1), uint16(32), uint32(40+pixels+mask), uint32(22))
	w(uint32(40), int32(n), int32(2*n), uint16(1), uint16(32), uint32(0), uint32(pixels), int32(0), int32(0), uint32(0), uint32(0))
	const top = 24 // rows count from the bottom
	for y := range n {
		for x := range n {
			px := bgra{}
			switch {
			case len(gauges) == 0:
				if d := x - y; x >= 4 && x < 28 && y >= 4 && y < 28 && (d >= -2 && d <= 2 || x+y >= 29 && x+y <= 33) {
					px = edge
				}
			case queued && y >= 26 && y < 31:
				px = gold
			case y < top:
				width := n / len(gauges)
				i, in := x/width, x%width
				if i >= len(gauges) || in >= width-1 {
					break
				}
				switch {
				case in == 0 || in == width-2 || y == 0 || y == top-1:
					px = edge
				case float64(y-1) < gauges[i]*(top-2):
					px = steel
				default:
					px = navy
				}
			}
			b.Write(px[:])
		}
	}
	b.Write(make([]byte, mask))
	return b.Bytes()
}
