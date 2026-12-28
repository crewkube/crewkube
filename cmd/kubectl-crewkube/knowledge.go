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
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const commandKnowledge = "knowledge"

// knowledgeImport sends a JSON Lines file of records to a knowledge through one of the agents that use
// it, as one of its editors (0001 §14.4 P9).
func knowledgeImport(ctx context.Context, o *options, stdin io.Reader, stdout io.Writer) error {
	lines, err := readInput(o.input, stdin)
	if err != nil {
		return err
	}
	base, token, stop, err := reach(ctx, o)
	if err != nil {
		return err
	}
	defer stop()
	return postRecords(ctx, base, token, o.knowledge, lines, stdout)
}

// postRecords posts the lines to the editor API and prints how many records were created and updated.
func postRecords(ctx context.Context, base, token, knowledge string, lines []byte, stdout io.Writer) error {
	u := base + "/v1/knowledge/" + url.PathEscape(knowledge) + "/records"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(lines))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-ndjson")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the agent answered %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	_, err = fmt.Fprintln(stdout, strings.TrimSpace(string(body)))
	return err
}

// parseKnowledge checks knowledge import <agent> <knowledge>.
func parseKnowledge(o *options, args []string) (*options, error) {
	if len(args) != 3 || args[0] != "import" {
		return nil, errors.New("expected: knowledge import <agent> <knowledge>")
	}
	if o.caller == "" {
		return nil, errors.New("--caller is required: an editor's ServiceAccount")
	}
	o.command, o.agent, o.knowledge = commandKnowledge+" import", args[1], args[2]
	return o, nil
}
