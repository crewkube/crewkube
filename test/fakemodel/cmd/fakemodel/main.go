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

// Command fakemodel serves the fake model in a cluster for end-to-end tests.
// Every call gets the same text answer; a request for structured output gets a minimal
// instance of its schema, so any typed or decision interface can be called; offered tools are
// called once and their result is appended to the answer. With -issuer it is also an OIDC issuer
// of that name for user tokens (test/fakeissuer).
package main

import (
	"flag"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/crewkube/crewkube/test/fakeissuer"
	"github.com/crewkube/crewkube/test/fakemodel"
)

func main() {
	listen := flag.String("listen", ":8080", "address to listen on")
	text := flag.String("text", "Hello from the fake model", "the answer to every call")
	delay := flag.Duration("delay", 0, "how long every answer takes, for tests of long calls")
	callAll := flag.Bool("call-all-tools", false, "call every offered tool in turn instead of only the first")
	describe := flag.Bool("describe-tools", false, "append the offered tools' descriptions to answers after a tool call")
	logprob := flag.Float64("token-logprob", 0,
		"the log probability of every answer token, when a request asks for logprobs")
	echo := flag.Bool("echo-user-messages", false, "append the request's user messages to every answer")
	argsFromUser := flag.Bool("args-from-user", false,
		"fill every string argument of a tool call with the last user message")
	onlyTools := flag.String("only-tools", "", "call only the offered tools whose name contains this")
	choose := flag.String("choose", "", "answer this value for a schema enum that has it, such as a decision option")
	issuer := flag.String("issuer", "", "also serve an OIDC issuer of this URL: discovery, keys, GET /token?sub=&aud=")
	flag.Parse()

	handler := fakemodel.New(fakemodel.Reply{Text: *text, FromSchema: true, CallTools: true, Delay: *delay,
		DescribeTools: *describe, CallAllTools: *callAll, TokenLogprob: *logprob, EchoUserMessages: *echo, Choose: *choose,
		OnlyTools: *onlyTools, ArgsFromUser: *argsFromUser})
	// A key, like a hosted provider's, so tests can tell that only the model gateway holds it.
	handler.APIKey = os.Getenv("FAKEMODEL_API_KEY")
	var h http.Handler = handler
	if *issuer != "" {
		is, err := fakeissuer.New(*issuer)
		if err != nil {
			log.Fatal(err)
		}
		mux := http.NewServeMux()
		mux.Handle("/", handler)
		for _, path := range []string{"GET /.well-known/openid-configuration", "GET /keys", "GET /token"} {
			mux.Handle(path, is.Handler())
		}
		h = mux
	}
	s := &http.Server{Addr: *listen, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(s.ListenAndServe())
}
