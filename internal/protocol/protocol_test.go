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

package protocol

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const valid = `{"contract":"1.0","gateURL":"http://127.0.0.1:8082","agent":{"namespace":"shop","name":"support"},
"model":{"provider":"local","protocol":"openai-chat","name":"m","baseURL":"http://127.0.0.1:8082/internal/models/local"},
"interfaces":[{"name":"ask","version":"v1","inputSchema":{},"outputSchema":{}}],"futureField":true}`

func TestReadAgentConfig(t *testing.T) {
	c, err := ReadAgentConfig(write(t, valid))
	if err != nil {
		t.Fatal(err)
	}
	if c.Agent.Name != "support" || c.Model.Protocol != OpenAIChat || len(c.Interfaces) != 1 {
		t.Errorf("read %+v", c)
	}
}

func TestReadAgentConfigRefuses(t *testing.T) {
	for name, content := range map[string]string{
		"not JSON":         `{`,
		"no gateURL":       `{"contract":"1.0","model":{"provider":"p","protocol":"openai-chat"},"interfaces":[{}]}`,
		"other contract":   `{"contract":"9.9","model":{"provider":"p","protocol":"openai-chat"},"interfaces":[{}]}`,
		"no provider":      `{"contract":"1.0","gateURL":"http://g","model":{"protocol":"openai-chat"},"interfaces":[{}]}`,
		"unknown protocol": `{"contract":"1.0","gateURL":"http://g","model":{"provider":"p","protocol":"grpc"},"interfaces":[{}]}`,
		"no interfaces":    `{"contract":"1.0","gateURL":"http://g","model":{"provider":"p","protocol":"openai-chat"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ReadAgentConfig(write(t, content)); err == nil {
				t.Error("accepted")
			}
		})
	}
}

func TestCompatibleConfig(t *testing.T) {
	for v, want := range map[string]bool{
		ContractVersion: true, "1.1": true, // its own and the next minor version (0002 §2)
		"0.5": false, "1.2": false, "2.0": false, "": false, "1": false, "1.x": false,
	} {
		if got := CompatibleConfig(v); got != want {
			t.Errorf("CompatibleConfig(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestRunsRunner(t *testing.T) {
	for v, want := range map[string]bool{
		ContractVersion: true, // and the previous minor version, which 1.0 does not have (0002 §6)
		"0.5":           false, "0.9": false, "1.1": false, "2.0": false, "": false, "1.x": false,
	} {
		if got := RunsRunner(v); got != want {
			t.Errorf("RunsRunner(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestAmounts(t *testing.T) {
	for in, want := range map[string]int64{"0": 0, "3": 3_000_000, "0.15": 150_000, "12.000001": 12_000_001, "0.5": 500_000} {
		got, err := ParseAmount(in)
		if err != nil || got != want {
			t.Errorf("ParseAmount(%q) = %d, %v; want %d", in, got, err, want)
		}
		if back := FormatAmount(got); back != in {
			t.Errorf("FormatAmount(%d) = %q; want %q", got, back, in)
		}
	}
	for _, in := range []string{"", ".5", "1.", "1.1234567", "-1", "1e3", "1.2.3", "abc"} {
		if _, err := ParseAmount(in); err == nil {
			t.Errorf("ParseAmount(%q) succeeded", in)
		}
	}
}
