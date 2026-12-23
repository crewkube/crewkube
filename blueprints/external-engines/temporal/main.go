// Command worker is a Temporal worker whose activity calls a CrewKube agent's interface. It runs in
// the agent's namespace as the ServiceAccount workflow, with a projected token at /var/run/crewkube/token
// (audience crewkube.com/engines). Temporal owns retries; the idempotency key is the activity ID, so a
// retried activity reuses the agent's answer for an async call instead of starting a new run.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

const agentURL = "http://summarizer.engines/v1/interfaces/ask/v1"

// Summarize asks the agent for a summary.
func Summarize(ctx context.Context, text string) (string, error) {
	token, err := os.ReadFile("/var/run/crewkube/token") // the kubelet rotates it: read it per call
	if err != nil {
		return "", err
	}
	body, _ := json.Marshal(map[string]string{"prompt": text})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, agentURL, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+string(bytes.TrimSpace(token)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", activity.GetInfo(ctx).ActivityID)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	switch {
	case resp.StatusCode == http.StatusOK:
		var answer struct{ Text string }
		return answer.Text, json.Unmarshal(out, &answer)
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return "", fmt.Errorf("agent busy or failing: %d %s", resp.StatusCode, out) // retried
	default: // a problem with a stable code, such as InvalidInput: retrying does not help
		return "", temporal.NewNonRetryableApplicationError(string(out), "AgentRefused", nil)
	}
}

// Report is the workflow: one agent call with Temporal's retries.
func Report(ctx workflow.Context, text string) (string, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 90 * time.Second,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 3},
	})
	var summary string
	err := workflow.ExecuteActivity(ctx, Summarize, text).Get(ctx, &summary)
	return summary, err
}

func main() {
	c, err := client.Dial(client.Options{HostPort: os.Getenv("TEMPORAL_ADDRESS")})
	if err != nil {
		log.Fatal(err)
	}
	defer c.Close()
	w := worker.New(c, "reports", worker.Options{})
	w.RegisterWorkflow(Report)
	w.RegisterActivity(Summarize)
	log.Fatal(w.Run(worker.InterruptCh()))
}
