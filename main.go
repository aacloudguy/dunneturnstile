// DunneTurnstile lets several AI coding sessions, or people, take turns with one computer's cores,
// RAM and GPU. The same program is the service and the client.
package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
)

var (
	version = "dev" // set by the release build
	mode    = ""    // "tray" in dunneturnstile-tray.exe
)

const (
	ownerStopped = 5 // exit code

	defaultURL = "http://127.0.0.1:7790"

	// insideClaims names the claims a job runs under, so that a wrapped command inside it doesn't
	// wait for itself. Each is "server#id", with "#gpus=2" added if it holds GPUs.
	// jobGPUs tells a job which ones it got, such as "0,1".
	jobGPUs      = "DUNNETURNSTILE_GPUS"
	insideClaims = "DUNNETURNSTILE_CLAIMS"
)

const usage = `dunneturnstile: take turns with a computer's cores, RAM and GPUs

  dunneturnstile run     --key K --work "why" --minutes N  WHAT  -- command args...
                         waits for its turn, runs the command, always releases
  dunneturnstile claim   --key K --work "why" --minutes N  WHAT  [--wait MINUTES]
  dunneturnstile wait    --key K [--wait MINUTES]
  dunneturnstile extend  --key K --minutes N     (N more minutes from now)
  dunneturnstile resize  --key K  WHAT           changes what a claim holds; what you don't name stays as it is.
                         Inside a "run" job, --key can be left out
  dunneturnstile release --key K
  dunneturnstile watch   --key K                 for a claim you made with "claim": ends when the claim does,
                         with exit code 5 if the owner of the computer stopped you
  dunneturnstile status

  WHAT the job needs is any of these, or --all for the whole computer:
    --cpu N         cores
    --ram GB        memory at its peak
    --gpu           one GPU, whichever is free; --gpus N for more
    --gpu-mem GB    what each GPU must have at least
  The job finds the numbers of its GPUs in DUNNETURNSTILE_GPUS. NVIDIA cards are also set in CUDA_VISIBLE_DEVICES.

  To "run" and "claim" you can add --details "what waits for this, what a stop would lose". "run" also
  posts its folder and command, for the owner's eyes; --private leaves those out.

For the person who owns the computer, not for its sessions:
  dunneturnstile owner move  --key K --to first|up|down|last
  dunneturnstile owner start --key K                      starts a waiting job now, whatever else runs
  dunneturnstile owner stop  --key K [--note "why"]       stops a running job
  dunneturnstile owner free  --key K [--note "why"]       takes a claim away; doesn't stop the job

  dunneturnstile pair [--controls]               shows a code that lets one more device take turns here;
                                                 with --controls that device may use your controls too
  dunneturnstile devices                         lists the devices that were added, and who was turned away and why
  dunneturnstile devices remove NAME             shuts a device out and frees its claims
  dunneturnstile open                            opens the status page with your controls
  dunneturnstile fingerprint                     shows this computer's certificate, to compare with what a device saw
  dunneturnstile serve [--data FOLDER]           runs the service (the installer does this for you)
  dunneturnstile share [--off] [--data FOLDER]   opens it to your home network, or closes it again (the installer does
                                                 this for you). Restart the service afterwards
  dunneturnstile version

On another computer:
  dunneturnstile join ADDRESS [--code CODE]      adds this computer to the one at ADDRESS, with a code from its owner.
                                                 --fingerprint F also checks its certificate in full
  dunneturnstile prompt                          prints that computer's rules for AI sessions
  dunneturnstile doctor [ADDRESS]                finds out why a computer can't be reached, and says what to do

Exit codes: 0 granted/done, 1 still waiting, 2 bad request, 3 no such claim, 4 service unreachable,
5 the owner of the computer stopped the job or took the claim away. Lines that start with "OWNER:" are
the owner's decisions.
"run" exits with the command's own code.
Server: --url or DUNNETURNSTILE_URL, default ` + defaultURL + `. Another computer is reached over https, after "join".
Where no person can enter a code: DUNNETURNSTILE_TOKEN with DUNNETURNSTILE_FINGERPRINT.
`

func main() {
	if mode == "tray" {
		runTray(serverURL())
		return
	}
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	cmd, rest := os.Args[1], os.Args[2:]
	action := ""
	if cmd == "owner" && len(rest) > 0 {
		action, rest = rest[0], rest[1:]
	}
	var words []string // what comes before the flags
	for slices.Contains([]string{"join", "doctor", "devices"}, cmd) && len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		words, rest = append(words, rest[0]), rest[1:]
	}
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	base := fs.String("url", serverURL(), "")
	key := fs.String("key", "", "")
	work := fs.String("work", "", "")
	details := fs.String("details", "", "")
	private := fs.Bool("private", false, "")
	to := fs.String("to", "", "")
	note := fs.String("note", "", "")
	minutes := fs.Float64("minutes", 0, "")
	cpu := fs.Int("cpu", 0, "")
	ram := fs.Float64("ram", 0, "")
	gpu := fs.Bool("gpu", false, "")
	gpus := fs.Int("gpus", 0, "")
	gpuMem := fs.Float64("gpu-mem", 0, "")
	all := fs.Bool("all", false, "")
	wait := fs.Float64("wait", 0, "")
	data := fs.String("data", dataDir(), "")
	off := fs.Bool("off", false, "")
	show := fs.Bool("show", false, "")
	code := fs.String("code", "", "")
	fingerprint := fs.String("fingerprint", "", "")
	name := fs.String("name", "", "")
	controls := fs.Bool("controls", false, "")
	print := fs.Bool("print", false, "")
	fs.Parse(rest)
	if fs.NArg() > 0 && cmd != "run" {
		fmt.Fprintf(os.Stderr, "unexpected: %s\n%s", fs.Arg(0), usage)
		os.Exit(2)
	}
	if len(words) > 0 && cmd == "doctor" {
		*base = words[0]
	}
	c := newClient(*base, slices.Contains([]string{"owner", "pair", "devices", "open", "fingerprint"}, cmd), *data)

	host, _ := os.Hostname()
	form := url.Values{"key": {*key}, "work": {*work}, "details": {*details}, "host": {host}, "minutes": {fmt.Sprint(*minutes)}, "cpu": {fmt.Sprint(*cpu)}, "ram": {fmt.Sprint(*ram)}}
	if *gpus == 0 && (*gpu || *gpuMem > 0) {
		*gpus = 1
	}
	form.Set("gpus", fmt.Sprint(*gpus))
	form.Set("gpu_gb", fmt.Sprint(*gpuMem))
	form.Set("ssh", sshFrom())
	if *all {
		form.Set("all", "1")
	}
	byKey := url.Values{"key": {*key}}
	switch cmd {
	case "serve":
		if err := runServer(*data); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "prepare": // for the installers: makes the settings, the certificate and the owner's key, so that they can be protected before the first start
		host, _ := os.Hostname()
		err := os.MkdirAll(*data, 0o700)
		if err == nil {
			_, err = loadConfig(*data)
		}
		if err == nil {
			_, _, err = loadCert(*data, host)
		}
		if err == nil {
			_, err = loadOwnerKey(*data)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "version", "--version":
		fmt.Println("dunneturnstile", version)
	case "help", "--help", "-h":
		fmt.Print(usage)
	case "pair":
		v := url.Values{}
		if *controls {
			v.Set("owner", "1")
		}
		fmt.Println(c.must(c.post("/owner/pair", v)).Message)
	case "join":
		if err := join(strings.Join(words, ""), *code, *fingerprint, *name); err != nil {
			fmt.Fprintln(os.Stderr, "dunneturnstile:", err)
			os.Exit(2)
		}
	case "doctor":
		os.Exit(doctor(c))
	case "devices":
		switch {
		case len(words) == 0:
			c.devices()
		case words[0] == "remove" && len(words) > 1:
			fmt.Println(c.must(c.post("/owner/devices/remove", url.Values{"name": {strings.Join(words[1:], " ")}})).Message)
		default:
			fmt.Fprint(os.Stderr, usage)
			os.Exit(2)
		}
	case "open":
		target := c.pageURL()
		if *print {
			fmt.Println(target)
		} else if err := openPage(target); err != nil {
			fmt.Fprintf(os.Stderr, "dunneturnstile: no browser could be started (%v). Open this within a minute:\n%s\n", err, target)
			os.Exit(1)
		}
	case "fingerprint":
		s, _, err := c.fetchStatusCode(-1, 0)
		if err != nil {
			c.must(answer{}, err)
		}
		fmt.Println(s.Fingerprint)
	case "prompt":
		r, err := c.send("GET", "/prompt", nil)
		if err != nil {
			c.must(answer{}, err)
		}
		defer r.Body.Close()
		if r.StatusCode != http.StatusOK {
			c.must(decode(r, nil))
		}
		b, _ := io.ReadAll(io.LimitReader(r.Body, maxAnswer))
		os.Stdout.WriteString(strings.Map(func(r rune) rune {
			if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
				return -1
			}
			return r
		}, strings.ToValidUTF8(string(b), "")))
	case "share":
		change := shareOnNetwork
		if *off {
			change = stopSharing
		}
		if *show { // for the installers: what is set now
			change = func(dir string) (Config, error) {
				if _, err := os.Stat(filepath.Join(dir, "config.json")); err != nil {
					return Config{}, nil // nothing installed yet, and asking must not write anything
				}
				return loadConfig(dir)
			}
		}
		cfg, err := change(*data)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if *show {
			fmt.Println(map[bool]string{true: "on", false: "off"}[cfg.shared()])
			return
		}
		if *off {
			fmt.Println("Only this computer may ask for turns from the next start on.")
			return
		}
		fmt.Println("Other devices on your local network may ask for turns from the next start on. Each needs a code first, from \"dunneturnstile pair\" or the status page.")
	case "status":
		c.status()
	case "claim":
		c.finish(c.must(c.post("/claim", form)), *wait)
	case "wait":
		c.finish(c.must(c.get("/wait", byKey)), *wait)
	case "watch":
		a := c.must(c.post("/beat", byKey))
		if code := c.listen(url.Values{"id": {a.ID}}, 0, nil); code != 0 {
			fmt.Fprintln(os.Stderr, "Stop the work, then release the claim if you still hold it.")
			os.Exit(code)
		}
	case "extend":
		a := c.must(c.post("/extend", url.Values{"key": {*key}, "minutes": {fmt.Sprint(*minutes)}}))
		a.print(os.Stdout)
		if a.Stop {
			os.Exit(ownerStopped)
		}
	case "resize":
		names := map[string]string{"cpu": "cpu", "ram": "ram", "gpus": "gpus", "gpu": "gpus", "gpu-mem": "gpu_gb"}
		v := url.Values{}
		fs.Visit(func(f *flag.Flag) {
			if name := names[f.Name]; name != "" {
				v.Set(name, form.Get(name))
			}
		})
		if id, _, ok := c.nested(); ok && *key == "" {
			v.Set("id", id)
		} else {
			v.Set("key", *key)
		}
		c.finish(c.must(c.post("/resize", v)), 0)
	case "release":
		c.must(c.post("/release", byKey)).print(os.Stdout)
	case "owner":
		if !slices.Contains([]string{"move", "start", "stop", "free"}, action) {
			fmt.Fprint(os.Stderr, usage)
			os.Exit(2)
		}
		a := c.must(c.post("/owner/"+action, url.Values{"key": {*key}, "to": {*to}, "note": {*note}}))
		fmt.Println(a.Message)
	case "run":
		if fs.NArg() == 0 {
			fmt.Fprint(os.Stderr, usage)
			os.Exit(2)
		}
		form.Set("heartbeat", "1")
		if !*private {
			folder, _ := os.Getwd()
			form.Set("folder", folder)
			form.Set("command", strings.Join(fs.Args(), " "))
		}
		os.Exit(c.run(form, fs.Args()))
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
}

// dataDir is where the service keeps its files. DUNNETURNSTILE_DATA moves it, for tests and for a second service.
func dataDir() string {
	if d := os.Getenv("DUNNETURNSTILE_DATA"); d != "" {
		return d
	}
	return defaultDataDir()
}

func serverURL() string {
	if u := os.Getenv("DUNNETURNSTILE_URL"); u != "" {
		return tidyURL(u)
	}
	return defaultURL
}

// sshFrom is the address of the other computer that this shell was opened from, if any. Its jobs run
// here but are not this computer's own.
func sshFrom() string {
	from, _, _ := strings.Cut(os.Getenv("SSH_CONNECTION"), " ")
	if isLoopback(from) {
		return ""
	}
	return from
}

type client struct {
	base  string
	token string       // for that server only
	pin   []byte       // the fingerprint of the certificate it must show
	web   *http.Client // goes on only with that certificate
	// proven: an owner's command on this computer. It carries the key, so it uses TLS here too: something else
	// may be listening on the port in the service's place.
	proven bool
}

// maxAnswer is the most that the client reads of one answer.
const maxAnswer = 1 << 20

type answer struct {
	ID, Key, State, Message, Warning, Error string
	Notice                                  string
	Notices, Position                       int
	Cards                                   []int  // the GPUs it got
	CUDA                                    string // the same for CUDA_VISIBLE_DEVICES, if the job runs on that computer
	Stop                                    bool
	Token, Server, Device, Ticket           string // from pairing, and for the status page
	Owner                                   bool
	ByOwner                                 bool       `json:"by_owner"`
	EstimatedStart                          *time.Time `json:"estimated_start"`
	Expires                                 *time.Time
	code                                    int
}

func (a answer) print(w io.Writer) {
	fmt.Fprintf(w, "[%s] %s\n", a.ID, a.Message)
	if a.Position > 0 {
		fmt.Fprintf(w, "  position %d in line", a.Position)
		if a.EstimatedStart != nil {
			fmt.Fprintf(w, ", probably free around %s", a.EstimatedStart.Local().Format("15:04"))
		}
		fmt.Fprintln(w)
	}
	if a.Expires != nil {
		fmt.Fprintf(w, "  expires at %s unless you extend it\n", a.Expires.Local().Format("15:04"))
	}
	if a.Warning != "" {
		fmt.Fprintf(w, "  WARNING: %s\n", a.Warning)
	}
}

func (c client) send(method, path string, v url.Values) (*http.Response, error) {
	target, body := c.base+path, ""
	if c.proven { // the owner's key goes only to the service that holds this computer's certificate
		target = "https" + strings.TrimPrefix(target, "http")
	}
	if method == "GET" {
		target += "?" + v.Encode()
	} else {
		body = v.Encode()
	}
	r, err := http.NewRequest(method, target, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	if method == "POST" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	// A token leaves only over https, after the server has shown its certificate, or to this computer itself.
	if c.token != "" && (r.URL.Scheme == "https" || c.local()) {
		r.Header.Set(tokenHeader, c.token)
	}
	return c.web.Do(r)
}

func decode(r *http.Response, err error) (a answer, _ error) {
	if err != nil {
		return a, err
	}
	defer r.Body.Close()
	a.code = r.StatusCode
	if err := json.NewDecoder(io.LimitReader(r.Body, maxAnswer)).Decode(&a); err != nil {
		return a, fmt.Errorf("unexpected answer (HTTP %d): %w", r.StatusCode, err)
	}
	// What a server says ends up in a terminal and in front of an AI session, and CUDA in a job's environment.
	for _, f := range []*string{&a.ID, &a.Key, &a.State, &a.Message, &a.Warning, &a.Error, &a.Notice, &a.Server, &a.Device} {
		*f = clean(*f)
	}
	if strings.Trim(a.CUDA, "0123456789,") != "" {
		a.CUDA = ""
	}
	if len(a.Cards) > 64 {
		a.Cards = nil
	}
	return a, nil
}

func (c client) post(path string, v url.Values) (answer, error) {
	return decode(c.send("POST", path, v))
}
func (c client) get(path string, v url.Values) (answer, error) { return decode(c.send("GET", path, v)) }

// must prints a failure and exits with the matching code.
func (c client) must(a answer, err error) answer {
	var no refused
	if errors.As(err, &no) { // it is there, but this computer may not use it yet: a person must act
		fmt.Fprintln(os.Stderr, "dunneturnstile: "+no.why)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "dunneturnstile: service unreachable at %s: %v\n", c.base, err)
		os.Exit(4)
	}
	if a.Error != "" {
		if a.ByOwner {
			fmt.Fprintln(os.Stderr, "OWNER: "+a.Error)
			os.Exit(ownerStopped)
		}
		fmt.Fprintln(os.Stderr, a.Error)
		if a.code == 404 {
			os.Exit(3)
		}
		os.Exit(2)
	}
	return a
}

// finish waits for up to the given minutes, says how it stands, and exits with 1 if still in line.
func (c client) finish(a answer, wait float64) {
	a = c.waitFor(a, time.Now().Add(mins(wait)))
	a.print(os.Stdout)
	if a.CUDA != "" {
		fmt.Printf("  set this for the job: %s\n", strings.Join(a.gpuEnv(), " "))
	}
	if a.Stop {
		os.Exit(ownerStopped)
	}
	if a.State != active {
		os.Exit(1)
	}
}

// waitFor long-polls until the claim is granted or the time is up. It rides out short outages,
// such as the service restarting.
func (c client) waitFor(a answer, until time.Time) answer {
	id, failures, seen := a.ID, 0, a.Notices
	for a.State == waiting && time.Now().Before(until) {
		sec := min(50, time.Until(until).Seconds())
		next, err := c.get("/wait", url.Values{"id": {id}, "timeout": {fmt.Sprintf("%.0f", sec)}, "seen": {fmt.Sprint(seen)}})
		if err != nil {
			if failures++; failures < 10 {
				time.Sleep(3 * time.Second)
				continue
			}
		}
		failures = 0
		a = c.must(next, err)
		seen = a.tellNotice(seen)
	}
	return a
}

// tellNotice prints the owner's latest decision if it is new, and returns how many are known now.
func (a answer) tellNotice(seen int) int {
	if a.Notices <= seen {
		return seen
	}
	fmt.Fprintf(os.Stderr, "OWNER: %s.\n", a.Notice)
	return a.Notices
}

// gpuEnv is what tells a job which GPUs are its own.
func (a answer) gpuEnv() (env []string) {
	if len(a.Cards) > 0 {
		env = append(env, jobGPUs+"="+numbers(a.Cards, false))
	}
	if a.CUDA != "" { // without the first, CUDA may number the cards differently
		env = append(env, "CUDA_DEVICE_ORDER=PCI_BUS_ID", "CUDA_VISIBLE_DEVICES="+a.CUDA)
	}
	return
}

// nested looks for a claim on the same server that this command already runs under.
func (c client) nested() (id string, gpus int, ok bool) {
	for _, e := range strings.Fields(os.Getenv(insideClaims)) {
		if p := strings.Split(e, "#"); len(p) >= 2 && p[0] == c.base {
			if len(p) > 2 {
				fmt.Sscanf(p[2], "gpus=%d", &gpus)
			}
			return p[1], gpus, true
		}
	}
	return
}

func (c client) run(form url.Values, args []string) int {
	path, err := exec.LookPath(args[0])
	if err != nil { // find out before waiting in line
		fmt.Fprintln(os.Stderr, err)
		return 127
	}
	sig := make(chan os.Signal, 4)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)

	if id, gpus, ok := c.nested(); ok {
		if n, _ := strconv.Atoi(form.Get("gpus")); n > gpus {
			fmt.Fprintf(os.Stderr, "dunneturnstile: this runs inside claim %s, which holds %d GPUs. Ask for everything the job needs in the outer claim.\n", id, gpus)
			return 2
		}
		fmt.Fprintf(os.Stderr, "dunneturnstile: already inside claim %s, no second claim made\n", id)
		cmd := command(path, args)
		if err := cmd.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 126
		}
		go func() {
			for s := range sig {
				stopJob(cmd.Process.Pid, s.(syscall.Signal))
			}
		}()
		return exitCode(cmd.Wait())
	}

	a := c.must(c.post("/claim", form))
	id := url.Values{"id": {a.ID}}
	release := func() {
		for range 5 {
			if _, err := c.post("/release", id); err == nil {
				return
			}
			time.Sleep(2 * time.Second)
		}
		fmt.Fprintln(os.Stderr, "dunneturnstile: could not release; the service will notice within 3 minutes")
	}
	if a.State == waiting {
		a.print(os.Stderr)
		got := make(chan answer, 1)
		go func() { got <- c.waitFor(a, time.Now().AddDate(1, 0, 0)) }()
		select {
		case a = <-got:
		case <-sig:
			release()
			return 130
		}
	}
	defer release()
	a.print(os.Stderr)

	cmd := command(path, args)
	mark := c.base + "#" + a.ID
	if len(a.Cards) > 0 {
		mark += fmt.Sprintf("#gpus=%d", len(a.Cards))
	}
	cmd.Env = append(os.Environ(), insideClaims+"="+strings.TrimSpace(os.Getenv(insideClaims)+" "+mark))
	cmd.Env = append(cmd.Env, a.gpuEnv()...)
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 126
	}
	tieToUs(cmd.Process)
	id.Set("pid", fmt.Sprint(cmd.Process.Pid)) // the claim lasts as long as the job, even if we are killed
	c.post("/beat", id)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	stop := make(chan bool, 1)
	var ended atomic.Bool
	go func() {
		if c.listen(id, a.Notices, &ended) == ownerStopped {
			stop <- true
		}
	}()
	stopped := false
	for {
		select {
		case err := <-done:
			ended.Store(true) // before the release, which listen would take for somebody else's doing
			if stopped {
				return ownerStopped
			}
			return exitCode(err)
		case s := <-sig:
			stopJob(cmd.Process.Pid, s.(syscall.Signal))
		case <-stop:
			stopped = true
			go endJob(cmd.Process.Pid)
		}
	}
}

// listen reports in for as long as the claim lasts, and passes on what the owner decides, at once.
// It returns ownerStopped if the job must stop, and 0 if the claim ended some other way. A running
// job whose claim is taken away goes on: only its session can judge what to do. For a job that this
// client runs, ended tells when it is over.
func (c client) listen(id url.Values, seen int, ended *atomic.Bool) int {
	for {
		v := url.Values{"id": id["id"], "key": id["key"], "pid": id["pid"], "timeout": {"30"}, "seen": {fmt.Sprint(seen)}}
		a, err := c.post("/beat", v)
		switch {
		case ended != nil && ended.Load():
			return 0
		case err != nil || a.code == 401 || a.code >= 500:
			time.Sleep(5 * time.Second)
		case a.code == 404 && ended != nil && a.Stop:
			fmt.Fprintf(os.Stderr, "OWNER: %s.\n", a.Error)
			return ownerStopped
		case a.code == 404 && ended != nil:
			who := "WARNING"
			if a.ByOwner {
				who = "OWNER"
			}
			fmt.Fprintf(os.Stderr, "%s: %s. The job still runs.\n", who, a.Error)
			return 0
		case a.code == 404 && a.ByOwner:
			fmt.Fprintln(os.Stderr, "OWNER: "+a.Error)
			return ownerStopped
		case a.code == 404:
			fmt.Fprintln(os.Stderr, a.Error)
			return 0
		case a.Stop:
			fmt.Fprintf(os.Stderr, "OWNER: %s. Don't start it again before you have asked.\n", a.Notice)
			return ownerStopped
		default:
			seen = a.tellNotice(seen)
		}
	}
}

func command(path string, args []string) *exec.Cmd {
	cmd := exec.Command(path, args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd
}

func exitCode(err error) int {
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ee):
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return max(ee.ExitCode(), 1)
	}
	fmt.Fprintln(os.Stderr, err)
	return 1
}

func (c client) fetchStatus(since, timeout int) (Status, error) {
	s, _, err := c.fetchStatusCode(since, timeout)
	return s, err
}

// fetchStatusCode also gives the HTTP code, 0 if there was no answer.
func (c client) fetchStatusCode(since, timeout int) (s Status, code int, err error) {
	r, err := c.send("GET", "/status", url.Values{"since": {fmt.Sprint(since)}, "timeout": {fmt.Sprint(timeout)}})
	if err != nil {
		return s, 0, err
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		a, err := decode(r, nil)
		if err == nil {
			err = errors.New(a.Error)
		}
		return s, r.StatusCode, err
	}
	err = json.NewDecoder(io.LimitReader(r.Body, maxAnswer)).Decode(&s)
	s.Server, s.Program, s.Device = clip(s.Server, 80), clip(s.Program, 40), clip(s.Device, 40)
	for i := range s.Notes {
		s.Notes[i] = clip(s.Notes[i], 300)
	}
	for i := range s.Claims {
		c := &s.Claims[i]
		c.ID, c.Key, c.Host, c.Work = clip(c.ID, 20), clip(c.Key, 60), clip(c.Host, 60), clip(c.Work, 200)
		c.Reason, c.Warning, c.Notice = clip(c.Reason, 400), clip(c.Warning, 400), clip(c.Notice, 400)
	}
	for card, use := range s.OwnerUse {
		s.OwnerUse[card] = clip(use, 80)
	}
	return s, r.StatusCode, err
}

func (c client) status() {
	s, err := c.fetchStatus(-1, 0)
	if err != nil {
		c.must(answer{}, err)
	}
	for _, l := range s.lines() {
		fmt.Println(l.text)
	}
}

type line struct {
	text, id         string
	waiting, canStop bool
}

// lines describes the state in words, for the command line and the tray menu.
func (s Status) lines() []line {
	head := fmt.Sprintf("cores: %d of %d claimed | RAM: %g of %g GB claimed, %g GB really free", s.CPUClaimed, s.Cores, s.RAMClaimed, s.RAMBudgetGB, s.RAMFreeGB)
	switch {
	case len(s.GPUs) == 1:
		head += " | GPU: " + cmp.Or(s.gpuUser(s.GPUs[0].Index), "free")
	case len(s.GPUs) > 1:
		head += fmt.Sprintf(" | GPUs: %d of %d in use", s.gpusInUse(), len(s.GPUs))
	}
	out := []line{{text: head}}
	var queue []line
	for _, c := range s.Claims {
		if c.State != active {
			queue = append(queue, line{fmt.Sprintf("waiting %d. %s on %s wants %s for %g min: %s", len(queue)+1, c.Key, c.Host, c.what(), c.Minutes, c.Reason), c.ID, true, false})
			continue
		}
		left := fmt.Sprintf("%.0f min left", c.ExpectedEnd.Sub(s.Now).Minutes())
		if s.Now.After(c.ExpectedEnd) {
			left = fmt.Sprintf("%.0f min late", s.Now.Sub(c.ExpectedEnd).Minutes())
		}
		l := fmt.Sprintf("%s: %s on %s, %s (%s)", c.what(), c.Key, c.Host, left, c.Work)
		if c.Warning != "" {
			l += " WARNING: " + c.Warning
		}
		out = append(out, line{l, c.ID, false, c.CanStop})
	}
	return append(out, queue...)
}

// gpuUser says who has a GPU, or "".
func (s Status) gpuUser(card int) string {
	for _, c := range s.Claims {
		if c.State == active && slices.Contains(c.Cards, card) {
			return c.Key + " on " + c.Host
		}
	}
	if use := s.OwnerUse[card]; use != "" {
		return "the owner (" + use + ")"
	}
	return ""
}

func (s Status) gpusInUse() (n int) {
	for _, g := range s.GPUs {
		if s.gpuUser(g.Index) != "" {
			n++
		}
	}
	return
}
