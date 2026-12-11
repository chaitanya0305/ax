// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package runner

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// prSetChildSubreaper is PR_SET_CHILD_SUBREAPER from <linux/prctl.h>.
const prSetChildSubreaper = 36

// initHelperEnv makes the test binary act as the init under test, in a process
// of its own, so that reaping every child cannot take the exit status of a
// command another test waits for.
const initHelperEnv = "AX_RUNNER_INIT_TEST_HELPER"

func init() {
	if script := os.Getenv(initHelperEnv); script != "" {
		os.Exit(initHelper(script))
	}
}

// initHelper stands in for PID 1: as a child subreaper it inherits the
// orphans of its descendants, as PID 1 does. It runs script under
// superviseInit and prints the exit code and how many zombie children are
// left.
func initHelper(script string) int {
	if _, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, prSetChildSubreaper, 1, 0); errno != 0 {
		fmt.Println("prctl:", errno)
		return 1
	}
	code := superviseInit(exec.Command("sh", "-c", script))
	// Give orphans that are still running time to exit; none of them may
	// stay a zombie.
	time.Sleep(500 * time.Millisecond)
	fmt.Printf("code=%d zombies=%d\n", code, zombieChildren(os.Getpid()))
	return 0
}

// zombieChildren counts the zombie processes whose parent is ppid.
func zombieChildren(ppid int) int {
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	n := 0
	for _, p := range stats {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		// pid (comm) state ppid ...; comm may contain spaces.
		fields := strings.Fields(string(data[bytes.LastIndexByte(data, ')')+1:]))
		if len(fields) < 2 {
			continue
		}
		if parent, _ := strconv.Atoi(fields[1]); parent == ppid && fields[0] == "Z" {
			n++
		}
	}
	return n
}

func runInitHelper(t *testing.T, script string, signal syscall.Signal) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), initHelperEnv+"="+script)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if signal != 0 {
		time.Sleep(500 * time.Millisecond)
		_ = cmd.Process.Signal(signal)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("init helper: %v\n%s", err, &out)
	}
	return strings.TrimSpace(out.String())
}

func TestSuperviseInit_ReapsOrphans(t *testing.T) {
	// Each inner shell exits at once and leaves its sleep to the init.
	script := "for i in 1 2 3 4 5 6 7 8 9 10; do sh -c 'sleep 0.1 &'; done; sleep 1; exit 3"
	if got, want := runInitHelper(t, script, 0), "code=3 zombies=0"; got != want {
		t.Errorf("init output = %q, want %q", got, want)
	}
}

func TestSuperviseInit_ForwardsSignals(t *testing.T) {
	script := "trap 'exit 7' TERM; while :; do sleep 0.1; done"
	if got, want := runInitHelper(t, script, syscall.SIGTERM), "code=7 zombies=0"; got != want {
		t.Errorf("init output after SIGTERM = %q, want %q", got, want)
	}
}

func TestSuperviseInit_ReportsSignalExit(t *testing.T) {
	if got, want := runInitHelper(t, "kill -KILL $$", 0), "code=137 zombies=0"; got != want {
		t.Errorf("init output = %q, want %q", got, want)
	}
}
