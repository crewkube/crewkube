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

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
)

const commandUser = "user"

var (
	stateStores = crewkubev1alpha1.GroupVersion.WithResource("statestores")
	agentRuns   = crewkubev1alpha1.GroupVersion.WithResource("agentruns")
)

// credentialsDir is where the erase Job mounts each StateStore's password, as a file named after the store.
const credentialsDir = "/var/run/secrets/crewkube/"

// userData erases or exports one user's sessions, run payloads, and memory records in the namespace
// (0001 §14.3 D8): stores reach only a Job with the gate image in -erase mode; AgentRun objects the
// plugin handles itself, with the user's own permissions.
func userData(ctx context.Context, o *options, stdout io.Writer) error {
	cfg, clients, err := connect(o)
	if err != nil {
		return err
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return err
	}
	f := &gate.EraseFile{Namespace: o.namespace, User: o.username, Issuer: o.issuer,
		Export: o.command == commandUser+" export"}
	secrets, err := storesFor(ctx, dyn, f)
	if err != nil {
		return err
	}
	counts := gate.EraseCounts{}
	export := &gate.Export{User: f.User, Issuer: f.Issuer, Sessions: []gate.ExportedSession{},
		Runs: []crewkubev1alpha1.AgentRun{}, MemoryRecords: []gate.ExportedMemoryRecord{}}
	if len(secrets) > 0 {
		image, err := gateImage(ctx, clients, o)
		if err != nil {
			return err
		}
		c, e, err := eraseJob(ctx, cfg, clients, f, image, secrets)
		if err != nil {
			return err
		}
		counts = c
		if e != nil {
			export = e
		}
	}
	if f.Runs == nil { // the namespace keeps runs as AgentRun objects
		if err := userRuns(ctx, dyn, f, &counts, export); err != nil {
			return err
		}
	}
	if f.Export {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(export)
	}
	_, err = fmt.Fprintf(stdout, "erased in namespace %s: %d sessions, %d runs, %d memory records\n",
		o.namespace, counts.Sessions, counts.Runs, counts.MemoryRecords)
	if err == nil && counts.RunsInProgress > 0 {
		_, err = fmt.Fprintf(stdout, "%d runs are still in progress and were kept: erase again when they ended\n",
			counts.RunsInProgress)
	}
	return err
}

// storesFor points f at the namespace's ready StateStores by purpose and answers the Secret each
// store's password comes from, by store name.
func storesFor(ctx context.Context, dyn dynamic.Interface, f *gate.EraseFile) (
	map[string]corev1.SecretKeySelector, error) {
	list, err := dyn.Resource(stateStores).Namespace(f.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("the StateStores of namespace %s: %w", f.Namespace, err)
	}
	secrets := map[string]corev1.SecretKeySelector{}
	for _, u := range list.Items {
		var s crewkubev1alpha1.StateStore
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &s); err != nil {
			return nil, err
		}
		claimed := slices.ContainsFunc([]crewkubev1alpha1.StatePurpose{crewkubev1alpha1.PurposeSessions,
			crewkubev1alpha1.PurposeRuns, crewkubev1alpha1.PurposeMemory}, func(p crewkubev1alpha1.StatePurpose) bool {
			return slices.Contains(s.Spec.Serves, p)
		})
		if !claimed {
			continue
		}
		// A store that is not ready is not skipped silently: data may be in it.
		if !meta.IsStatusConditionTrue(s.Status.Conditions, "Ready") {
			return nil, fmt.Errorf("StateStore %s is not ready; erase or export once it is", s.Name)
		}
		store := &gate.StoreConfig{URL: s.Spec.URL, Username: s.Spec.Username, PasswordFile: credentialsDir + s.Name}
		for _, p := range s.Status.Serves {
			switch p {
			case crewkubev1alpha1.PurposeSessions:
				f.Sessions = store
			case crewkubev1alpha1.PurposeRuns:
				f.Runs = store
			case crewkubev1alpha1.PurposeMemory:
				f.Memory = store
			default:
				continue
			}
			ref := s.Spec.CredentialRef
			secrets[s.Name] = corev1.SecretKeySelector{Name: ref.Name, Key: ref.Key}
		}
	}
	return secrets, nil
}

// gateImage is --image, else the gate image the namespace's agents run: the version that wrote their data.
func gateImage(ctx context.Context, clients *kubernetes.Clientset, o *options) (string, error) {
	if o.image != "" {
		return o.image, nil
	}
	list, err := clients.AppsV1().Deployments(o.namespace).List(ctx,
		metav1.ListOptions{LabelSelector: "crewkube.com/agent"})
	if err != nil {
		return "", err
	}
	for _, d := range list.Items {
		for _, c := range d.Spec.Template.Spec.Containers {
			if c.Name == "crewkube-gate" {
				return c.Image, nil
			}
		}
	}
	return "", fmt.Errorf("no agent in namespace %s runs a gate: give the gate image with --image", o.namespace)
}

// eraseJob runs the gate's -erase mode in a Job and answers its counts and, for an export, the data,
// which the Job serves on its loopback address only, reached through a port-forward, never written to a log.
func eraseJob(ctx context.Context, cfg *rest.Config, clients *kubernetes.Clientset, f *gate.EraseFile, image string,
	secrets map[string]corev1.SecretKeySelector) (gate.EraseCounts, *gate.Export, error) {
	var counts gate.EraseCounts
	raw, err := json.Marshal(f)
	if err != nil {
		return counts, nil, err
	}
	var sources []corev1.VolumeProjection
	for _, name := range slices.Sorted(maps.Keys(secrets)) {
		ref := secrets[name]
		sources = append(sources, corev1.VolumeProjection{Secret: &corev1.SecretProjection{
			LocalObjectReference: ref.LocalObjectReference, Items: []corev1.KeyToPath{{Key: ref.Key, Path: name}}}})
	}
	job := &batchv1.Job{
		GenerateName: "crewkube-user-", Namespace: f.Namespace,
		Labels: map[string]string{"app.kubernetes.io/name": "crewkube-user",
			"app.kubernetes.io/managed-by": "kubectl-crewkube"},
		Spec: batchv1.JobSpec{
			BackoffLimit:            new(int32(0)),
			ActiveDeadlineSeconds:   new(int64(600)),
			TTLSecondsAfterFinished: new(int32(600)),
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app.kubernetes.io/name": "crewkube-user"}},
				Spec: corev1.PodSpec{
					RestartPolicy:                corev1.RestartPolicyNever,
					AutomountServiceAccountToken: new(false),
					SecurityContext: &corev1.PodSecurityContext{RunAsNonRoot: new(true),
						SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}},
					Containers: []corev1.Container{{
						Name: "erase", Image: image, Args: []string{"-erase", string(raw)},
						SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: new(false),
							ReadOnlyRootFilesystem: new(true), Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}},
						VolumeMounts: []corev1.VolumeMount{{Name: "credentials", MountPath: credentialsDir, ReadOnly: true}},
					}},
					Volumes: []corev1.Volume{{Name: "credentials",
						Projected: &corev1.ProjectedVolumeSource{Sources: sources}}},
				},
			},
		},
	}
	jobs := clients.BatchV1().Jobs(f.Namespace)
	job, err = jobs.Create(ctx, job, metav1.CreateOptions{})
	if err != nil {
		return counts, nil, fmt.Errorf("the erase Job: %w", err)
	}
	// The Job and its Pod go when the command ends: the arguments name the user.
	defer func() {
		_ = jobs.Delete(context.WithoutCancel(ctx), job.Name,
			metav1.DeleteOptions{PropagationPolicy: new(metav1.DeletePropagationBackground)})
	}()
	var export *gate.Export
	for {
		pods, err := clients.CoreV1().Pods(f.Namespace).List(ctx,
			metav1.ListOptions{LabelSelector: "batch.kubernetes.io/job-name=" + job.Name})
		if err != nil {
			return counts, nil, err
		}
		for _, p := range pods.Items {
			// Until its server listens, the fetch fails: try again with the next poll.
			if f.Export && export == nil && p.Status.Phase == corev1.PodRunning {
				export, _ = fetchExport(ctx, cfg, clients, f.Namespace, p.Name)
			}
			if done, err := jobResult(&p, &counts); done {
				return counts, export, err
			}
		}
		select {
		case <-ctx.Done():
			return counts, nil, fmt.Errorf("the erase Job %s has not finished: %w", job.Name, ctx.Err())
		case <-time.After(2 * time.Second):
		}
	}
}

// jobResult reads the counts, or the failure, from the ended Pod's termination message.
func jobResult(p *corev1.Pod, counts *gate.EraseCounts) (bool, error) {
	if p.Status.Phase != corev1.PodSucceeded && p.Status.Phase != corev1.PodFailed {
		return false, nil
	}
	msg := ""
	for _, c := range p.Status.ContainerStatuses {
		if c.State.Terminated != nil {
			msg = c.State.Terminated.Message
		}
	}
	if p.Status.Phase == corev1.PodFailed {
		return true, fmt.Errorf("the erase Job failed: %s", msg)
	}
	return true, json.Unmarshal([]byte(msg), counts)
}

func fetchExport(ctx context.Context, cfg *rest.Config, clients *kubernetes.Clientset, namespace, pod string) (
	*gate.Export, error) {
	port, stop, err := forward(ctx, cfg, clients, namespace, pod)
	if err != nil {
		return nil, fmt.Errorf("port-forward to Pod %s: %w", pod, err)
	}
	defer stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/export", port), nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("the erase Job answered %s: %s", resp.Status, body)
	}
	var export gate.Export
	return &export, json.NewDecoder(resp.Body).Decode(&export)
}

// userRuns exports, or deletes once finished, the user's AgentRun objects.
func userRuns(ctx context.Context, dyn dynamic.Interface, f *gate.EraseFile, counts *gate.EraseCounts,
	export *gate.Export) error {
	res := dyn.Resource(agentRuns).Namespace(f.Namespace)
	list, err := res.List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("the AgentRuns of namespace %s: %w", f.Namespace, err)
	}
	for _, u := range list.Items {
		var run crewkubev1alpha1.AgentRun
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &run); err != nil {
			return err
		}
		if run.Spec.User != f.User || run.Spec.UserIssuer != f.Issuer {
			continue
		}
		if f.Export {
			export.Runs = append(export.Runs, run)
			continue
		}
		if !finished(run.Status.Phase) {
			counts.RunsInProgress++
			continue
		}
		if err := res.Delete(ctx, run.Name, metav1.DeleteOptions{}); err != nil {
			return err
		}
		counts.Runs++
	}
	return nil
}

func finished(p crewkubev1alpha1.RunPhase) bool {
	return slices.Contains([]crewkubev1alpha1.RunPhase{crewkubev1alpha1.RunSucceeded, crewkubev1alpha1.RunFailed,
		crewkubev1alpha1.RunCancelled, crewkubev1alpha1.RunInterrupted}, p)
}
