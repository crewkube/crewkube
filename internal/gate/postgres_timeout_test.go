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
	"net"
	"testing"
	"time"
)

// A store that takes connections and never answers fails the call within the connect timeout, as one
// that is down does, instead of holding it for the OS's TCP timeout.
func TestPostgresConnectTimeout(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			defer func() { _ = c.Close() }() // held open, silent
		}
	}()
	started := time.Now()
	_, err = openPostgres(context.Background(), &StoreConfig{URL: "postgresql://" + l.Addr().String() + "/crewkube?sslmode=disable",
		Username: "crewkube_demo"}, "demo")
	if err == nil {
		t.Fatal("a silent server must fail the connection")
	}
	if took := time.Since(started); took > storeConnectTimeout+5*time.Second {
		t.Errorf("connecting took %s", took)
	}
}
