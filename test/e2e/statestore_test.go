//go:build e2e
// +build e2e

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

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

// stateStore is a StateStore serving sessions from the test Redis as user.
func stateStore(name, user, secret string) string {
	return `apiVersion: crewkube.com/v1beta1
kind: StateStore
metadata:
  name: ` + name + `
  namespace: crewkube-demo
spec:
  type: redis
  url: redis://redis.crewkube-demo.svc:6379
  username: ` + user + `
  credentialRef:
    name: ` + secret + `
    key: password
  serves: [sessions]
`
}

func applyStdin(yaml string) {
	cmd := exec.Command("kubectl", "apply", "-f", "-")
	cmd.Stdin = strings.NewReader(yaml)
	_, err := utils.Run(cmd)
	Expect(err).NotTo(HaveOccurred())
}

var sessionIDHeader = regexp.MustCompile(`(?im)^Crewkube-Session-Id: *([0-9a-f]+)`)

// turn sends one session turn and answers its status, its session ID, and the response with its headers.
func turn(name, path, user, session, prompt string) (string, string, string) {
	args := []string{"-D", "-", "-H", "Content-Type: application/json", "-H", "Authorization: Bearer " + callerToken(),
		"-d", `{"prompt":"` + prompt + `"}`}
	if user != "" {
		args = append(args, "-H", "Crewkube-User: "+user)
	}
	if session != "" {
		args = append(args, "-H", "Crewkube-Session-Id: "+session)
	}
	status, out := curlAs(name, "", append(args, "http://chat"+path)...)
	id := ""
	if m := sessionIDHeader.FindStringSubmatch(out); m != nil {
		id = m[1]
	}
	return status, id, out
}

// redisCLI runs a command in the test Redis as the user.
func redisCLI(user, password string, args ...string) string {
	out, _ := utils.Run(exec.Command("kubectl", append([]string{"-n", agentNS, "exec", "deploy/redis", "--",
		"redis-cli", "--no-auth-warning", "--user", user, "--pass", password}, args...)...))
	return out
}

// Acceptance rows State store, State store on PostgreSQL, Async and Run events on PostgreSQL, Resume, Sessions, Session store missing, Group session, Session state,
// Streaming, Store partitioning, and Memory on Redis (0001 §13).
var _ = Describe("StateStore", Ordered, func() {
	BeforeAll(func() {
		deployAgent()
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/statestore.yaml"))
		Expect(err).NotTo(HaveOccurred())
		kubectl("rollout", "status", "deployment/redis", "--timeout=3m")
	})
	AfterAll(removeAgent)

	It("State store: a credential that reaches outside its prefix is not ready; a second store for sessions reports StoreConflict", func() {
		applyStdin(stateStore("wide", "wide", "redis-wide"))
		Eventually(reason("statestore", "wide", "Ready"), "1m", "2s").Should(Equal("False/StoreNotIsolated"))
		kubectl("delete", "statestore", "wide")

		applyStdin(stateStore("sessions", "crewkube-demo-sessions", "redis-sessions"))
		Eventually(reason("statestore", "sessions", "Ready"), "1m", "2s").Should(Equal("True/Ready"))
		time.Sleep(time.Second) // creation timestamps have a resolution of one second; a tie goes by name
		applyStdin(stateStore("second", "crewkube-demo-sessions", "redis-sessions"))
		Eventually(reason("statestore", "second", "Ready"), "1m", "2s").Should(Equal("False/StoreConflict"))
		Expect(message("statestore", "second", "Ready")).To(ContainSubstring("sessions is served by StateStore sessions"))
		Expect(reason("statestore", "sessions", "Ready")()).To(Equal("True/Ready"))
		Expect(kubectl("get", "statestore", "sessions", "-o", "jsonpath={.status.serves}")).To(Equal(`["sessions"]`))
	})

	It("Session store missing: a session-enabled Agent is not rolled out without a ready store", func() {
		kubectl("delete", "statestore", "second", "sessions")
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/sessions.yaml"))
		Expect(err).NotTo(HaveOccurred())
		Eventually(reason("agent", "chat", "ResolvedRefs"), "1m", "2s").Should(Equal("False/SessionStoreUnavailable"))
		Expect(kubectl("get", "deployment", "-l", "crewkube.com/agent=chat", "-o", "name")).To(BeEmpty())

		applyStdin(stateStore("sessions", "crewkube-demo-sessions", "redis-sessions"))
		kubectl("rollout", "status", "deployment/echo-model", "--timeout=3m")
		waitAgentReady("chat")
	})

	var session string
	It("Sessions: a turn sees the earlier turns; a busy or another user's session is refused", func() {
		status, id, out := turn("turn-1", "/v1/interfaces/chat/v1", "alice", "", "first-question")
		Expect(status).To(Equal("200"), out)
		Expect(id).To(HaveLen(32), out)
		Expect(out).To(MatchRegexp(`(?i)etag: "1"`))
		session = id

		status, _, out = turn("turn-2", "/v1/interfaces/chat/v1", "alice", session, "second-question")
		Expect(status).To(Equal("200"), out)
		Expect(out).To(ContainSubstring("first-question"))
		Expect(out).To(ContainSubstring("second-question"))
		Expect(out).To(MatchRegexp(`(?i)etag: "2"`))

		// A client that read turn 1 and missed turn 2 gets a conflict, not a turn on an old history.
		status, out = curlAs("turn-stale", "", "-D", "-", "-H", "Content-Type: application/json",
			"-H", "Authorization: Bearer "+callerToken(), "-H", "Crewkube-User: alice", "-H", "Crewkube-Session-Id: "+session,
			"-H", `If-Match: "1"`, "-d", `{"prompt":"stale"}`, "http://chat/v1/interfaces/chat/v1")
		Expect(status).To(Equal("412"), out)
		Expect(out).To(ContainSubstring("SessionConflict"))

		status, _, out = turn("turn-bob", "/v1/interfaces/chat/v1", "bob", session, "hijack")
		Expect(status).To(Equal("404"), out)
		Expect(out).To(ContainSubstring("SessionNotFound"))

		// A turn in progress holds the session's lock; here the test holds it.
		lock := "crewkube:crewkube-demo:session:chat:" + session + ":lock"
		Expect(redisCLI("wide", "wide-test-password", "SET", lock, "test", "PX", "60000")).To(ContainSubstring("OK"))
		status, _, out = turn("turn-busy", "/v1/interfaces/chat/v1", "alice", session, "concurrent")
		Expect(status).To(Equal("409"), out)
		Expect(out).To(ContainSubstring("SessionBusy"))
		redisCLI("wide", "wide-test-password", "DEL", lock)
	})

	It("Store partitioning: the namespace's store credential reaches no other namespace's sessions", func() {
		key := "crewkube:crewkube-demo:session:chat:" + session
		Expect(redisCLI("wide", "wide-test-password", "EXISTS", key)).To(ContainSubstring("1"))
		Expect(redisCLI("crewkube-demo-sessions", "sessions-test-password", "GET", key)).NotTo(ContainSubstring("NOPERM"))
		for _, other := range []string{"crewkube:other:session:chat:" + session, "crewkube:crewkube-demo-x:session:chat:1"} {
			Expect(redisCLI("crewkube-demo-sessions", "sessions-test-password", "GET", other)).To(ContainSubstring("NOPERM"))
		}
		Expect(redisCLI("crewkube-demo-sessions", "sessions-test-password", "KEYS", "*")).To(ContainSubstring("NOPERM"))
	})

	It("Group session: with owner caller, users of the same front end continue one session", func() {
		status, id, out := turn("group-1", "/v1/interfaces/group/v1", "alice", "", "alice-says")
		Expect(status).To(Equal("200"), out)
		status, _, out = turn("group-2", "/v1/interfaces/group/v1", "bob", id, "bob-says")
		Expect(status).To(Equal("200"), out)
		Expect(out).To(ContainSubstring("alice-says"))
	})

	It("Streaming: text deltas arrive before the validated output, and the streamed turn is appended", func() {
		status, out := curlAs("stream", "", "-N", "-D", "-", "-H", "Accept: text/event-stream", "-H", "Content-Type: application/json",
			"-H", "Authorization: Bearer "+callerToken(), "-H", "Crewkube-User: alice", "-H", "Crewkube-Session-Id: "+session,
			"-d", `{"prompt":"third-question"}`, "http://chat/v1/interfaces/chat/v1")
		Expect(status).To(Equal("200"), out)
		Expect(out).To(MatchRegexp(`(?i)content-type: text/event-stream`))
		delta, output := strings.Index(out, "event: delta\n"), strings.Index(out, "event: output\nid: 3\n")
		Expect(delta).To(BeNumerically(">=", 0), out)
		Expect(output).To(BeNumerically(">", delta), out)
		Expect(out[output:]).To(ContainSubstring("first-question"))
		Expect(out[output:]).To(ContainSubstring("third-question"))
	})

	It("Session state: the runner's state is validated, kept, and never returned to the caller", func() {
		status, id, out := turn("state-1", "/v1/interfaces/state/v1", "", "", "open")
		Expect(status).To(Equal("200"), out)
		Expect(out).NotTo(ContainSubstring("ticket"))
		stored := redisCLI("wide", "wide-test-password", "GET", "crewkube:crewkube-demo:session:chat:"+id)
		Expect(stored).To(ContainSubstring(`"state":{"ticket":`))
		status, _, out = turn("state-2", "/v1/interfaces/state/v1", "", id, "next")
		Expect(status).To(Equal("200"), out)
		Expect(out).To(MatchRegexp(`(?i)etag: "2"`))
	})

	It("Session limits: a session keeps only its last maxTurns turns for the model", func() {
		// maxTurns 2: the model sees the two kept turns and the current one, so the first is gone at turn 4.
		status, id, out := turn("short-1", "/v1/interfaces/short/v1", "", "", "oldest-turn")
		Expect(status).To(Equal("200"), out)
		for i, prompt := range []string{"second-turn", "middle-turn", "newest-turn"} {
			status, _, out = turn("short-"+strconv.Itoa(i+2), "/v1/interfaces/short/v1", "", id, prompt)
			Expect(status).To(Equal("200"), out)
		}
		Expect(out).To(ContainSubstring("middle-turn"))
		Expect(out).To(ContainSubstring("newest-turn"))
		Expect(out).NotTo(ContainSubstring("oldest-turn"))
	})

	It("Store outage: while Redis is down, session turns fail fast with SessionStoreUnavailable; then they recover by themselves", func() {
		agentPods := func() string {
			return kubectl("get", "pods", "-l", "crewkube.com/agent=chat", "--sort-by=.metadata.uid", "-o",
				`jsonpath={range .items[*]}{.metadata.uid} {.status.containerStatuses[*].restartCount}{"\n"}{end}`)
		}
		before := agentPods()
		kubectl("scale", "deployment/redis", "--replicas=0")
		DeferCleanup(func() {
			kubectl("scale", "deployment/redis", "--replicas=1")
			kubectl("rollout", "status", "deployment/redis", "--timeout=3m")
		})
		Eventually(func() string { return kubectl("get", "pods", "-l", "app=redis", "-o", "name") }, "2m", "2s").Should(BeEmpty())

		started := time.Now()
		status, _, out := turn("outage-1", "/v1/interfaces/chat/v1", "alice", "", "during-outage")
		Expect(status).To(Equal("503"), out)
		Expect(out).To(ContainSubstring("SessionStoreUnavailable"))
		Expect(time.Since(started)).To(BeNumerically("<", 30*time.Second), "a down store fails the call, it does not hang")

		By("bringing Redis back: no restart of the agent is needed")
		kubectl("scale", "deployment/redis", "--replicas=1")
		kubectl("rollout", "status", "deployment/redis", "--timeout=3m")
		Eventually(func() string {
			status, _, out := turn("outage-2", "/v1/interfaces/chat/v1", "alice", "", "after-outage")
			return status + " " + out
		}, "2m", "5s").Should(HavePrefix("200 "))
		Expect(agentPods()).To(Equal(before))
	})

	It("State store on PostgreSQL: an owner role is not isolated; sessions move to an isolated role's schema, which no other namespace's role reaches", func() {
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/postgres.yaml"))
		Expect(err).NotTo(HaveOccurred())
		kubectl("rollout", "status", "deployment/postgres", "--timeout=3m")
		// The Redis store is older and would keep sessions (StoreConflict): remove it first.
		kubectl("delete", "statestore", "sessions")
		applyStdin(postgresStore("pg-wide", "crewkube", "pg-owner", "sessions"))
		Eventually(reason("statestore", "pg-wide", "Ready"), "1m", "2s").Should(Equal("False/StoreNotIsolated"))
		kubectl("delete", "statestore", "pg-wide")

		generation := kubectl("get", "deployment", "chat", "-o", "jsonpath={.metadata.generation}")
		applyStdin(postgresStore("pg", "crewkube_demo", "pg-sessions", "sessions", "runs"))
		Eventually(reason("statestore", "pg", "Ready"), "1m", "2s").Should(Equal("True/Ready"))
		Expect(message("statestore", "pg", "Ready")).To(ContainSubstring("schema crewkube_crewkube_demo"))
		// The store is part of the gate's config: the agent rolls out to the new store.
		Eventually(func() string {
			return kubectl("get", "deployment", "chat", "-o", "jsonpath={.metadata.generation}")
		}, "1m", "2s").ShouldNot(Equal(generation))
		kubectl("rollout", "status", "deployment/chat", "--timeout=3m")
		// An old Pod answers from the old store until it has stopped: wait until none is terminating.
		Eventually(func() string {
			return kubectl("get", "pods", "-l", "crewkube.com/agent=chat", "-o", "jsonpath={.items[*].metadata.deletionTimestamp}")
		}, "1m", "2s").Should(BeEmpty())

		var status, id, out string
		Eventually(func() string {
			status, id, out = turn("pg-1", "/v1/interfaces/chat/v1", "alice", "", "pg-first")
			return status
		}, "1m", "3s").Should(Equal("200"), out)
		status, _, out = turn("pg-2", "/v1/interfaces/chat/v1", "alice", id, "pg-second")
		Expect(status).To(Equal("200"), out)
		Expect(out).To(ContainSubstring("pg-first"))
		Expect(out).To(MatchRegexp(`(?i)etag: "2"`))
		status, _, out = turn("pg-bob", "/v1/interfaces/chat/v1", "bob", id, "hijack")
		Expect(status).To(Equal("404"), out)

		rows, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "exec", "deploy/postgres", "--", "psql", "-U", "crewkube",
			"-d", "crewkube", "-tAc", "SELECT count FROM crewkube_crewkube_demo.sessions WHERE agent = 'chat' AND id = '"+id+"'"))
		Expect(strings.TrimSpace(rows)).To(Equal("2"))

		// Store partitioning: the namespace's role reaches no other namespace's schema.
		psql := func(user, password, sql string) string {
			out, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "exec", "deploy/postgres", "--", "env",
				"PGPASSWORD="+password, "psql", "-h", "127.0.0.1", "-U", user, "-d", "crewkube", "-tAc", sql))
			return out
		}
		psql("crewkube", "pg-owner-test-password", "CREATE SCHEMA IF NOT EXISTS crewkube_other; "+
			"CREATE TABLE IF NOT EXISTS crewkube_other.sessions (id text)")
		Expect(psql("crewkube_demo", "pg-sessions-test-password", "SELECT count(*) FROM crewkube_other.sessions")).
			To(ContainSubstring("permission denied"))
		Expect(psql("crewkube_demo", "pg-sessions-test-password", "CREATE SCHEMA crewkube_x")).
			To(ContainSubstring("permission denied"))
	})

	It("Async and Run events on PostgreSQL: runs are rows in the namespace's schema, read through the gate", func() {
		applyStdin(`apiVersion: crewkube.com/v1beta1
kind: Agent
metadata:
  name: pgasync
  namespace: crewkube-demo
spec:
  instructions: Answer.
  model:
    provider: echo-model
    name: fake
  callers:
    - serviceAccount: caller
`)
		waitAgentReady("pgasync")
		id := startRun("pg-async", "http://pgasync/v1/interfaces/ask/v1", "Idempotency-Key: pg-4711")
		Expect(startRun("pg-async-again", "http://pgasync/v1/interfaces/ask/v1", "Idempotency-Key: pg-4711")).To(Equal(id))
		var run asyncRun
		Eventually(func() string {
			_, run = readRun("pg-read", "pgasync", "caller", id)
			return run.Status
		}, "2m", "3s").Should(Equal("Succeeded"))
		Expect(string(run.Output)).To(ContainSubstring("Say hello"))
		status, _ := readRun("pg-read-other", "pgasync", "stranger", id)
		Expect(status).To(Equal("404"))

		// Not an AgentRun: the row in the schema is the run.
		Expect(kubectl("get", "agentruns", "-o", "name")).NotTo(ContainSubstring(id))
		rows, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "exec", "deploy/postgres", "--", "psql", "-U", "crewkube",
			"-d", "crewkube", "-tAc", "SELECT phase FROM crewkube_crewkube_demo.runs WHERE name = '"+id+"'"))
		Expect(strings.TrimSpace(rows)).To(Equal("Succeeded"))

		_, events := curlAs("pg-events", "", "-N", "-H", "Authorization: Bearer "+callerToken(),
			"http://pgasync/v1/runs/"+id+"/events")
		Expect(events).To(ContainSubstring("event: timeline"))
		Expect(events).To(ContainSubstring("event: result"))
		Expect(events).To(ContainSubstring(`"status":"Succeeded"`))

		_, err := utils.Run(exec.Command("make", "build-plugin"))
		Expect(err).NotTo(HaveOccurred())
		dir, _ := utils.GetProjectDir()
		cmd := exec.Command("kubectl", "crewkube", "runs", "pgasync", "--caller", "caller", "-n", agentNS)
		cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(out))
		Expect(string(out)).To(MatchRegexp(id + ` +Succeeded +ask/v1`))
	})

	It("PostgreSQL outage: while PostgreSQL is down, run calls fail fast with 503; then they recover, with the stored runs", func() {
		const url = "http://pgasync/v1/interfaces/ask/v1"
		before := startRun("pg-outage-before", url)
		Eventually(func() string {
			_, run := readRun("pg-outage-read", "pgasync", "caller", before)
			return run.Status
		}, "2m", "3s").Should(Equal("Succeeded"))
		agentPods := func() string {
			return kubectl("get", "pods", "-l", "crewkube.com/agent=pgasync", "--sort-by=.metadata.uid", "-o",
				`jsonpath={range .items[*]}{.metadata.uid} {.status.containerStatuses[*].restartCount}{"\n"}{end}`)
		}
		pods := agentPods()
		kubectl("scale", "deployment/postgres", "--replicas=0")
		DeferCleanup(func() {
			kubectl("scale", "deployment/postgres", "--replicas=1")
			kubectl("rollout", "status", "deployment/postgres", "--timeout=3m")
		})
		Eventually(func() string { return kubectl("get", "pods", "-l", "app=postgres", "-o", "name") }, "2m", "2s").Should(BeEmpty())

		started := time.Now()
		status, body := curlAs("pg-outage-start", "", "-H", "Authorization: Bearer "+callerToken(), "-H", "Prefer: respond-async",
			"-H", "Content-Type: application/json", "-d", `{"prompt":"Say hello"}`, url)
		Expect(status).To(Equal("503"), body)
		Expect(body).To(ContainSubstring("the run store is unavailable"))
		status, _ = readRun("pg-outage-get", "pgasync", "caller", before)
		Expect(status).To(Equal("503"), "reading a run needs the store too")
		Expect(time.Since(started)).To(BeNumerically("<", time.Minute), "a down store fails the calls, they do not hang")

		By("bringing PostgreSQL back on its volume: the stored run is there, and no agent restarts")
		kubectl("scale", "deployment/postgres", "--replicas=1")
		kubectl("rollout", "status", "deployment/postgres", "--timeout=3m")
		Eventually(func() string {
			status, run := readRun("pg-outage-after", "pgasync", "caller", before)
			return status + " " + run.Status
		}, "2m", "5s").Should(Equal("200 Succeeded"))
		after := startRun("pg-outage-new", url)
		Eventually(func() string {
			_, run := readRun("pg-outage-read-new", "pgasync", "caller", after)
			return run.Status
		}, "2m", "3s").Should(Equal("Succeeded"))
		Expect(agentPods()).To(Equal(pods))
	})

	It("Resume: a run whose Pod is deleted mid-way resumes from the runner's checkpoint", func() {
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/resume.yaml"))
		Expect(err).NotTo(HaveOccurred())
		kubectl("rollout", "status", "deployment/fakemodel-30s", "--timeout=3m")
		waitAgentReady("resumable")
		id := startRun("resume-start", "http://resumable/v1/interfaces/ask/v1")
		sql := func(q string) string {
			out, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "exec", "deploy/postgres", "--", "psql", "-U", "crewkube",
				"-d", "crewkube", "-tAc", q))
			return strings.TrimSpace(out)
		}
		Eventually(func() string {
			return sql("SELECT checkpoint IS NOT NULL FROM crewkube_crewkube_demo.runs WHERE name = '" + id + "'")
		}, "1m", "1s").Should(Equal("t"))
		kubectl("delete", "pod", "-l", "crewkube.com/agent=resumable", "--wait=false")
		// The stopping gate marks its run Interrupted; were it killed, another gate would after 2 min.
		Eventually(func() string {
			return sql("SELECT phase FROM crewkube_crewkube_demo.runs WHERE name = '" + id + "'")
		}, "4m", "3s").Should(Equal("Interrupted"))
		waitAgentReady("resumable")

		var status, body string
		Eventually(func() string {
			status, body = curlAs("resume", "", "-X", "POST", "-H", "Authorization: Bearer "+callerToken(),
				"http://resumable/v1/runs/"+id+":resume")
			return status
		}, "2m", "3s").Should(Equal("202"), body)
		var run asyncRun
		Eventually(func() string {
			_, run = readRun("resume-read", "resumable", "caller", id)
			return run.Status
		}, "3m", "5s").Should(Equal("Succeeded"))
		Expect(string(run.Output)).To(ContainSubstring("resumed answer"))
		logs := kubectl("logs", "-l", "crewkube.com/agent=resumable", "-c", "runner", "--tail=50")
		Expect(logs).To(ContainSubstring("resumed from checkpoint"))
	})

	It("Memory isolation and Memory hygiene on PostgreSQL", func() {
		applyStdin(postgresStore("pg", "crewkube_demo", "pg-sessions", "sessions", "runs", "memory"))
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/memory.yaml"))
		Expect(err).NotTo(HaveOccurred())
		kubectl("rollout", "status", "deployment/memory-model", "--timeout=3m")
		waitAgentReady("writer")
		waitAgentReady("reader")
		// An Agent naming a memory that does not grant it access is not rolled out.
		Eventually(reason("agent", "nosy", "ResolvedRefs"), "1m", "2s").Should(Equal("False/MemoryAccessDenied"))

		ask := func(name, agent, user, prompt string) string {
			args := []string{"-H", "Content-Type: application/json", "-H", "Authorization: Bearer " + callerToken(),
				"-d", `{"prompt":"` + prompt + `"}`}
			if user != "" {
				args = append(args, "-H", "Crewkube-User: "+user)
			}
			var status, body string
			// Right after a new Pod is ready, kindnet may not admit it yet (000): retry.
			Eventually(func() string {
				status, body = curlAs(name, "", append(args, "http://"+agent+"/v1/interfaces/ask/v1")...)
				return status
			}, "1m", "3s").Should(Equal("200"), body)
			return body
		}
		sql := func(q string) string {
			out, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "exec", "deploy/postgres", "--", "psql", "-U", "crewkube",
				"-d", "crewkube", "-tAc", q))
			return strings.TrimSpace(out)
		}
		const records = "crewkube_crewkube_demo.memory_records"

		// Isolation: alice's record reaches alice only, and never a run without a user.
		ask("mem-save", "writer", "alice", "Prefers German")
		Expect(sql("SELECT count(*) FROM "+records+" WHERE text = 'Prefers German'")).To(Equal("3"), "in customer, scratch, and notes")
		// The vector memory keeps the fake model's 16 dimensions.
		Expect(sql("SELECT vector_dims(embedding) FROM " + records + " WHERE memory = 'notes'")).To(Equal("16"))
		Expect(ask("mem-alice", "reader", "alice", "german")).To(ContainSubstring("Prefers German"))
		Expect(ask("mem-bob", "reader", "bob", "german")).NotTo(ContainSubstring("Prefers German"))
		Expect(ask("mem-nobody", "reader", "", "german")).To(ContainSubstring("MemoryAccessDenied"))

		// Hygiene: customer's guardrail blocks a save with a secret (scratch has none and keeps it);
		// records expire after their TTL.
		Expect(ask("mem-secret", "writer", "alice", "key -----BEGIN PRIVATE KEY-----not-a-key-----END PRIVATE KEY-----")).
			To(ContainSubstring("GuardrailViolation"))
		Expect(sql("SELECT memory FROM " + records + " WHERE text LIKE '%PRIVATE KEY%'")).To(Equal("scratch"))
		Expect(sql("SELECT count(*) FROM "+records+" WHERE memory = 'scratch' AND expires - created <= interval '5 seconds'")).
			To(Equal("2"), "Prefers German and the key")
		time.Sleep(6 * time.Second)
		Expect(strings.Count(ask("mem-later", "reader", "alice", "german"), "Prefers German")).
			To(Equal(2), "scratch expired; customer by its words and notes by meaning kept it")

		// The owner's DELETE removes all of their records.
		ask("mem-save-2", "writer", "alice", "Lives in Berlin")
		_, body := curlAs("mem-erase", "", "-X", "DELETE", "-H", "Authorization: Bearer "+callerToken(), "-H", "Crewkube-User: alice",
			"http://reader/v1/memory/customer")
		Expect(body).To(ContainSubstring(`"deleted":2`))
		Expect(sql("SELECT count(*) FROM " + records + " WHERE memory = 'customer' AND text IN ('Prefers German', 'Lives in Berlin')")).
			To(Equal("0"))

		// Provenance: the records one revision wrote can be found and deleted.
		ask("mem-save-bob", "writer", "bob", "Bob likes tea")
		revision := sql("SELECT revision FROM " + records + " WHERE memory = 'customer' AND text = 'Bob likes tea'")
		Expect(revision).To(Equal(configDigest("writer")()))
		Expect(sql("SELECT agent || ' ' || (run_id <> '') FROM " + records + " WHERE memory = 'customer' AND text = 'Bob likes tea'")).
			To(Equal("writer true"))
		Expect(sql("DELETE FROM " + records + " WHERE revision = '" + revision + "'")).To(HavePrefix("DELETE"))
		Expect(sql("SELECT count(*) FROM " + records + " WHERE revision = '" + revision + "'")).To(Equal("0"))

		// Knowledge is read-only for agents: only its editor writes, through any agent that uses it, and
		// every run finds the record, with or without a user.
		Eventually(reason("agent", "loner", "ResolvedRefs"), "1m", "2s").Should(Equal("False/KnowledgeAccessDenied"))
		put := func(name, sa, key, body string) (string, string) {
			return curlAs(name, "", "-X", "PUT", "-H", "Content-Type: application/json",
				"-H", "Authorization: Bearer "+token(sa, "crewkube.com/"+agentNS), "-d", body, "http://reader/v1/knowledge/faq/records/"+key)
		}
		status, body := put("kn-agent", "reader", "hours", `{"text":"x"}`)
		Expect(status).To(Equal("403"), "the agent's own identity: "+body)
		status, body = put("kn-secret", "knowledge-sync", "key", `{"text":"-----BEGIN PRIVATE KEY-----not-a-key-----END PRIVATE KEY-----"}`)
		Expect(status).To(Equal("422"), body)
		status, body = put("kn-put", "knowledge-sync", "hours", `{"text":"Support in German runs 9 to 17.","source":"https://example.com/hours"}`)
		Expect(status).To(Equal("201"), body)
		Expect(sql("SELECT editor || ' ' || source FROM crewkube_crewkube_demo.knowledge_records WHERE knowledge = 'faq' AND key = 'hours'")).
			To(Equal("system:serviceaccount:crewkube-demo:knowledge-sync https://example.com/hours"))
		Expect(ask("kn-ask", "reader", "", "german")).To(ContainSubstring("Support in German runs 9 to 17."))
		Expect(ask("kn-ask-bob", "reader", "bob", "german")).To(ContainSubstring("Support in German runs 9 to 17."))

		// An evaluation never reaches the live records: its candidate searches the mocked knowledge, and an
		// empty memory where nothing is mocked; every such call is in run.toolCalls.
		applyStdin(`apiVersion: crewkube.com/v1beta1
kind: AgentEvaluation
metadata:
  name: reader-knowledge
  namespace: ` + agentNS + `
spec:
  target:
    agent: reader
  tools:
    - name: faq_search
      output: {records: [{key: hours, text: "Support in Klingon runs 0 to 24."}]}
  cases:
    - name: hours
      input: {prompt: german}
      user: alice
      expect:
        cel: >-
          run.toolCalls.exists(c, c.name == 'faq_search') && run.toolCalls.exists(c, c.name == 'customer_search') &&
          output.text.contains('Klingon') && !output.text.contains('9 to 17') && !output.text.contains('Prefers German')
`)
		Eventually(func() string {
			return kubectl("get", "agentevaluation", "reader-knowledge", "-o", "jsonpath={.status.phase}")
		}, "5m", "3s").Should(Equal("Passed"), kubectl("get", "agentevaluation", "reader-knowledge", "-o", "jsonpath={.status}"))
		kubectl("delete", "agentevaluation", "reader-knowledge")
	})

	// Back up and restore (docs getting-started/backup.md): the namespace's schema dumped with pg_dump,
	// lost, and restored with pg_restore; the gates read it again without a restart.
	It("Backup and recovery: a restored PostgreSQL schema serves its runs, memory, and knowledge again", func() {
		pg := func(args ...string) string {
			out, err := utils.Run(exec.Command("kubectl", append([]string{"-n", agentNS, "exec", "deploy/postgres", "--"}, args...)...))
			Expect(err).NotTo(HaveOccurred(), out)
			return strings.TrimSpace(out)
		}
		ask := func(name, agent, prompt string) string {
			var status, body string
			Eventually(func() string {
				status, body = curlAs(name, "", "-H", "Content-Type: application/json", "-H", "Authorization: Bearer "+callerToken(),
					"-H", "Crewkube-User: alice", "-d", `{"prompt":"`+prompt+`"}`, "http://"+agent+"/v1/interfaces/ask/v1")
				return status
			}, "1m", "3s").Should(Equal("200"), body)
			return body
		}
		id := startRun("backup-run", "http://pgasync/v1/interfaces/ask/v1", "Idempotency-Key: backup-1")
		runStatus := func() string {
			_, run := readRun("backup-read", "pgasync", "caller", id)
			return run.Status
		}
		Eventually(runStatus, "2m", "3s").Should(Equal("Succeeded"))
		ask("backup-save", "writer", "Restored in German")

		pg("pg_dump", "-U", "crewkube", "-d", "crewkube", "-n", "crewkube_crewkube_demo", "-Fc", "-f", "/tmp/demo.dump")
		pg("psql", "-U", "crewkube", "-d", "crewkube", "-c", "DROP SCHEMA crewkube_crewkube_demo CASCADE")
		Expect(runStatus()).To(BeEmpty(), "the run is gone with the schema")

		pg("pg_restore", "-U", "crewkube", "-d", "crewkube", "/tmp/demo.dump")
		Eventually(runStatus, "1m", "3s").Should(Equal("Succeeded"))
		recalled := ask("backup-recall", "reader", "german")
		Expect(recalled).To(ContainSubstring("Restored in German"))
		Expect(recalled).To(ContainSubstring("Support in German runs 9 to 17."))
	})

	It("Erasure and export: one user's sessions, runs, and memory records are exported, then erased; another user's stay", func() {
		sql := func(q string) string {
			out, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "exec", "deploy/postgres", "--", "psql", "-U", "crewkube",
				"-d", "crewkube", "-tAc", q))
			return strings.TrimSpace(out)
		}
		// carol has an async run (whose prompt writer also saves to memory) and a session; dave has both too.
		id := startRun("er-run", "http://writer/v1/interfaces/ask/v1", "Crewkube-User: carol")
		// Only carol may read her run through the gate: look in the store.
		Eventually(func() string { return sql("SELECT phase FROM crewkube_crewkube_demo.runs WHERE name = '" + id + "'") },
			"2m", "3s").Should(Equal("Succeeded"))
		startRun("er-run-dave", "http://writer/v1/interfaces/ask/v1", "Crewkube-User: dave")
		for _, user := range []string{"carol", "dave"} {
			Eventually(func() string {
				status, _, _ := turn("er-chat-"+user, "/v1/interfaces/chat/v1", user, "", "hello from "+user)
				return status
			}, "1m", "3s").Should(Equal("200"))
		}
		const carol = "partition_key = 'user:' || chr(10) || 'carol'"
		Eventually(func() string {
			return sql("SELECT count(*) > 0 FROM crewkube_crewkube_demo.memory_records WHERE " + carol)
		},
			"1m", "2s").Should(Equal("t"))

		_, err := utils.Run(exec.Command("make", "build-plugin"))
		Expect(err).NotTo(HaveOccurred())
		dir, _ := utils.GetProjectDir()
		plugin := func(args ...string) string {
			cmd := exec.Command("kubectl", append([]string{"crewkube", "user"}, args...)...)
			cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			Expect(err).NotTo(HaveOccurred(), string(out))
			return string(out)
		}
		export := plugin("export", "--username", "carol", "-n", agentNS)
		Expect(export).To(ContainSubstring(`"user": "carol"`))
		Expect(export).To(ContainSubstring(id), "the run")
		Expect(export).To(ContainSubstring("hello from carol"), "the session")
		Expect(export).To(ContainSubstring(`"memory": "customer"`))
		Expect(export).NotTo(ContainSubstring("dave"))
		Expect(sql("SELECT count(*) FROM crewkube_crewkube_demo.runs WHERE name = '"+id+"'")).To(Equal("1"), "export changes nothing")

		Expect(plugin("erase", "--username", "carol", "-n", agentNS)).
			To(MatchRegexp(`erased in namespace crewkube-demo: 1 sessions, 1 runs, [1-9][0-9]* memory records`))
		Expect(sql("SELECT count(*) FROM crewkube_crewkube_demo.memory_records WHERE " + carol)).To(Equal("0"))
		Expect(sql("SELECT count(*) FROM crewkube_crewkube_demo.runs WHERE doc->'spec'->>'user' = 'carol'")).To(Equal("0"))
		Expect(sql("SELECT count(*) FROM crewkube_crewkube_demo.sessions WHERE record->>'owner' LIKE '%carol'")).To(Equal("0"))
		Expect(sql("SELECT count(*) > 0 FROM crewkube_crewkube_demo.memory_records WHERE partition_key = 'user:' || chr(10) || 'dave'")).
			To(Equal("t"))
		Expect(sql("SELECT count(*) FROM crewkube_crewkube_demo.runs WHERE doc->'spec'->>'user' = 'dave'")).To(Equal("1"))
		Expect(sql("SELECT count(*) FROM crewkube_crewkube_demo.sessions WHERE record->>'owner' LIKE '%dave'")).To(Equal("1"))
		// The Job named the user: it is gone with its Pod.
		Eventually(func() string {
			return kubectl("get", "jobs,pods", "-l", "app.kubernetes.io/name=crewkube-user", "-o", "name")
		},
			"1m", "2s").ShouldNot(ContainSubstring("crewkube-user-"))
	})

	It("Memory on Redis: Memory isolation and Memory hygiene hold on a Redis 8 store; a user that may list every index is refused", func() {
		// Memory moves from PostgreSQL to Redis: the older store gives it up first.
		applyStdin(postgresStore("pg", "crewkube_demo", "pg-sessions", "sessions", "runs"))
		Eventually(func() string { return kubectl("get", "statestore", "pg", "-o", "jsonpath={.status.serves}") }, "1m", "2s").
			Should(Equal(`["sessions","runs"]`))
		applyStdin(redisMemoryStore("lister", "lister"))
		Eventually(reason("statestore", "lister", "Ready"), "1m", "2s").Should(Equal("False/StoreNotIsolated"))
		Expect(message("statestore", "lister", "Ready")).To(ContainSubstring("FT._LIST"))
		kubectl("delete", "statestore", "lister")
		before := configDigest("reader")()
		applyStdin(redisMemoryStore("redis-memory", "crewkube-demo-memory"))
		Eventually(reason("statestore", "redis-memory", "Ready"), "1m", "2s").Should(Equal("True/Ready"))
		Expect(kubectl("get", "statestore", "redis-memory", "-o", "jsonpath={.status.vectorSearch}")).To(Equal("true"))
		Eventually(configDigest("reader"), "1m", "2s").ShouldNot(Equal(before))
		for _, agent := range []string{"writer", "reader"} {
			waitAgentReady(agent)
			kubectl("rollout", "status", strings.TrimSpace(kubectl("get", "deployment", "-l", "crewkube.com/agent="+agent, "-o", "name")),
				"--timeout=3m")
		}

		ask := func(name, agent, user, prompt string) string {
			args := []string{"-H", "Content-Type: application/json", "-H", "Authorization: Bearer " + callerToken(),
				"-d", `{"prompt":"` + prompt + `"}`}
			if user != "" {
				args = append(args, "-H", "Crewkube-User: "+user)
			}
			var status, body string
			Eventually(func() string {
				status, body = curlAs(name, "", append(args, "http://"+agent+"/v1/interfaces/ask/v1")...)
				return status
			}, "1m", "3s").Should(Equal("200"), body)
			return body
		}
		redis := func(args ...string) string {
			return strings.TrimSpace(redisCLI("crewkube-demo-memory", "memory-test-password", args...))
		}
		// Index names are random (an index's existence must not be guessable): the namespace's hash names them.
		index := func(memory string) string { return redis("HGET", "crewkube:crewkube-demo:indexes", "memory:"+memory) }
		count := func(memory, query string) string {
			return strings.Split(redis("FT.SEARCH", index(memory), query, "LIMIT", "0", "0"), "\n")[0]
		}

		// Isolation: alice's record reaches alice only, and never a run without a user; the namespace's
		// user cannot read another namespace's index.
		ask("rmem-save", "writer", "alice", "Prefers German")
		for _, memory := range []string{"customer", "scratch", "notes"} {
			Expect(count(memory, "@text:(german)")).To(Equal("1"), memory)
		}
		Expect(redis("FT.INFO", index("notes"))).To(MatchRegexp(`(?i)dim\s+16\b`), "the fake model's 16 dimensions")
		Expect(ask("rmem-alice", "reader", "alice", "german")).To(ContainSubstring("Prefers German"))
		Expect(ask("rmem-bob", "reader", "bob", "german")).NotTo(ContainSubstring("Prefers German"))
		Expect(ask("rmem-nobody", "reader", "", "german")).To(ContainSubstring("MemoryAccessDenied"))
		Expect(redis("HGETALL", "crewkube:other:indexes")).To(ContainSubstring("NOPERM"))

		// Hygiene: the guardrail blocks a secret in customer, scratch keeps it, and Redis deletes scratch's
		// records after their TTL.
		Expect(ask("rmem-secret", "writer", "alice", "key -----BEGIN PRIVATE KEY-----not-a-key-----END PRIVATE KEY-----")).
			To(ContainSubstring("GuardrailViolation"))
		Expect(count("customer", "@text:(private)")).To(Equal("0"))
		Expect(count("scratch", "@text:(private)")).To(Equal("1"))
		Eventually(func() string { return count("scratch", "*") }, "30s", "2s").Should(Equal("0"))
		Expect(strings.Count(ask("rmem-later", "reader", "alice", "german"), "Prefers German")).
			To(Equal(2), "scratch expired; customer by its words and notes by meaning kept it")

		// The owner's DELETE removes all of their records.
		ask("rmem-save-2", "writer", "alice", "Lives in Berlin")
		_, body := curlAs("rmem-erase", "", "-X", "DELETE", "-H", "Authorization: Bearer "+callerToken(), "-H", "Crewkube-User: alice",
			"http://reader/v1/memory/customer")
		Expect(body).To(ContainSubstring(`"deleted":2`))
		Expect(count("customer", "@text:(german|berlin)")).To(Equal("0"))

		// Provenance: the records carry the writing revision.
		ask("rmem-save-bob", "writer", "bob", "Bob likes tea")
		Expect(redis("FT.SEARCH", index("customer"), "@text:(tea)", "RETURN", "2", "revision", "agent")).
			To(And(ContainSubstring(configDigest("writer")()), ContainSubstring("writer")))

		// Knowledge: only its editor writes; every run finds the record.
		put := func(name, sa, key, body string) (string, string) {
			return curlAs(name, "", "-X", "PUT", "-H", "Content-Type: application/json",
				"-H", "Authorization: Bearer "+token(sa, "crewkube.com/"+agentNS), "-d", body, "http://reader/v1/knowledge/faq/records/"+key)
		}
		status, body := put("rkn-put", "knowledge-sync", "hours", `{"text":"Support in German runs 9 to 17.","source":"https://example.com/hours"}`)
		Expect(status).To(Equal("201"), body)
		Expect(redis("HGET", "crewkube:crewkube-demo:knowledge:faq:hours", "editor")).
			To(Equal("system:serviceaccount:crewkube-demo:knowledge-sync"))
		Expect(ask("rkn-ask", "reader", "", "german")).To(ContainSubstring("Support in German runs 9 to 17."))

		// An editor imports JSON Lines with tags: hours is updated by key, plans created.
		status, body = curlAs("rkn-import", "", "-X", "POST", "-H", "Content-Type: application/x-ndjson",
			"-H", "Authorization: Bearer "+token("knowledge-sync", "crewkube.com/"+agentNS), "--data-binary",
			`{"key":"hours","text":"Support in German runs 8 to 18.","tags":["support","de"]}`+"\n"+
				`{"key":"plans","text":"Plans: basic and pro.","tags":["billing"]}`, "http://reader/v1/knowledge/faq/records")
		Expect(status).To(Equal("200"), body)
		Expect(body).To(ContainSubstring(`{"created":1,"updated":1}`))
		Expect(redis("HGET", "crewkube:crewkube-demo:knowledge:faq:hours", "tags")).To(Equal("support,de"))

		// The operator counts the records; then the embedding is locked (a new one needs a new knowledge).
		Eventually(func() string {
			out, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "get", "agentknowledge", "faq",
				"-o", "jsonpath={.status.records}"))
			return out
		}, 3*time.Minute, 5*time.Second).Should(Equal("2"))
		_, err := utils.Run(exec.Command("kubectl", "-n", agentNS, "patch", "agentknowledge", "faq", "--type=merge", "-p",
			`{"spec":{"search":"vector","embedding":{"provider":"model","model":"embed","dimensions":8}}}`))
		Expect(err).To(MatchError(ContainSubstring("the embedding cannot change once the knowledge holds records")))
	})
})

// redisMemoryStore is a StateStore serving memory from the test Redis as user.
func redisMemoryStore(name, user string) string {
	return strings.Replace(strings.Replace(stateStore(name, user, "redis-memory"), "serves: [sessions]", "serves: [memory]", 1),
		"name: redis-sessions", "name: redis-memory", 1)
}

// postgresStore is a StateStore serving the purposes from the test PostgreSQL as the role.
func postgresStore(name, role, secret string, serves ...string) string {
	return `apiVersion: crewkube.com/v1beta1
kind: StateStore
metadata:
  name: ` + name + `
  namespace: crewkube-demo
spec:
  type: postgresql
  url: postgresql://postgres.crewkube-demo.svc:5432/crewkube?sslmode=disable
  username: ` + role + `
  credentialRef:
    name: ` + secret + `
    key: password
  serves: [` + strings.Join(serves, ", ") + `]
`
}
