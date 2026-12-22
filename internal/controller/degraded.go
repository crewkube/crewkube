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

package controller

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	eventsv1 "k8s.io/api/events/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
)

const condDegraded = "Degraded"

// degradedWindow is how long a gate's failure report counts (0001 §8, decision #26).
const degradedWindow = 5 * time.Minute

// failingDependencies reads the dependency reports of the current revision's gates and returns the
// dependencies that a Pod reported failing within degradedWindow and has not reported recovered since,
// as "<dependency> (<pod>): <note>", and when the oldest of those reports expires (0 for none).
func (r *AgentReconciler) failingDependencies(ctx context.Context, a *crewkubev1alpha1.Agent, digest string,
	now time.Time) ([]string, time.Duration, error) {
	var events eventsv1.EventList
	if err := r.List(ctx, &events, client.InNamespace(a.Namespace),
		client.MatchingLabels{gate.EventLabelAgent: a.Name, gate.EventLabelDigest: digest}); err != nil {
		return nil, 0, err
	}
	type key struct{ pod, dependency string }
	latest := map[key]*eventsv1.Event{}
	for i := range events.Items {
		ev := &events.Items[i]
		k := key{ev.ReportingInstance, ev.Annotations[gate.EventAnnotationDep]}
		if prev, ok := latest[k]; !ok || eventTime(ev).After(eventTime(prev)) {
			latest[k] = ev
		}
	}
	var failing []string
	var recheck time.Duration
	for k, ev := range latest {
		left := eventTime(ev).Add(degradedWindow).Sub(now)
		if ev.Reason != gate.ReasonDepFailing || left <= 0 {
			continue
		}
		failing = append(failing, fmt.Sprintf("%s (%s): %s", k.dependency, k.pod, strings.TrimPrefix(ev.Note, k.dependency+" ")))
		if recheck == 0 || left < recheck {
			recheck = left
		}
	}
	slices.Sort(failing)
	return failing, recheck, nil
}

func eventTime(ev *eventsv1.Event) time.Time {
	if !ev.EventTime.IsZero() {
		return ev.EventTime.Time
	}
	return ev.CreationTimestamp.Time
}

// agentOfEvent maps a gate's dependency report to its Agent.
func agentOfEvent(_ context.Context, o client.Object) []reconcile.Request {
	name := o.GetLabels()[gate.EventLabelAgent]
	if name == "" {
		return nil
	}
	return []reconcile.Request{{Namespace: o.GetNamespace(), Name: name}}
}
