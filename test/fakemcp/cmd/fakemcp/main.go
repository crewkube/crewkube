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

// Command fakemcp serves the fake MCP server in a cluster for end-to-end tests, at /mcp and any other path;
// with -a2a-skills it serves the fake A2A agent instead (test/fakea2a).
package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/crewkube/crewkube/test/fakea2a"
	"github.com/crewkube/crewkube/test/fakemcp"
)

func main() {
	listen := flag.String("listen", ":8080", "address to listen on")
	tools := flag.String("tools", `[{"name":"lookupOrder","description":"Look up an order.",`+
		`"inputSchema":{"type":"object","properties":{"orderId":{"type":"string"}},"required":["orderId"]}}]`,
		"the tools to list, as a JSON array of {name, description, inputSchema}")
	stateless := flag.Bool("stateless", true, "serve without sessions")
	credential := flag.String("credential-header", "", "a credential header to record")
	tlsCert := flag.String("tls-cert", "", "serve HTTPS with this certificate (PEM), as a server outside the cluster")
	tlsKey := flag.String("tls-key", "", "the certificate's key (PEM)")
	a2aSkills := flag.String("a2a-skills", "", "serve an A2A agent with these comma-separated skills instead")
	a2aHang := flag.Bool("a2a-hang", false, "the A2A agent never ends a task until it is cancelled")
	flag.Parse()

	var list []fakemcp.Tool
	if err := json.Unmarshal([]byte(*tools), &list); err != nil {
		log.Fatalf("-tools: %v", err)
	}
	s := fakemcp.New(list, *stateless)
	s.CredentialHeader = *credential
	var handler http.Handler = s
	if *a2aSkills != "" {
		handler = fakea2a.New(strings.Split(*a2aSkills, ","), *a2aHang, *credential)
	}
	srv := &http.Server{Addr: *listen, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	if *tlsCert != "" {
		log.Fatal(srv.ListenAndServeTLS(*tlsCert, *tlsKey))
	}
	log.Fatal(srv.ListenAndServe())
}
