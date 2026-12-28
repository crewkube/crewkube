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
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/test/fakes3"
)

const reportOutput = `{"type":"object","properties":{"report":{"type":"object","format":"crewkube-artifact"}},"required":["report"]}`

// artifactEnv is a gate with an artifact store on the fake S3 server and a runner that runs write for
// each execution, with the gate's internal URL and the execution token.
func artifactEnv(t *testing.T, o options, write func(internal, token string) json.RawMessage) (*env, *fakes3.Server) {
	t.Helper()
	s3 := fakes3.New("agents", map[string]string{"AK": "shop/"})
	srv := httptest.NewServer(s3)
	t.Cleanup(srv.Close)
	store, err := newS3Artifacts(srv.URL+"/agents", "AK", "secret")
	if err != nil {
		t.Fatal(err)
	}
	var internal string
	o.artifacts, o.askOutput = store, reportOutput
	o.runnerURL = fakeRunner(t, goodDescriptor, func(w http.ResponseWriter, r *http.Request) {
		var req protocol.ExecuteRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		protocol.WriteJSON(w, http.StatusOK, map[string]json.RawMessage{"output": write(internal, req.ExecutionToken)})
	})
	e := newEnv(t, o)
	in := httptest.NewServer(e.gate.Internal())
	t.Cleanup(in.Close)
	internal = in.URL
	return e, s3
}

func send(t *testing.T, method, target, token, contentType, body string) (int, string, http.Header) {
	t.Helper()
	req, _ := http.NewRequest(method, target, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultTransport.RoundTrip(req) // no redirects followed
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func putReport(t *testing.T, internal, token, content string) Artifact {
	t.Helper()
	status, body, _ := send(t, http.MethodPut, internal+"/internal/artifacts/report.txt", token, "text/plain", content)
	var ref Artifact
	if status != http.StatusCreated || json.Unmarshal([]byte(body), &ref) != nil {
		t.Errorf("put: %d %s", status, body)
	}
	return ref
}

func TestArtifacts(t *testing.T) {
	var written Artifact
	e, s3 := artifactEnv(t, options{}, func(internal, token string) json.RawMessage {
		written = putReport(t, internal, token, "the report")
		// The run reads what it wrote, and nothing of another run.
		if status, body, _ := send(t, http.MethodGet, internal+"/internal/artifacts?uri="+url.QueryEscape(written.URI), token, "", ""); status != 200 || body != "the report" {
			t.Errorf("read back: %d %q", status, body)
		}
		other := strings.Replace(written.URI, "/report.txt", "x/report.txt", 1)
		if status, _, _ := send(t, http.MethodGet, internal+"/internal/artifacts?uri="+url.QueryEscape(other), token, "", ""); status != http.StatusNotFound {
			t.Errorf("another run's artifact: %d", status)
		}
		out, _ := json.Marshal(map[string]Artifact{"report": written})
		return out
	})
	tok := token(t, e.key, nil)
	status, body, header := send(t, http.MethodPost, e.public.URL+"/v1/interfaces/ask/v1", tok, "application/json", `{"prompt":"report"}`)
	if status != 200 || !strings.Contains(body, `"digest":"sha256:`) || written.Size != 10 || written.MediaType != "text/plain" ||
		!strings.HasPrefix(written.URI, "s3://agents/shop/support/") {
		t.Fatalf("call: %d %s %+v", status, body, written)
	}
	download := e.public.URL + "/v1/runs/" + header.Get("Crewkube-Run-Id") + "/artifacts/report.txt"
	if status, got, h := send(t, http.MethodGet, download, tok, "", ""); status != 200 || got != "the report" ||
		h.Get("Digest") != written.Digest || h.Get("Content-Type") != "text/plain" {
		t.Errorf("download: %d %q %v", status, got, h)
	}
	stranger := token(t, e.key, func(c *jwt.Claims) { c.Subject = "system:serviceaccount:shop:stranger" })
	if status, _, _ := send(t, http.MethodGet, download, stranger, "", ""); status != http.StatusNotFound {
		t.Errorf("another caller's download: %d", status)
	}

	// A caller passes its reference on unchanged; a changed one, or another caller's, is refused.
	in := func(a Artifact) []byte { b, _ := json.Marshal(map[string]any{"doc": a}); return b }
	if _, c, d := e.gate.checkInputArtifacts(t.Context(), &run{caller: caller}, in(written)); c != "" {
		t.Errorf("the caller's own reference: %s %s", c, d)
	}
	changed := written
	changed.Size++
	if _, c, _ := e.gate.checkInputArtifacts(t.Context(), &run{caller: caller}, in(changed)); c != protocol.InvalidInput {
		t.Errorf("a changed reference: %q", c)
	}
	if _, c, _ := e.gate.checkInputArtifacts(t.Context(), &run{caller: "system:serviceaccount:shop:stranger"}, in(written)); c != protocol.InvalidInput {
		t.Errorf("another caller's reference: %q", c)
	}

	s3.Age(strings.TrimPrefix(written.URI, "s3://agents/"), 8*24*time.Hour)
	if status, _, _ := send(t, http.MethodGet, download, tok, "", ""); status != http.StatusNotFound {
		t.Errorf("an expired artifact: %d", status)
	}
}

func TestArtifactOutputMustBeWritten(t *testing.T) {
	e, _ := artifactEnv(t, options{}, func(internal, token string) json.RawMessage {
		ref := putReport(t, internal, token, "the report")
		ref.Digest = "sha256:" + strings.Repeat("0", 64) // a reference that does not match what was written
		out, _ := json.Marshal(map[string]Artifact{"report": ref})
		return out
	})
	status, body, _ := send(t, http.MethodPost, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), "application/json", `{"prompt":"x"}`)
	if status != http.StatusBadGateway || !strings.Contains(body, protocol.InvalidOutput) {
		t.Errorf("a forged reference: %d %s", status, body)
	}
}

func TestArtifactLimitsAndPresign(t *testing.T) {
	e, _ := artifactEnv(t, options{maxArtifact: 8, presign: true}, func(internal, token string) json.RawMessage {
		if status, _, _ := send(t, http.MethodPut, internal+"/internal/artifacts/report.txt", token, "text/plain", "more than eight"); status != http.StatusRequestEntityTooLarge {
			t.Errorf("over the limit: %d", status)
		}
		if status, _, _ := send(t, http.MethodPut, internal+"/internal/artifacts/a%2Fb", token, "text/plain", "x"); status != http.StatusBadRequest {
			t.Errorf("a name with a slash: %d", status)
		}
		for _, name := range []string{"Report.txt", "a%20b", strings.Repeat("a", 129)} {
			if status, _, _ := send(t, http.MethodPut, internal+"/internal/artifacts/"+name, token, "text/plain", "x"); status != http.StatusBadRequest && status != http.StatusNotFound {
				t.Errorf("the name %q: %d", name, status)
			}
		}
		ref := putReport(t, internal, token, "small")
		if status, body, _ := send(t, http.MethodPut, internal+"/internal/artifacts/report.txt", token, "text/plain", "again"); status != http.StatusConflict ||
			!strings.Contains(body, ArtifactExists) {
			t.Errorf("a second write of a name: %d %s", status, body)
		}
		out, _ := json.Marshal(map[string]Artifact{"report": ref})
		return out
	})
	tok := token(t, e.key, nil)
	status, _, header := send(t, http.MethodPost, e.public.URL+"/v1/interfaces/ask/v1", tok, "application/json", `{"prompt":"x"}`)
	if status != 200 {
		t.Fatalf("call: %d", status)
	}
	status, _, h := send(t, http.MethodGet, e.public.URL+"/v1/runs/"+header.Get("Crewkube-Run-Id")+"/artifacts/report.txt", tok, "", "")
	loc := h.Get("Location")
	if status != http.StatusTemporaryRedirect || !strings.Contains(loc, "X-Amz-Signature=") {
		t.Fatalf("presigned: %d %q", status, loc)
	}
	if status, body, _ := send(t, http.MethodGet, loc, "", "", ""); status != 200 || body != "small" {
		t.Errorf("the presigned URL: %d %q", status, body)
	}
}

func TestArtifactRefs(t *testing.T) {
	ref := Artifact{URI: "s3://b/k", MediaType: "text/plain", Size: 1, Digest: "sha256:x"}
	b, _ := json.Marshal(map[string]any{"a": []any{ref, map[string]any{"uri": "s3://b/k"}}, "n": 1})
	if got := artifactRefs(b); len(got) != 1 || got[0] != ref {
		t.Errorf("refs: %+v", got)
	}
}
