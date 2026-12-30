package main

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// These tests build the program and use it as people do: a real service, real clients, real jobs.

// TestMain lets this test binary play the job: with JOB set it does that and nothing else.
func TestMain(m *testing.M) {
	if job := os.Getenv("JOB"); job != "" {
		playJob(job)
		return
	}
	code := m.Run()
	if built != "" {
		os.RemoveAll(filepath.Dir(built))
	}
	os.Exit(code)
}

var built string // the program under test

var build = sync.OnceValue(func() error {
	dir, err := os.MkdirTemp("", "dunneturnstile-test")
	if err != nil {
		return err
	}
	built = filepath.Join(dir, "dunneturnstile")
	if runtime.GOOS == "windows" {
		built += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", built, ".").CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, out)
	}
	return nil
})

func playJob(job string) {
	name, arg, _ := strings.Cut(job, " ")
	switch name {
	case "exit":
		var code int
		fmt.Sscan(arg, &code)
		os.Exit(code)
	case "cards":
		os.WriteFile(arg, []byte(os.Getenv(jobGPUs)), 0o600)
	case "sleep": // says that it started, then stays
		os.WriteFile(arg, []byte(fmt.Sprint(os.Getpid())), 0o600)
		time.Sleep(time.Minute)
	case "nested": // a script that wraps its own steps
		cmd := exec.Command(arg, "run", "--key", "inner", "--work", "w", "--minutes", "1", "--cpu", "1", "--", os.Args[0])
		cmd.Env = append(os.Environ(), "JOB=exit 7")
		cmd.Stderr = os.Stderr
		cmd.Run()
		os.Exit(cmd.ProcessState.ExitCode())
	}
}

type world struct {
	t             *testing.T
	exe, url, dir string
	service       *exec.Cmd
	env           []string // more, for the clients started from here on
}

type output struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) { o.mu.Lock(); defer o.mu.Unlock(); return o.b.Write(p) }
func (o *output) String() string              { o.mu.Lock(); defer o.mu.Unlock(); return o.b.String() }

func newWorld(t *testing.T) *world {
	if testing.Short() {
		t.Skip("builds and runs the program")
	}
	t.Parallel() // each test has its own service
	if err := build(); err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, exe: built, dir: t.TempDir()}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	w.url = "http://" + ln.Addr().String()
	config := fmt.Sprintf(`{"listen":%q,"cores":4,"ram_budget_gb":2,"min_free_gb":0,"when_memory_short":"warn","gpus":[]}`, ln.Addr())
	ln.Close()
	os.WriteFile(filepath.Join(w.dir, "config.json"), []byte(config), 0o600)
	w.startService()
	t.Cleanup(w.stopService)
	return w
}

func (w *world) startService() {
	w.t.Helper()
	w.service = exec.Command(w.exe, "serve", "--data", w.dir)
	if err := w.service.Start(); err != nil {
		w.t.Fatal(err)
	}
	w.until("the service answers", func() bool { _, code := w.cli("status"); return code == 0 })
}

func (w *world) stopService() { w.service.Process.Kill(); w.service.Wait() }

func (w *world) until(what string, ok func() bool) {
	w.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	w.t.Fatalf("waited in vain until %s", what)
}

func (w *world) start(job string, args ...string) (*exec.Cmd, *output) {
	w.t.Helper()
	cmd, out := exec.Command(w.exe, args...), &output{}
	cmd.Env = append(append(os.Environ(), "DUNNETURNSTILE_URL="+w.url, "DUNNETURNSTILE_DATA="+w.dir, "DUNNETURNSTILE_TOKEN=", "DUNNETURNSTILE_FINGERPRINT=", "JOB="+job), w.env...)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = time.Second // a job that outlives its client still holds the output
	if err := cmd.Start(); err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { cmd.Process.Kill() })
	return cmd, out
}

func (w *world) cli(args ...string) (string, int) {
	w.t.Helper()
	cmd, out := w.start("", args...)
	c := code(w.t, cmd, out)
	return out.String(), c
}

func code(t *testing.T, cmd *exec.Cmd, out *output) int {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var ee *exec.ExitError
		if err != nil && !errors.As(err, &ee) && !errors.Is(err, exec.ErrWaitDelay) {
			t.Fatal(err)
		}
		return cmd.ProcessState.ExitCode()
	case <-time.After(30 * time.Second):
		t.Fatalf("still running: %s", out)
		return -1
	}
}

func (w *world) run(key, job string) (*exec.Cmd, *output) {
	w.t.Helper()
	return w.start(job, "run", "--key", key, "--work", "test", "--minutes", "5", "--cpu", "4", "--details", "nothing waits for it", "--", os.Args[0])
}

func (w *world) status() string { s, _ := w.cli("status"); return s }

// sleeper is a job that stays, and a way to know that it started.
func (w *world) sleeper(name string) (string, func() bool) {
	f := filepath.Join(w.dir, name)
	return "sleep " + f, func() bool { _, err := os.Stat(f); return err == nil }
}

func TestRunExitCodes(t *testing.T) {
	w := newWorld(t)
	cmd, out := w.run("a", "exit 7")
	if c := code(t, cmd, out); c != 7 || !strings.Contains(out.String(), "GRANTED: 4 cores") {
		t.Fatal(c, out)
	}
	for i := range 10 { // the client's own release must not look like somebody else's
		cmd, out := w.run(fmt.Sprint("quiet", i), "exit 0")
		if code(t, cmd, out); strings.Contains(out.String(), "WARNING") {
			t.Fatal("a false alarm:", out)
		}
	}
	if s := w.status(); strings.Contains(s, "a on") {
		t.Fatal("not released:", s)
	}
	if _, c := w.cli("release", "--key", "nobody"); c != 3 {
		t.Fatal("no such claim:", c)
	}
	if _, c := w.cli("claim", "--key", "x"); c != 2 {
		t.Fatal("bad request:", c)
	}
	if _, c := w.cli("status", "--url", "http://127.0.0.1:1"); c != 4 {
		t.Fatal("unreachable:", c)
	}
}

func TestRunWrappedInsideWrapped(t *testing.T) {
	w := newWorld(t)
	cmd, out := w.run("outer", "nested "+w.exe)
	if c := code(t, cmd, out); c != 7 || !strings.Contains(out.String(), "already inside claim") {
		t.Fatal(c, out)
	}
}

func TestRunOwnerReordersStopsAndTakesAway(t *testing.T) {
	w := newWorld(t)
	job, up := w.sleeper("one")
	one, oneOut := w.run("one", job)
	w.until("one runs", up)
	two, twoOut := w.run("two", "exit 0")
	w.until("two waits", func() bool { return strings.Contains(twoOut.String(), "WAITING") })
	job, up = w.sleeper("three")
	three, threeOut := w.run("three", job)
	w.until("three waits", func() bool { return strings.Contains(threeOut.String(), "WAITING") })

	if out, c := w.cli("owner", "move", "--key", "three", "--to", "first", "--note", "urgent"); c != 0 {
		t.Fatal(c, out)
	}
	w.until("two is told", func() bool {
		return strings.Contains(twoOut.String(), "OWNER: the owner put three ahead of you: urgent.")
	})
	w.stopService() // a restart in between changes nothing
	w.startService()
	w.until("one can be stopped again", func() bool {
		_, c := w.cli("owner", "stop", "--key", "one", "--note", "wrong branch")
		return c == 0
	})
	if c := code(t, one, oneOut); c != ownerStopped || !strings.Contains(oneOut.String(), "OWNER: the owner stopped this job: wrong branch.") {
		t.Fatal("one:", c, oneOut)
	}
	w.until("three runs before two", up)
	if out, c := w.cli("owner", "free", "--key", "two"); c != 0 {
		t.Fatal(c, out)
	}
	if c := code(t, two, twoOut); c != ownerStopped || !strings.Contains(twoOut.String(), "OWNER: the owner took this claim away") {
		t.Fatal("two:", c, twoOut)
	}
	w.cli("owner", "stop", "--key", "three")
	if c := code(t, three, threeOut); c != ownerStopped {
		t.Fatal("three:", c, threeOut)
	}
	w.until("everything is free: "+w.status(), func() bool { return strings.Contains(w.status(), "cores: 0 of 4") })
}

func TestRunClaimMadeByHandHearsTheOwner(t *testing.T) {
	w := newWorld(t)
	w.cli("claim", "--key", "hand", "--work", "w", "--minutes", "5", "--cpu", "1")
	watch, out := w.start("", "watch", "--key", "hand")
	w.until("it can be stopped", func() bool { _, c := w.cli("owner", "stop", "--key", "hand"); return c == 0 })
	if c := code(t, watch, out); c != ownerStopped {
		t.Fatal(c, out)
	}
	if _, c := w.cli("release", "--key", "hand"); c != 0 {
		t.Fatal("it still holds the claim until it releases:", c)
	}
}

func TestRunKilledClient(t *testing.T) {
	w := newWorld(t)
	job, up := w.sleeper("orphan")
	cmd, _ := w.run("orphan", job)
	w.until("it runs", up)
	cmd.Process.Kill()
	cmd.Wait()
	var pid int
	w.until("its number is known", func() bool {
		b, _ := os.ReadFile(filepath.Join(w.dir, "orphan"))
		fmt.Sscan(string(b), &pid)
		return pid != 0
	})
	if runtime.GOOS == "windows" {
		w.until("Windows ends its job", func() bool { return !alive(pid) })
	} else {
		if !alive(pid) {
			t.Fatal("the job should go on")
		}
		stopJob(pid, 9)
	}
	if !strings.Contains(w.status(), "orphan") {
		t.Fatal("the claim stays for now")
	}
	w.cli("release", "--key", "orphan")
}

func (w *world) self() string { return os.Args[0] }

func (w *world) id(key string) string {
	w.t.Helper()
	s, err := newClient(w.url, false, w.dir).fetchStatus(-1, 0)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, c := range s.Claims {
		if c.Key == key {
			return c.ID
		}
	}
	w.t.Fatal("no claim for " + key)
	return ""
}

// The owner's commands find the key by themselves; without it they are refused, also on this computer.
func TestRunOwnerCommandsNeedTheKey(t *testing.T) {
	w := newWorld(t)
	w.cli("claim", "--key", "hand", "--work", "w", "--minutes", "5", "--cpu", "1")
	elsewhere := []string{"DUNNETURNSTILE_DATA=" + t.TempDir()} // an account that can't read the key
	w.env = elsewhere
	for _, args := range [][]string{{"owner", "free", "--key", "hand"}, {"pair"}, {"devices"}} {
		if out, c := w.cli(args...); c != 2 || !strings.Contains(out, "key") {
			t.Fatal(args, c, out)
		}
	}
	if out, c := w.cli("open", "--print"); c != 0 || strings.Contains(out, "unlock") {
		t.Fatal("without the key the page opens for looking only:", c, out)
	}
	if out, c := w.cli("release", "--key", "hand"); c != 0 {
		t.Fatal("sessions need no key for their own claims:", c, out)
	}
	w.env = nil
	if out, c := w.cli("open", "--print"); c != 0 || !strings.Contains(out, w.url+"/#unlock=") {
		t.Fatal(c, out)
	}
	if out, c := w.cli("devices"); c != 0 || !strings.Contains(out, "Only this computer can reach") || !strings.Contains(out, "fingerprint") {
		t.Fatal(c, out)
	}
	fp, c := w.cli("fingerprint")
	if c != 0 || len(strings.TrimSpace(fp)) != 64 {
		t.Fatal(c, fp)
	}
	if out, c := w.cli("doctor"); c != 0 || !strings.Contains(out, "All is well") {
		t.Fatal(c, out)
	}
	if out, c := w.cli("prompt"); c != 0 || !strings.Contains(out, "Taking turns on") {
		t.Fatal(c, out)
	}
	w.stopService()
	if out, c := w.cli("doctor"); c != 1 || !strings.Contains(out, "PROBLEM") || !strings.Contains(out, "->") {
		t.Fatal(c, out)
	}
	for _, f := range []string{"config.json", "owner.key", "tls.key", "state.json"} {
		if st, err := os.Stat(filepath.Join(w.dir, f)); err != nil || (runtime.GOOS != "windows" && st.Mode().Perm()&0o077 != 0) {
			t.Fatal(f, "must be the owner's alone:", err, st)
		}
	}
}
