package main

import (
	"os"
	"runtime"
	"testing"
)

func TestMemory(t *testing.T) {
	total, free := memory()
	if total <= 0 || total > 1<<14 || free <= 0 || free > total {
		t.Fatal("not plausible:", total, free)
	}
}

func TestProcesses(t *testing.T) {
	procs, err := processes()
	if err != nil {
		t.Fatal(err)
	}
	if me := procs[os.Getpid()]; me.parent != os.Getppid() || me.name == "" {
		t.Fatalf("this test is not in the list as it should be: %+v", me)
	}
	if !alive(os.Getpid()) || alive(1<<22+4) && runtime.GOOS != "linux" {
		t.Fatal("alive is wrong")
	}
}

func TestOwnerUse(t *testing.T) {
	procs := map[int]proc{
		1:  {0, "init", ""},
		10: {1, "steam.exe", `C:\Steam\steam.exe`},
		11: {10, "launcher.exe", ""},
		12: {11, "Game.exe", ""},
		13: {1, "other.exe", `D:\SteamLibrary\steamapps\common\Other\other.exe`},
		14: {1, "Headset.exe", ""},
		15: {1, "python.exe", ""},
		16: {16, "loop", ""},
	}
	got := ownerCandidates(procs, []string{" headset "})
	if len(got) != 4 || got[12] != "Game" || got[13] != "other" || got[14] != "Headset" || got[11] != "launcher" {
		t.Fatal(got)
	}
	smi := `
| Processes:                                                                              |
|  GPU   GI   CI              PID   Type   Process name                        GPU Memory |
|=========================================================================================|
|    0   N/A  N/A              12    C+G   ...Game.exe                              N/A   |
|    1   N/A  N/A              13      G   other.exe                                N/A   |
|    0   N/A  N/A              15      C   python.exe                               N/A   |
`
	if use := onGPU(got, smi); len(use) != 2 || use[0] != "Game" || use[1] != "other" {
		t.Fatalf("got %v", use)
	}
}
