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
	"net/http/httptest"
	"testing"

	"github.com/crewkube/crewkube/internal/runner"
)

// Nano is the reference implementation of the runtime contract.
func TestNano(t *testing.T) {
	Run(t, func(t *testing.T, modelsURL string) string {
		srv := httptest.NewServer(runner.New(runner.Config{ModelsURL: modelsURL, Model: "m"}).Handler())
		t.Cleanup(srv.Close)
		return srv.URL
	})
}
