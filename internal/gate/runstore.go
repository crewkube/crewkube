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
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// RunLabelPhase mirrors an AgentRun's phase in a label, so replicas find queued runs with a
// metadata-only list instead of reading every payload.
const RunLabelPhase = "crewkube.com/phase"

// RunAnnotationPod names the Pod that claimed a run; the operator marks the run Interrupted when it is gone.
const RunAnnotationPod = "crewkube.com/pod"

// Errors of a RunStore.
var (
	errRunNotFound = errors.New("run not found")
	errRunConflict = errors.New("run changed meanwhile")
)

// RunMeta is what a metadata-only list tells about a run.
type RunMeta struct {
	Name, ResourceVersion string
	Created               int64 // Unix nanoseconds, for the oldest-first queue
	Labels                map[string]string
}

// RunStore keeps an agent's async runs (0001 §6.2), shared by all its replicas.
type RunStore interface {
	Create(ctx context.Context, run *crewkubev1alpha1.AgentRun) error
	Get(ctx context.Context, name string) (*crewkubev1alpha1.AgentRun, error)
	// List lists the metadata of the namespace's runs that match the label selector.
	List(ctx context.Context, selector string) ([]RunMeta, error)
	// SetPhase sets the phase label, with labels and annotations; with a resource version it applies
	// only if the run has not changed since, else errRunConflict: that is how a replica claims a run.
	SetPhase(ctx context.Context, name, resourceVersion string, phase crewkubev1alpha1.RunPhase, annotations map[string]string) error
	// PatchStatus merges status into the run's status.
	PatchStatus(ctx context.Context, name string, status map[string]any) error
	// RequestCancel asks the replica that runs it to stop.
	RequestCancel(ctx context.Context, name string) error
	// Watch calls changed with every version of the run after resourceVersion until changed answers
	// true (done), the run is deleted (done), or the watch ends, as watches do after a while.
	Watch(ctx context.Context, name, resourceVersion string, changed func(*crewkubev1alpha1.AgentRun) bool) (bool, error)
}

// CheckpointStore is a RunStore that also keeps a runner's checkpoints (0002 §3.6): the PostgreSQL one.
type CheckpointStore interface {
	SaveCheckpoint(ctx context.Context, name string, checkpoint json.RawMessage) error
	Checkpoint(ctx context.Context, name string) (json.RawMessage, error)
}

// kubeRunStore keeps runs as AgentRun objects through the API server, as the gate.
type kubeRunStore struct {
	client *http.Client
	base   string // .../namespaces/<ns>/agentruns
}

// NewKubernetesRunStore returns the default run store: AgentRun objects in the agent's namespace.
func NewKubernetesRunStore(apiURL, caFile, tokenFile, namespace string) (RunStore, error) {
	client, err := apiClient(caFile, tokenFile)
	if err != nil {
		return nil, err
	}
	return &kubeRunStore{client: client, base: apiURL + "/apis/crewkube.com/v1alpha1/namespaces/" + namespace + "/agentruns"}, nil
}

func (s *kubeRunStore) do(ctx context.Context, method, path, contentType string, body any, accept string, out any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, r)
	if err != nil {
		return err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return errRunNotFound
	case resp.StatusCode == http.StatusConflict:
		return errRunConflict
	case resp.StatusCode >= 300:
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("run store: %s %s", resp.Status, b)
	case out != nil:
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

const mergePatch = "application/merge-patch+json"

func (s *kubeRunStore) Create(ctx context.Context, run *crewkubev1alpha1.AgentRun) error {
	run.APIVersion, run.Kind = crewkubev1alpha1.GroupVersion.String(), "AgentRun"
	return s.do(ctx, http.MethodPost, "", "application/json", run, "", nil)
}

func (s *kubeRunStore) Get(ctx context.Context, name string) (*crewkubev1alpha1.AgentRun, error) {
	var run crewkubev1alpha1.AgentRun
	if err := s.do(ctx, http.MethodGet, "/"+url.PathEscape(name), "", nil, "", &run); err != nil {
		return nil, err
	}
	return &run, nil
}

func (s *kubeRunStore) List(ctx context.Context, selector string) ([]RunMeta, error) {
	var list struct {
		Items []struct {
			Metadata struct {
				Name              string            `json:"name"`
				ResourceVersion   string            `json:"resourceVersion"`
				CreationTimestamp metaTime          `json:"creationTimestamp"`
				Labels            map[string]string `json:"labels"`
			} `json:"metadata"`
		} `json:"items"`
	}
	err := s.do(ctx, http.MethodGet, "?labelSelector="+url.QueryEscape(selector), "", nil,
		"application/json;as=PartialObjectMetadataList;v=v1;g=meta.k8s.io", &list)
	if err != nil {
		return nil, err
	}
	out := make([]RunMeta, 0, len(list.Items))
	for _, i := range list.Items {
		m := i.Metadata
		out = append(out, RunMeta{Name: m.Name, ResourceVersion: m.ResourceVersion, Created: int64(m.CreationTimestamp), Labels: m.Labels})
	}
	return out, nil
}

func (s *kubeRunStore) SetPhase(ctx context.Context, name, resourceVersion string, phase crewkubev1alpha1.RunPhase,
	annotations map[string]string) error {
	meta := map[string]any{keyLabels: map[string]string{RunLabelPhase: string(phase)}}
	if resourceVersion != "" {
		meta["resourceVersion"] = resourceVersion // a precondition: the patch fails with 409 if the run changed
	}
	if len(annotations) > 0 {
		meta["annotations"] = annotations
	}
	return s.do(ctx, http.MethodPatch, "/"+url.PathEscape(name), mergePatch, map[string]any{keyMetadata: meta}, "", nil)
}

func (s *kubeRunStore) PatchStatus(ctx context.Context, name string, status map[string]any) error {
	return s.do(ctx, http.MethodPatch, "/"+url.PathEscape(name)+"/status", mergePatch, map[string]any{"status": status}, "", nil)
}

func (s *kubeRunStore) RequestCancel(ctx context.Context, name string) error {
	return s.do(ctx, http.MethodPatch, "/"+url.PathEscape(name), mergePatch,
		map[string]any{keySpec: map[string]bool{"cancelRequested": true}}, "", nil)
}

func (s *kubeRunStore) Watch(ctx context.Context, name, resourceVersion string,
	changed func(*crewkubev1alpha1.AgentRun) bool) (bool, error) {
	q := url.Values{"watch": {"1"}, "fieldSelector": {"metadata.name=" + name}, "resourceVersion": {resourceVersion},
		"timeoutSeconds": {"300"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base+"?"+q.Encode(), nil)
	if err != nil {
		return false, err
	}
	// The store's client times out after 10 s; a watch lasts until timeoutSeconds or ctx.
	resp, err := (&http.Client{Transport: s.client.Transport}).Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("run store: watch %s", resp.Status)
	}
	events := json.NewDecoder(resp.Body)
	for {
		var e struct {
			Type   string                    `json:"type"`
			Object crewkubev1alpha1.AgentRun `json:"object"`
		}
		switch err := events.Decode(&e); {
		case errors.Is(err, io.EOF):
			return false, nil
		case err != nil:
			return false, err
		}
		switch e.Type {
		case "DELETED":
			return true, nil
		case "ERROR": // such as 410 Gone: the version is too old; start again from a fresh read
			return false, errors.New("run store: the watch ended with an error")
		case "ADDED", "MODIFIED":
			if changed(&e.Object) {
				return true, nil
			}
		}
	}
}

// metaTime reads a Kubernetes timestamp as Unix nanoseconds.
type metaTime int64

func (t *metaTime) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	parsed, err := time.Parse(time.RFC3339, s)
	*t = metaTime(parsed.UnixNano())
	return err
}
