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
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

// The blueprints, applied as their README says, with the fake model as their ModelProvider model.
var _ = Describe("Blueprints", Ordered, Label("blueprints"), func() {
	blueprints := []struct {
		dir, namespace, agent, caller, route, input, want, skill string
		header                                                   string    // an extra request header
		capabilities                                             string    // of the ModelProvider, as JSON
		patch                                                    [2]string // a JSON patch for a Deployment
	}{
		{"hello-agent", "hello-agent", "hello", "app", "ask/v1", `{"prompt":"Say hello"}`, `"text":`, "",
			"", "", [2]string{}},
		{"ticket-triage", "helpdesk", "ticket-triage", "helpdesk", "route/v1",
			`{"subject":"Charged twice","body":"My card was charged twice."}`, `"decision":`, "", "", "", [2]string{}},
		{"pr-review", "pr-review", "pr-review", "ci", "review/v1",
			`{"title":"Add retry","diff":"--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-x\n+y\n"}`, `"verdict":`, "review-guidelines",
			"", "", [2]string{}},
		{"supervisor", "supervisor", "supervisor", "app", "ask/v1", `{"prompt":"When do I get my refund?"}`, `"text":`, "",
			"", "", [2]string{}},
		{"document-extraction", "documents", "extractor", "batch", "extract/v1",
			`{"document":"Example Supplies Ltd. Invoice 1001. Total EUR 385.50"}`, `"supplier":`, "", "", "", [2]string{}},
		{"customer-support", "shop", "support", "storefront", "ask/v1", `{"prompt":"Where is my order?"}`, `"text":`, "",
			"Crewkube-User: jane@example.com", "", [2]string{}},
		{"soc-alert-triage", "soc", "alert-triage", "siem", "triage/v1",
			`{"source":"proxy","rule":"Credential","details":"sent AKIAIOSFODNN7EXAMPLE to a paste site"}`,
			`"decision":"suspicious"`, "", "", `,"capabilities":["tokenProbabilities"]`, [2]string{}},
		{"k8s-troubleshooting", "troubleshooting", "troubleshooter", "oncall", "diagnose/v1",
			`{"question":"Why does checkout not start?"}`, `"cause":`, "", "", "",
			[2]string{}},
		{"content-moderation", "community", "moderator", "forum", "moderate/v1",
			`{"post":"Cheap watches! Write to deals@example.com"}`, `"decision":"flag"`, "", "",
			`,"capabilities":["tokenProbabilities"]`, [2]string{}},
		{"lead-qualification", "sales", "lead-qualifier", "web-forms", "qualify/v1",
			`{"company":"Example Freight Inc.","message":"We want a demo."}`, `"decision":`, "", "", "", [2]string{}},
		{"contract-review", "legal", "contract-review", "contracts", "review/v1",
			`{"contract":"1. Liability. The Customer's liability is unlimited."}`, `"clauses":`, "contract-playbook",
			"", "", [2]string{}},
		{"catalog-enrichment", "catalog", "enricher", "pim", "enrich/v1",
			`{"sku":"TB-1001","supplierData":"bottle 750ml stainless"}`, `"title":`, "", "", "", [2]string{}},
		{"translation", "localization", "translator", "cms", "translate/v1",
			`{"text":"Sign in to your workspace.","targetLocale":"de-DE"}`, `"translation":`, "glossary", "", "",
			[2]string{}},
		{"hr-assistant", "hr", "hr-assistant", "intranet", "ask/v1", `{"prompt":"How many days do I have left?"}`,
			`"text":`, "", "Crewkube-User: jane@example.com", "", [2]string{}},
		{"claim-intake", "claims", "claim-intake", "claims-portal", "intake/v1",
			`{"policyNumber":"HP-1","description":"A pipe burst in the kitchen."}`, `"team":`, "", "", "", [2]string{}},
		{"meeting-notes", "meetings", "meeting-notes", "notes-app", "summarize/v1",
			`{"notes":"Tom updates the payment integration by January 5."}`, `"actionItems":`, "", "", "", [2]string{}},
		{"review-analysis", "feedback", "review-analyzer", "reviews", "analyze/v1",
			`{"review":"Broke after a week."}`, `"decision":`, "", "", "", [2]string{}},
		{"rubric-grading", "school", "grader", "lms", "grade/v1",
			`{"assignment":"Should cities ban cars?","essay":"Yes, because the air gets cleaner."}`, `"score":`,
			"essay-rubric", "", "", [2]string{}},
		{"shipment-exceptions", "logistics", "shipment-exceptions", "carrier-events", "handle/v1",
			`{"trackingNumber":"EP1","carrier":"Example Parcel","event":"Address not found"}`, `"decision":`, "", "", "",
			[2]string{}},
		{"chat-assistant", "it", "it-helper", "web-chat", "chat/v1", `{"message":"My VPN drops every few minutes."}`,
			`"text":`, "", "Crewkube-User: jane@example.com", "", [2]string{}},
		{"log-monitoring", "observability", "log-monitor", "alert-relay", "investigate/v1", alertmanagerNotification,
			`"decision":`, "", "", "", [2]string{}},
		// Synchronous: the held refund is rejected at once and the agent answers without paying.
		{"refund-approval", "refunds", "refunds", "support-desk", "refund/v1",
			`{"orderId":"A-1001","amount":"49.90","reason":"The parcel arrived damaged."}`, `"text":`, "", "", "",
			[2]string{}},
	}
	// The fake model's structured answers ignore tool results, so the tool's own log shows the call arrived.
	served := map[string][2]string{ // blueprint: Deployment of the tool's service, a line its log must have
		"lead-qualification": {"crm-mcp", "mcp tools/call"},
		"hr-assistant":       {"leave", "balance asked by jane@example.com"},
		"meeting-notes":      {"tasks", "task created"},
		"log-monitoring":     {"stand-ins", "logs queried: query="}, // a GET: the arguments are the query string
	}
	// What a blueprint shows beyond one call, given the call's curl arguments and URL.
	more := map[string]func(args []string, url string){
		"chat-assistant":      chatSession,
		"log-monitoring":      func([]string, string) { relayedAlert() },
		"k8s-troubleshooting": realKubernetesMCP,
		"ticket-triage":       func([]string, string) { evaluationInCI() },
		"customer-support":    func([]string, string) { shopPolicy() },
		"refund-approval":     approvedRefund,
		"translation":         translationOverMCP,
	}

	BeforeAll(deployAgent) // the fake model in the demo namespace
	AfterAll(func() {
		for _, b := range blueprints {
			_, _ = utils.Run(exec.Command("kubectl", "delete", "-k", "blueprints/"+b.dir, "--wait", "--timeout=3m"))
		}
		removeAgent()
	})

	for _, b := range blueprints {
		It(fmt.Sprintf("runs %s as written", b.dir), func() {
			// One blueprint at a time: CI's kind node has 2 CPUs for all agents' requests.
			DeferCleanup(func() {
				_, _ = utils.Run(exec.Command("kubectl", "delete", "-k", "blueprints/"+b.dir, "--wait", "--timeout=3m"))
			})
			if b.dir == "k8s-troubleshooting" {
				viewEverywhere()
			}
			Eventually(func() error { // the admission webhook may need a moment after the operator is ready
				_, err := utils.Run(exec.Command("kubectl", "apply", "-k", "blueprints/"+b.dir))
				return err
			}, "1m", "3s").Should(Succeed())
			provider := exec.Command("kubectl", "apply", "-n", b.namespace, "-f", "-")
			provider.Stdin = strings.NewReader(`{"apiVersion":"crewkube.com/v1beta1","kind":"ModelProvider",` +
				`"metadata":{"name":"model"},"spec":{"type":"openai-compatible","url":"http://fakemodel.` + agentNS + `/v1"` +
				b.capabilities + `}}`)
			_, err := utils.Run(provider)
			Expect(err).NotTo(HaveOccurred())
			if b.patch[0] != "" {
				_, err = utils.Run(exec.Command("kubectl", "-n", b.namespace, "patch", "deployment", b.patch[0],
					"--type=json", "-p", b.patch[1]))
				Expect(err).NotTo(HaveOccurred())
			}
			waitAgentReadyIn(b.namespace, b.agent)

			bearer, err := utils.Run(exec.Command("kubectl", "-n", b.namespace, "create", "token", b.caller,
				"--audience", "crewkube.com/"+b.namespace))
			Expect(err).NotTo(HaveOccurred())
			url := fmt.Sprintf("http://%s.%s/v1/interfaces/%s", b.agent, b.namespace, b.route)
			args := []string{"-H", "Content-Type: application/json", "-H", "Authorization: Bearer " + strings.TrimSpace(bearer),
				"-d", b.input}
			if b.header != "" {
				args = append(args, "-H", b.header)
			}
			// 000: nothing answered, as when kindnet has not yet programmed the new Pod's NetworkPolicy.
			var status, body string
			Eventually(func() string {
				status, body = curlAs("call-"+b.dir, "", append(args, url)...)
				return status
			}, "2m", "5s").ShouldNot(Equal("000"))
			if status != "200" { // the suite's failure dump covers only the demo namespace
				logs, _ := utils.Run(exec.Command("kubectl", "-n", b.namespace, "logs", "deployment/"+b.agent,
					"--all-containers", "--prefix", "--tail=100"))
				GinkgoWriter.Println(logs)
				state, _ := utils.Run(exec.Command("kubectl", "-n", b.namespace, "get", "events,rs,pods,agent",
					"-o", "wide"))
				GinkgoWriter.Println(state)
			}
			Expect(status).To(Equal("200"), body)
			Expect(lastLine(body)).To(ContainSubstring(b.want))

			if s, ok := served[b.dir]; ok {
				logs, err := utils.Run(exec.Command("kubectl", "-n", b.namespace, "logs", "deployment/"+s[0]))
				Expect(err).NotTo(HaveOccurred())
				if !strings.Contains(logs, s[1]) { // what the agent's gate saw of the stand-in
					gate, _ := utils.Run(exec.Command("kubectl", "-n", b.namespace, "logs", "deployment/"+b.agent,
						"-c", "crewkube-gate", "--tail=100"))
					policy, _ := utils.Run(exec.Command("kubectl", "-n", b.namespace, "get", "networkpolicy", "-o", "yaml"))
					GinkgoWriter.Println(gate, policy)
				}
				Expect(logs).To(ContainSubstring(s[1]))
			}

			if b.skill != "" { // the fake model loads every skill it is offered
				logs, err := utils.Run(exec.Command("kubectl", "-n", b.namespace, "logs", "deployment/"+b.agent,
					"-c", "crewkube-gate"))
				Expect(err).NotTo(HaveOccurred())
				var audit struct{ SkillsLoaded []string }
				for _, line := range strings.Split(logs, "\n") {
					if strings.Contains(line, `"msg":"audit"`) {
						Expect(json.Unmarshal([]byte(line), &audit)).To(Succeed())
					}
				}
				Expect(audit.SkillsLoaded).To(ConsistOf(b.skill))
			}
			if f, ok := more[b.dir]; ok {
				f(args, url)
			}
		})
	}
})

// shopPolicy writes a policy into the shop's knowledge as its editor, through the agent's address; the
// agent's own identity may not.
func shopPolicy() {
	put := func(name, sa string) (string, string) {
		bearer, err := utils.Run(exec.Command("kubectl", "-n", "shop", "create", "token", sa, "--audience", "crewkube.com/shop"))
		Expect(err).NotTo(HaveOccurred())
		return curlAs(name, "", "-X", "PUT", "-H", "Content-Type: application/json", "-H", "Authorization: Bearer "+strings.TrimSpace(bearer),
			"-d", `{"text":"Returns are free within 30 days of delivery."}`, "http://support.shop/v1/knowledge/policies/records/returns")
	}
	status, body := put("policy-agent", "support")
	Expect(status).To(Equal("403"), body)
	status, body = put("policy-sync", "policy-sync")
	Expect(status).To(Equal("201"), body)
}

// approvedRefund sends the refund asynchronously: the run waits for the team lead, whom the desk cannot
// stand in for, and the payment service is called only after the approval.
func approvedRefund(args []string, url string) {
	status, body := curlAs("refund-async", "", slices.Concat([]string{"-H", "Prefer: respond-async"}, args, []string{url})...)
	Expect(status).To(Equal("202"), body)
	var run struct{ RunID string }
	Expect(json.Unmarshal([]byte(lastLine(body)), &run)).To(Succeed())
	phase := func() string {
		return kubectl("-n", "refunds", "get", "agentrun", run.RunID, "-o", "jsonpath={.status.phase}")
	}
	Eventually(phase, "2m", "2s").Should(Equal("AwaitingApproval"))
	Expect(kubectl("-n", "refunds", "logs", "deployment/payments")).NotTo(ContainSubstring("refund issued"))
	approve := func(name, sa string) (string, string) {
		bearer, err := utils.Run(exec.Command("kubectl", "-n", "refunds", "create", "token", sa, "--audience", "crewkube.com/refunds"))
		Expect(err).NotTo(HaveOccurred())
		return curlAs(name, "", "-X", "POST", "-H", "Content-Type: application/json", "-H", "Authorization: Bearer "+strings.TrimSpace(bearer),
			"-d", `{"reason":"Photo checked."}`, "http://refunds.refunds/v1/runs/"+run.RunID+":approve")
	}
	status, body = approve("refund-by-desk", "support-desk")
	Expect(status).To(Equal("409"), body)
	status, body = approve("refund-by-lead", "support-lead")
	Expect(status).To(Equal("204"), body)
	Eventually(phase, "2m", "2s").Should(Equal("Succeeded"))
	// The fake model makes up the tool's arguments; a real one passes the request's order.
	Expect(kubectl("-n", "refunds", "logs", "deployment/payments")).To(ContainSubstring("refund issued for order"))
}

// alertmanagerNotification is a webhook body of Alertmanager with one firing alert.
const alertmanagerNotification = `{"status":"firing","alerts":[{"labels":{"alertname":"HighErrorRate","app":"checkout"},` +
	`"annotations":{"summary":"5xx above 20 %"},"startsAt":"2026-12-25T09:14:00Z"}]}`

// chatSession continues a conversation of the chat assistant: the second turn streams and sees the turn
// count, and another user cannot continue it.
// translationOverMCP calls the translator as an MCP client would, with the same caller token.
func translationOverMCP(args []string, url string) {
	bearer := args[slices.IndexFunc(args, func(a string) bool { return strings.HasPrefix(a, "Authorization: ") })]
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{` + mcpMeta +
		`,"name":"translate_v1","arguments":{"text":"Sign in to your workspace.","targetLocale":"de-DE"}}}`
	status, body := curlAs("translate-mcp", "", "-H", "Mcp-Method: tools/call", "-H", "Mcp-Name: translate_v1",
		"-H", "Content-Type: application/json", "-H", "Accept: application/json, text/event-stream",
		"-H", "MCP-Protocol-Version: 2026-07-28", "-H", bearer, "-d", call,
		strings.Replace(url, "/v1/interfaces/translate/v1", "/mcp", 1))
	Expect(status).To(Equal("200"), body)
	Expect(body).To(ContainSubstring(`"structuredContent":{`))
	Expect(body).To(ContainSubstring(`"translation"`))
	Expect(body).NotTo(ContainSubstring(`"isError":true`))
}

func chatSession(args []string, url string) {
	status, out := curlAs("chat-1", "", slices.Concat([]string{"-D", "-"}, args, []string{url})...)
	Expect(status).To(Equal("200"), out)
	id := regexp.MustCompile(`(?i)crewkube-session-id: ([0-9a-f]+)`).FindStringSubmatch(out)
	Expect(id).To(HaveLen(2), out)
	session := []string{"-H", "Crewkube-Session-Id: " + id[1]}

	status, out = curlAs("chat-2", "", slices.Concat([]string{"-N", "-H", "Accept: text/event-stream", "-H", `If-Match: "1"`},
		session, args, []string{url})...)
	Expect(status).To(Equal("200"), out)
	Expect(out).To(ContainSubstring("event: delta"))
	Expect(out).To(MatchRegexp(`event: output\nid: 2\ndata: \{"text":`))

	bob := slices.Clone(args)
	bob[len(bob)-1] = "Crewkube-User: bob@example.com" // the user header comes last
	status, out = curlAs("chat-3", "", slices.Concat(session, bob, []string{url})...)
	Expect(status).To(Equal("404"), out)
	Expect(out).To(ContainSubstring("SessionNotFound"))
}

// relayedAlert posts a notification to the alert relay as Alertmanager would, and waits for the run it starts.
func relayedAlert() {
	Expect(kubectl("-n", "observability", "exec", "deploy/alert-relay", "--", "wget", "-qO-",
		"--header", "Content-Type: application/json", "--post-data", alertmanagerNotification,
		"http://127.0.0.1:8080/cgi-bin/alert")).To(ContainSubstring("forwarded"))
	Eventually(func() string {
		return kubectl("-n", "observability", "get", "agentruns", "-l", "crewkube.com/agent=log-monitor", "-o",
			`jsonpath={range .items[*]}{.metadata.name} {.spec.caller} {.status.phase}{"\n"}{end}`)
	}, "2m", "3s").Should(ContainSubstring(":alert-relay Succeeded")) // sync calls leave no AgentRun
}

// evaluationInCI runs the triage evaluation as a pipeline would. The fake model always answers the first
// option, billing, so one of five tickets is right and the run fails: exit 1, as a quality drop must.
func evaluationInCI() {
	kubectl("apply", "-n", "helpdesk", "-f", "blueprints/ticket-triage/evaluation.yaml")
	_, err := utils.Run(exec.Command("make", "build-plugin"))
	Expect(err).NotTo(HaveOccurred())
	dir, _ := utils.GetProjectDir()
	cmd := exec.Command("kubectl", "crewkube", "eval", "run", "triage-quality", "--wait", "-n", "helpdesk", "--timeout", "5m")
	cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	exit, ok := errors.AsType[*exec.ExitError](err)
	Expect(ok).To(BeTrue(), string(out))
	Expect(exit.ExitCode()).To(Equal(1), string(out))
	Expect(kubectl("-n", "helpdesk", "get", "agentevaluation", "triage-quality", "-o",
		"jsonpath={.status.cases.total} {.status.cases.passed}")).To(Equal("5 1"))
}

// The Flow blueprints, run as their README says, approved by a member of the approvers' group.
var _ = Describe("Flow blueprints", Ordered, Label("blueprints"), func() {
	blueprints := []struct {
		dir, namespace, flow, input, step, group string
		agents                                   []string
		served                                   [2]string // stand-in Deployment, a line its log must have
	}{
		{"incident-flow", "incidents", "incident", `{"incidentId":"INC-4711"}`, "approve", "oncall",
			[]string{"log-summary", "metrics-check", "incident-classifier", "dba", "sre"},
			[2]string{"status-page", "incident report published"}},
		{"invoice-approval", "invoices", "invoice", `{"document":"Example Supplies Ltd. Invoice 7. Total EUR 99"}`,
			"review", "accounts-payable", []string{"extractor"}, [2]string{"erp", "invoice booked"}},
	}

	BeforeAll(deployAgent) // the fake model in the demo namespace
	AfterAll(removeAgent)

	for _, b := range blueprints {
		It(fmt.Sprintf("runs %s as written", b.dir), func() {
			DeferCleanup(func() {
				_, _ = utils.Run(exec.Command("kubectl", "delete", "-k", "blueprints/"+b.dir, "--wait", "--timeout=3m"))
			})
			Eventually(func() error {
				_, err := utils.Run(exec.Command("kubectl", "apply", "-k", "blueprints/"+b.dir))
				return err
			}, "1m", "3s").Should(Succeed())
			provider := exec.Command("kubectl", "apply", "-n", b.namespace, "-f", "-")
			provider.Stdin = strings.NewReader(`{"apiVersion":"crewkube.com/v1beta1","kind":"ModelProvider",` +
				`"metadata":{"name":"model"},"spec":{"type":"openai-compatible","url":"http://fakemodel.` + agentNS + `/v1"}}`)
			_, err := utils.Run(provider)
			Expect(err).NotTo(HaveOccurred())
			for _, a := range b.agents {
				waitAgentReadyIn(b.namespace, a)
			}
			get := func(name, path string) func() string {
				return func() string {
					out, _ := utils.Run(exec.Command("kubectl", "-n", b.namespace, "get", name, "-o", "jsonpath={"+path+"}"))
					return out
				}
			}
			Eventually(get("flow/"+b.flow, `.status.conditions[?(@.type=="Ready")].reason`), "2m", "2s").Should(Equal("Ready"))

			create := exec.Command("kubectl", "-n", b.namespace, "create", "-o", "name", "-f", "-")
			create.Stdin = strings.NewReader(`{"apiVersion":"crewkube.com/v1beta1","kind":"FlowRun",` +
				`"metadata":{"generateName":"` + b.flow + `-"},"spec":{"flow":"` + b.flow + `","input":` + b.input + `}}`)
			run, err := utils.Run(create)
			Expect(err).NotTo(HaveOccurred())
			run = strings.TrimSpace(run)
			Eventually(get(run, ".status.phase"), "3m", "2s").Should(Equal("AwaitingApproval"), get(run, ".status"))

			patch := fmt.Sprintf(`{"spec":{"approvals":[{"step":%q,"decision":"Approve","user":"pat"}]}}`, b.step)
			_, err = utils.Run(exec.Command("kubectl", "-n", b.namespace, "--as", "pat", "--as-group", b.group,
				"patch", run, "--type=merge", "-p", patch))
			Expect(err).NotTo(HaveOccurred())
			Eventually(get(run, ".status.phase"), "3m", "2s").Should(Equal("Succeeded"), get(run, ".status"))
			logs, err := utils.Run(exec.Command("kubectl", "-n", b.namespace, "logs", "deployment/"+b.served[0]))
			Expect(err).NotTo(HaveOccurred())
			Expect(logs).To(ContainSubstring(b.served[1]))
		})
	}
})

// viewEverywhere lets the blueprint's Kubernetes MCP server read every namespace while the spec runs: the
// fake model calls its tools with an empty namespace, which the blueprint's one-namespace view refuses.
func viewEverywhere() {
	_, err := utils.Run(exec.Command("kubectl", "create", "clusterrolebinding", "e2e-kubernetes-mcp-view",
		"--clusterrole=view", "--serviceaccount=troubleshooting:kubernetes-mcp"))
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(func() {
		_, _ = utils.Run(exec.Command("kubectl", "delete", "clusterrolebinding", "e2e-kubernetes-mcp-view"))
	})
}

// realKubernetesMCP checks the call reached the real Kubernetes MCP server and that the Kubernetes API
// accepted the server's own credential: the gate sent it no token (agentToken.omit) to pass on.
func realKubernetesMCP([]string, string) {
	logs, err := utils.Run(exec.Command("kubectl", "-n", "troubleshooting", "logs", "deployment/kubernetes-mcp", "--tail=500"))
	Expect(err).NotTo(HaveOccurred())
	Expect(logs).To(ContainSubstring("session initialized"))
	Expect(logs).NotTo(Or(ContainSubstring("Authentication failed"), ContainSubstring("Permission denied")), logs)
	gate, err := utils.Run(exec.Command("kubectl", "-n", "troubleshooting", "logs", "deployment/troubleshooter", "-c", "crewkube-gate"))
	Expect(err).NotTo(HaveOccurred())
	var audit struct{ ToolCalls int }
	for _, line := range strings.Split(gate, "\n") {
		if strings.Contains(line, `"msg":"audit"`) {
			Expect(json.Unmarshal([]byte(line), &audit)).To(Succeed())
		}
	}
	Expect(audit.ToolCalls).To(BeNumerically(">", 0), "the agent called the server's tools")
}
