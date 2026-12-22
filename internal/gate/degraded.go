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
	"context"
	"maps"
	"sync"
	"time"
)

// Reporter publishes the state of one dependency, such as model/<provider>, for the Agent's
// Degraded condition (0001 §8): failing with a detail, or recovered, as observed at at. Reports may
// arrive out of order, so the observation time, not the arrival, orders them.
type Reporter interface {
	Report(ctx context.Context, dependency string, failing bool, detail string, at time.Time)
}

// reportEvery is how often a dependency that still fails is reported again (0001 §8).
const reportEvery = time.Minute

// Dependencies tracks whether each dependency of the gate fails. A change of state is reported at
// once; Run repeats the report of every failing dependency each minute, so the operator can tell a
// lasting failure from an old one.
type Dependencies struct {
	reporter Reporter
	every    time.Duration

	mu      sync.Mutex
	failing map[string]string // dependency -> detail of its last failure
}

// NewDependencies returns a tracker that reports through r.
func NewDependencies(r Reporter) *Dependencies {
	return &Dependencies{reporter: r, every: reportEvery, failing: map[string]string{}}
}

// Observe records one call's outcome: detail is empty for a success. A nil tracker ignores it.
func (d *Dependencies) Observe(dependency, detail string) {
	if d == nil {
		return
	}
	d.mu.Lock()
	_, was := d.failing[dependency]
	failing := detail != ""
	if failing {
		d.failing[dependency] = detail
	} else {
		delete(d.failing, dependency)
	}
	d.mu.Unlock()
	if was != failing {
		// Not on the call's context: the report must outlive the call that observed the change.
		go d.reporter.Report(context.Background(), dependency, failing, detail, time.Now())
	}
}

// Run reports every failing dependency again each minute until ctx ends.
func (d *Dependencies) Run(ctx context.Context) {
	t := time.NewTicker(d.every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.mu.Lock()
			failing := maps.Clone(d.failing)
			d.mu.Unlock()
			for dep, detail := range failing {
				d.reporter.Report(ctx, dep, true, detail, time.Now())
			}
		}
	}
}
