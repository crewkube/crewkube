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

package gate

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/crewkube/crewkube/internal/protocol"
)

func writeFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadFileDefaults(t *testing.T) {
	f, err := ReadFile(writeFile(t, `{"audience":"crewkube.com/shop","modelURL":"http://ollama:11434/v1",
		"callers":{"ask/v1":["system:serviceaccount:shop:a"]},"limits":{"modelCalls":3}}`))
	if err != nil {
		t.Fatal(err)
	}
	c := f.Config(agentConfig(), "http://127.0.0.1:8081")
	if c.Timeout != 60*time.Second || c.MaxBody != 1<<20 || c.Concurrency != 4 {
		t.Errorf("defaults: %v %d %d", c.Timeout, c.MaxBody, c.Concurrency)
	}
	if c.ModelURL.String() != "http://ollama:11434/v1" || c.RunnerURL != "http://127.0.0.1:8081" {
		t.Errorf("urls: %v %s", c.ModelURL, c.RunnerURL)
	}
	if got := c.Callers[protocol.Interface{Name: "ask", Version: "v1"}]; len(got) != 1 || got[0] != "system:serviceaccount:shop:a" {
		t.Errorf("callers: %v", c.Callers)
	}
	if c.Limits == nil || c.Limits.ModelCalls != 3 {
		t.Errorf("limits: %+v", c.Limits)
	}
}

func TestReadFileRefuses(t *testing.T) {
	for name, content := range map[string]string{
		"not JSON":         `{`,
		"no audience":      `{"modelURL":"http://m/v1"}`,
		"relative URL":     `{"audience":"a","modelURL":"/v1"}`,
		"no model URL":     `{"audience":"a"}`,
		"zero concurrency": `{"audience":"a","modelURL":"http://m/v1","concurrency":0}`,
		"negative timeout": `{"audience":"a","modelURL":"http://m/v1","timeoutSeconds":-1}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ReadFile(writeFile(t, content)); err == nil {
				t.Error("accepted")
			}
		})
	}
	if _, err := ReadFile(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("missing file accepted")
	}
}
