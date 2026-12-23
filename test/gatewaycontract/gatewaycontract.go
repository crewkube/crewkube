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

// Package gatewaycontract checks a model gateway against the gateway contract (proposal 0001, §5):
// what CrewKube expects of an existing gateway behind a ModelProvider of type openai-compatible.
package gatewaycontract

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Target is the gateway under test.
type Target struct {
	// URL is the base of its OpenAI-compatible API, such as http://gateway/v1.
	URL string
	// Model is a model name or alias the gateway serves.
	Model string
	// Key, if set, is sent as a bearer token.
	Key string
	// ExhaustedModel, if set, names a model whose quota is used up, so the gateway answers 429.
	ExhaustedModel string
}

// answer is the part of a Chat Completions response the contract needs.
type answer struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content *string `json:"content"`
		} `json:"message"`
		Logprobs *struct {
			Content []struct {
				Token   string  `json:"token"`
				Logprob float64 `json:"logprob"`
			} `json:"content"`
		} `json:"logprobs"`
	} `json:"choices"`
}

// Run checks every expectation of the contract that a test can observe from outside.
func Run(t *testing.T, g Target) {
	t.Run("Chat Completions with the Crewkube headers", func(t *testing.T) {
		a := complete(t, g, g.Model, nil, http.StatusOK)
		if len(a.Choices) == 0 || a.Choices[0].Message.Content == nil {
			t.Error("the answer has no message content")
		}
	})
	t.Run("the model that answered in every response", func(t *testing.T) {
		if a := complete(t, g, g.Model, nil, http.StatusOK); a.Model == "" {
			t.Error("the answer does not name the model that answered")
		}
	})
	t.Run("token probabilities passed through", func(t *testing.T) {
		a := complete(t, g, g.Model, map[string]any{"logprobs": true, "top_logprobs": 5}, http.StatusOK)
		if len(a.Choices) == 0 || a.Choices[0].Logprobs == nil || len(a.Choices[0].Logprobs.Content) == 0 {
			t.Error("the answer has no token probabilities")
		}
	})
	t.Run("429 with Retry-After when a quota is used up", func(t *testing.T) {
		if g.ExhaustedModel == "" {
			t.Skip("no model with a used-up quota given")
		}
		complete(t, g, g.ExhaustedModel, nil, http.StatusTooManyRequests)
	})
}

// complete sends one Chat Completions request as the gate does and checks the status.
func complete(t *testing.T, g Target, model string, extra map[string]any, want int) answer {
	t.Helper()
	body := map[string]any{"model": model, "max_tokens": 16,
		"messages": []map[string]string{{"role": "user", "content": "Say yes."}}}
	maps.Copy(body, extra)
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, strings.TrimSuffix(g.URL, "/")+"/chat/completions", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if g.Key != "" {
		req.Header.Set("Authorization", "Bearer "+g.Key)
	}
	// What the gate sends on every model call; a gateway must accept them.
	req.Header.Set("Crewkube-Agent", "contract/test")
	req.Header.Set("Crewkube-Run-Id", "0123456789abcdef")
	req.Header.Set("Crewkube-Budget", "duration=30000ms")
	req.Header.Set("Traceparent", "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01")
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		t.Fatalf("status %d, want %d: %.300s", resp.StatusCode, want, out)
	}
	if want == http.StatusTooManyRequests {
		if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err != nil || s < 0 {
			if _, err := http.ParseTime(resp.Header.Get("Retry-After")); err != nil {
				t.Errorf("a 429 needs a Retry-After, got %q", resp.Header.Get("Retry-After"))
			}
		}
		return answer{}
	}
	var a answer
	if err := json.Unmarshal(out, &a); err != nil {
		t.Fatalf("not a Chat Completions answer: %v: %.300s", err, out)
	}
	return a
}
