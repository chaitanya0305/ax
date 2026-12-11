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
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

// RunAsInit makes the runner a minimal init when it is PID 1, as it is in
// every task container. PID 1 inherits every process whose parent exits, and
// nothing else reaps them: a command that leaves background processes behind,
// a setup command killed on timeout, or an agent's shells would pile up as
// zombies until the container runs out of PIDs.
//
// As PID 1, RunAsInit starts the program again as its child with the same
// arguments, environment and standard streams, forwards termination signals
// to it, reaps every process that exits, and exits with the child's status
// once the child exits. It never returns there. Anywhere else, including in
// that child, it returns at once, and the caller goes on to [Run]. Reaping in
// a separate process keeps it from taking the exit status of a command the
// runner itself waits for.
func RunAsInit() {
	if os.Getpid() != 1 {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "ax-runner: finding own executable: %v\n", err)
		os.Exit(1)
	}
	child := exec.Command(exe, os.Args[1:]...)
	child.Args[0] = os.Args[0]
	os.Exit(superviseInit(child))
}

// initForwardedSignals are passed on from the init to the runner it started.
var initForwardedSignals = []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGUSR1, syscall.SIGUSR2}

// superviseInit starts child, forwards initForwardedSignals to it, and reaps
// every child process of the current process until child itself exits. It
// returns child's exit code, or 128 plus the signal number when a signal
// ended it, as a shell reports it.
func superviseInit(child *exec.Cmd) int {
	if child.Stdin == nil {
		child.Stdin = os.Stdin
	}
	if child.Stdout == nil {
		child.Stdout = os.Stdout
	}
	if child.Stderr == nil {
		child.Stderr = os.Stderr
	}
	// Subscribe before the child starts, so that neither its exit nor a
	// signal sent right away is missed.
	sigs := make(chan os.Signal, 32)
	signal.Notify(sigs, append([]os.Signal{syscall.SIGCHLD}, initForwardedSignals...)...)
	defer signal.Stop(sigs)

	if err := child.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "ax-runner: starting runner: %v\n", err)
		return 1
	}
	pid := child.Process.Pid
	for sig := range sigs {
		if sig != syscall.SIGCHLD {
			_ = child.Process.Signal(sig)
			continue
		}
		// One SIGCHLD can stand for several exits, so reap until none is left.
		for {
			var ws syscall.WaitStatus
			reaped, err := syscall.Wait4(-1, &ws, syscall.WNOHANG, nil)
			if err == syscall.EINTR {
				continue
			}
			if err != nil || reaped <= 0 {
				break
			}
			if reaped == pid {
				if ws.Signaled() {
					return 128 + int(ws.Signal())
				}
				return ws.ExitStatus()
			}
		}
	}
	return 1
}
