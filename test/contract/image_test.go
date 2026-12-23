/*
Copyright 2026 The CrewKube Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package contract

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/crewkube/crewkube/internal/protocol"
)

// runnerAddress is where every runner serves the runner protocol (0002 §1).
const runnerAddress = "http://127.0.0.1:8081"

// TestImage checks the runner image named in CONTRACT_IMAGE (make contract IMAGE=…) against the contract,
// so runners in any language can be checked (0002 §11). The image runs with host networking, because a
// runner binds to loopback only; the configuration is mounted where 0002 §2 puts it. That needs a Linux
// Docker host: Docker Desktop's host network is its VM's, which the test cannot reach (CI runs it).
func TestImage(t *testing.T) {
	image := os.Getenv("CONTRACT_IMAGE")
	if image == "" {
		t.Skip("set CONTRACT_IMAGE (make contract IMAGE=…) to check a runner image")
	}
	tool := os.Getenv("CONTAINER_TOOL")
	if tool == "" {
		tool = "docker"
	}
	Run(t, func(t *testing.T, cfg *protocol.AgentConfig) string {
		dir := t.TempDir()
		data, _ := json.Marshal(cfg)
		// The image's user is not the test's, so the mount must be readable by anyone.
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(protocol.AgentConfigPath)), data, 0o644); err != nil {
			t.Fatal(err)
		}
		notServing(t)
		out, err := exec.Command(tool, "run", "-d", "--rm", "--network", "host",
			"-v", dir+":"+filepath.Dir(protocol.AgentConfigPath)+":ro", image).CombinedOutput()
		if err != nil {
			t.Fatalf("%s run: %v: %s", tool, err, out)
		}
		id := strings.TrimSpace(string(out))
		t.Cleanup(func() {
			if t.Failed() {
				logs, _ := exec.Command(tool, "logs", id).CombinedOutput()
				t.Logf("runner logs:\n%s", logs)
			}
			_ = exec.Command(tool, "rm", "-f", id).Run()
		})
		return ready(t)
	})
}

// TestCommand checks the runner that CONTRACT_COMMAND starts (make contract COMMAND=…) as a local process,
// with the configuration's path in CREWKUBE_AGENT_CONFIG: a quick check while writing a runner, on any host.
func TestCommand(t *testing.T) {
	command := os.Getenv("CONTRACT_COMMAND")
	if command == "" {
		t.Skip("set CONTRACT_COMMAND (make contract COMMAND=…) to check a runner started as a command")
	}
	Run(t, func(t *testing.T, cfg *protocol.AgentConfig) string {
		path := filepath.Join(t.TempDir(), filepath.Base(protocol.AgentConfigPath))
		data, _ := json.Marshal(cfg)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		notServing(t)
		cmd := exec.Command("sh", "-c", "exec "+command)
		cmd.Env = append(os.Environ(), "CREWKUBE_AGENT_CONFIG="+path)
		var out strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			if t.Failed() {
				t.Logf("runner output:\n%s", out.String())
			}
		})
		return ready(t)
	})
}

// notServing fails the test when a runner still serves: it would answer instead of the new one.
func notServing(t *testing.T) {
	t.Helper()
	if resp, err := http.Get(runnerAddress + "/health/live"); err == nil {
		_ = resp.Body.Close()
		t.Fatalf("a runner already serves %s; one test may start one runner at a time", runnerAddress)
	}
}

// ready waits until the runner on runnerAddress is ready.
func ready(t *testing.T) string {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if resp, err := http.Get(runnerAddress + "/health/ready"); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return runnerAddress
			}
		}
	}
	t.Fatalf("the runner was not ready on %s within 30s", runnerAddress)
	return ""
}
