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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/cel-go/cel"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// The gate image in call mode is one scheduled call of an AgentTrigger (0003 §5): it starts the run
// asynchronously, with one idempotency key per scheduled time, and follows it until it ends.

// expression is a whole JSON string value written "${expr}", as in Flows (0001 §3, Expressions).
var expression = regexp.MustCompile(`^\$\{(.+)\}$`)

var triggerEnv, _ = cel.NewEnv(cel.Variable("trigger", cel.MapType(cel.StringType, cel.StringType)))

// CheckTriggerInput compiles a trigger's input expressions; the operator refuses one that does not compile.
// It answers whether the input has expressions, so that literal input can be checked against the schema.
func CheckTriggerInput(raw []byte) (bool, error) {
	found := false
	_, err := expandExpressions(raw, func(s string) (any, error) {
		found = true
		_, iss := triggerEnv.Compile(s)
		return nil, iss.Err()
	})
	return found, err
}

// TriggerInput evaluates a trigger's input for one scheduled time.
func TriggerInput(raw []byte, name string, scheduled time.Time) (json.RawMessage, error) {
	vars := map[string]any{"trigger": map[string]string{"name": name, "scheduledTime": scheduled.UTC().Format(time.RFC3339)}}
	v, err := expandExpressions(raw, func(s string) (any, error) {
		ast, iss := triggerEnv.Compile(s)
		if iss.Err() != nil {
			return nil, iss.Err()
		}
		prg, err := triggerEnv.Program(ast)
		if err != nil {
			return nil, err
		}
		out, _, err := prg.Eval(vars)
		if err != nil {
			return nil, err
		}
		native, err := out.ConvertToNative(reflect.TypeFor[*structpb.Value]())
		if err != nil {
			return nil, err
		}
		b, err := protojson.Marshal(native.(*structpb.Value))
		return json.RawMessage(b), err
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

// expandExpressions decodes JSON and replaces every "${expr}" string with what f gives for expr.
func expandExpressions(raw []byte, f func(expr string) (any, error)) (any, error) {
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	var walk func(any) (any, error)
	walk = func(v any) (any, error) {
		switch t := v.(type) {
		case string:
			if m := expression.FindStringSubmatch(t); m != nil {
				out, err := f(m[1])
				if err != nil {
					return nil, fmt.Errorf("%s: %w", t, err)
				}
				return out, nil
			}
		case map[string]any:
			for k, e := range t {
				out, err := walk(e)
				if err != nil {
					return nil, err
				}
				t[k] = out
			}
		case []any:
			for i, e := range t {
				out, err := walk(e)
				if err != nil {
					return nil, err
				}
				t[i] = out
			}
		}
		return v, nil
	}
	return walk(v)
}

// ScheduledTime reads a CronJob Job's scheduled time from its name, <cronjob>-<minutes since the epoch>.
// A Job created by hand has none: it gets now, so it is a call of its own.
func ScheduledTime(job string, now time.Time) time.Time {
	if _, minutes, ok := strings.CutLast(job, "-"); ok {
		if m, err := strconv.ParseInt(minutes, 10, 64); err == nil {
			return time.Unix(m*60, 0).UTC()
		}
	}
	return now.UTC().Truncate(time.Second)
}

// CallOptions are one scheduled call.
type CallOptions struct {
	URL       string // the interface's route
	Input     json.RawMessage
	Trigger   string
	Key       string // the trigger's UID: with the scheduled time, the idempotency key
	Scheduled time.Time
	TokenFile string // re-read for every request: the kubelet refreshes it
	HTTP      *http.Client
	Poll      time.Duration
}

// CallResult is what a call writes as the Job's termination message.
type CallResult struct {
	RunID  string                     `json:"runId"`
	Status crewkubev1alpha1.RunPhase  `json:"status"`
	Error  *crewkubev1alpha1.RunError `json:"error,omitempty"`
}

// Call starts the run and follows it until it ends. A retried Job sends the same key and follows the same run.
func Call(ctx context.Context, o CallOptions) (CallResult, error) {
	input, err := TriggerInput(o.Input, o.Trigger, o.Scheduled)
	if err != nil {
		return CallResult{}, fmt.Errorf("input: %w", err)
	}
	var ref runRef
	err = o.send(ctx, http.MethodPost, o.URL, input, http.StatusAccepted, &ref, func(h http.Header) {
		h.Set("Content-Type", "application/json")
		h.Set("Prefer", "respond-async")
		h.Set("Idempotency-Key", o.Key+"/"+o.Scheduled.UTC().Format(time.RFC3339))
	})
	if err != nil {
		return CallResult{}, err
	}
	runURL := o.URL[:strings.Index(o.URL, "/v1/")] + "/v1/runs/" + ref.RunID
	for {
		var view runView
		if err := o.send(ctx, http.MethodGet, runURL, nil, http.StatusOK, &view, nil); err != nil {
			return CallResult{RunID: ref.RunID}, err
		}
		if view.Status.Finished() {
			return CallResult{RunID: ref.RunID, Status: view.Status, Error: view.Error}, nil
		}
		select {
		case <-ctx.Done():
			return CallResult{RunID: ref.RunID, Status: view.Status}, ctx.Err()
		case <-time.After(o.Poll):
		}
	}
}

func (o CallOptions) send(ctx context.Context, method, url string, body []byte, want int, out any, headers func(http.Header)) error {
	token, err := os.ReadFile(o.TokenFile)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	if headers != nil {
		headers(req.Header)
	}
	resp, err := o.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != want {
		return fmt.Errorf("%s %s: %d %s", method, url, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return json.Unmarshal(b, out)
}
