//go:build darwin || linux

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
	"time"
)

// stopGrace is how long a job gets to tidy up after the owner stopped it.
const stopGrace = 15 * time.Second

func defaultDataDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	return filepath.Join(dir, dataName)
}

// clientDir is where the client keeps what it knows of other computers.
func clientDir() string { return dataDir() }

// tighten closes the service's files to other accounts, also where an older version left them open.
func tighten(dir string) {
	if dir == defaultDataDir() {
		os.Chmod(dir, 0o700)
	}
	for _, f := range []string{"config.json", "state.json", "devices.json", "owner.key", "tls.key", "tls.crt"} {
		os.Chmod(filepath.Join(dir, f), 0o600)
	}
}

// alive also counts processes of other users, such as a job started with sudo.
func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// stopJob signals a job and everything it started. A shell script would otherwise end and
// leave its test run going.
func stopJob(root int, s syscall.Signal) {
	for _, pid := range jobTree(root) {
		syscall.Kill(pid, s)
	}
}

// endJob asks a job to end, and after a while ends what is left of it.
func endJob(root int) {
	tree := jobTree(root)
	for _, pid := range tree {
		syscall.Kill(pid, syscall.SIGTERM)
	}
	time.Sleep(stopGrace)
	for _, pid := range tree {
		syscall.Kill(pid, syscall.SIGKILL)
	}
}

func jobTree(root int) []int {
	procs, err := processes()
	if err != nil {
		log.Printf("process list: %v", err)
	}
	children := map[int][]int{}
	for pid, p := range procs {
		children[p.parent] = append(children[p.parent], pid)
	}
	tree := []int{root}
	for i := 0; i < len(tree); i++ {
		tree = append(tree, children[tree[i]]...)
	}
	return tree
}

func runServer(dir string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serve(ctx, dir)
}

func tieToUs(*os.Process)  {}
func hideWindow(*exec.Cmd) {}
func runTray(string)       {}
