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
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"net"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/cel-go/cel"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// Guardrails (0001 §3): checks of an interface's input and output that the gate enforces for every
// runner. Built-in checks look at every string of the JSON value; CEL rules at the whole value.

const (
	actionBlock   = "block"
	actionRedact  = "redact"
	actionFlag    = "flag"
	checkSize     = "size"
	checkCEL      = "cel"
	checkDenylist = "denylist"
)

// detector finds one type of content in a string; valid, if set, confirms a match (checksums).
type detector struct {
	typ   string
	re    *regexp.Regexp
	valid func(string) bool
}

func secret(re *regexp.Regexp) detector { return detector{typ: "secret", re: re} }

// secretDetectors match credentials by their fixed shapes; no entropy guessing.
var secretDetectors = []detector{
	secret(regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`)),
	secret(regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)),                                   // AWS access key ID
	secret(regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`)),                                       // Google API key
	secret(regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{36,}\b`)),                                  // GitHub token
	secret(regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{22,}\b`)),                                // GitHub fine-grained token
	secret(regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}\b`)),                                    // GitLab token
	secret(regexp.MustCompile(`\bsk-(?:ant-|proj-)?[A-Za-z0-9_-]{20,}\b`)),                        // OpenAI, Anthropic key
	secret(regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}\b`)),                                // Slack token
	secret(regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`)), // JWT
}

// piiDetectors by type (the key); card numbers need the Luhn check, IBANs their mod-97 checksum.
var piiDetectors = map[string]detector{
	"email": {"", regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`), nil},
	// International (+) numbers, or an area code in parentheses; plain digit groups such as dates are not phones.
	"phone": {"", regexp.MustCompile(`\+\d{1,3}(?:[ .-]?\(?\d{1,4}\)?){2,5}\d|\(\d{2,4}\)[ .-]?\d{3,4}[ .-]?\d{3,5}`), nil},
	"iban":  {"", regexp.MustCompile(`\b[A-Z]{2}\d{2}(?: ?[A-Z0-9]{4}){2,7}(?: ?[A-Z0-9]{1,3})?\b`), validIBAN},
	"card":  {"", regexp.MustCompile(`\b\d(?:[ -]?\d){12,18}\b`), luhn},
	"ip": {"", regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b|[0-9A-Fa-f]{0,4}(?::[0-9A-Fa-f]{0,4}){2,7}`),
		func(s string) bool { return net.ParseIP(s) != nil }},
}

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

func luhn(s string) bool {
	d := digits(s)
	sum := 0
	for i := range len(d) {
		n := int(d[len(d)-1-i] - '0')
		if i%2 == 1 {
			if n *= 2; n > 9 {
				n -= 9
			}
		}
		sum += n
	}
	return len(d) >= 13 && sum%10 == 0
}

func validIBAN(s string) bool {
	s = strings.ReplaceAll(s, " ", "")
	if len(s) < 15 || len(s) > 34 {
		return false
	}
	var b strings.Builder
	for _, r := range s[4:] + s[:4] {
		if r >= 'A' && r <= 'Z' {
			fmt.Fprintf(&b, "%d", r-'A'+10)
		} else {
			b.WriteRune(r)
		}
	}
	n, ok := new(big.Int).SetString(b.String(), 10)
	return ok && new(big.Int).Mod(n, big.NewInt(97)).Int64() == 1
}

// guard is one compiled guardrail.
type guard struct {
	name      string // the check, or cel
	action    string
	detectors []detector
	maxBytes  int
	maxLength int
	program   cel.Program
	target    string // a guard agent's "agent/interface/version", the key of File.Guards
}

// guards are an interface's compiled guardrails per point.
type guards struct{ input, output, toolResults []guard }

// GuardKey is how a guardrail names its guard agent in File.Guards: "agent/interface/version".
func GuardKey(r crewkubev1alpha1.Guardrail) string {
	name, version := r.Interface, r.Version
	if name == "" {
		name = "check"
	}
	if version == "" {
		version = "v1"
	}
	return r.Agent + "/" + name + "/" + version
}

// askGuard asks a guard agent about a value; it answers whether the guard allows it, and why not.
type askGuard func(target string, value json.RawMessage) (allow bool, reason string)

var celEnv, _ = cel.NewEnv(cel.Variable("self", cel.DynType))

// compileGuardrails checks and compiles guardrails; the operator uses it to refuse invalid ones.
func compileGuardrails(g *crewkubev1alpha1.Guardrails) (*guards, error) {
	if g == nil {
		return nil, nil
	}
	compile := func(point string, list []crewkubev1alpha1.Guardrail) ([]guard, error) {
		out := make([]guard, 0, len(list))
		for i, r := range list {
			c := guard{name: r.Check, action: r.Action}
			if c.action == "" {
				c.action = actionBlock
			}
			if r.Agent != "" {
				if c.action == actionRedact {
					return nil, fmt.Errorf("%s guardrail %d: a guard agent blocks or flags, it cannot redact", point, i+1)
				}
				c.name, c.target = "agent/"+r.Agent, GuardKey(r)
				out = append(out, c)
				continue
			}
			switch r.Check {
			case "secrets":
				c.detectors = secretDetectors
			case "pii":
				types := r.Types
				if len(types) == 0 {
					types = slices.Sorted(maps.Keys(piiDetectors))
				}
				for _, t := range types {
					d, ok := piiDetectors[t]
					if !ok {
						return nil, fmt.Errorf("%s guardrail %d: unknown pii type %q", point, i+1, t)
					}
					d.typ = t
					c.detectors = append(c.detectors, d)
				}
			case checkSize:
				if r.MaxBytes != nil {
					c.maxBytes = int(*r.MaxBytes)
				}
				if r.MaxLength != nil {
					c.maxLength = int(*r.MaxLength)
				}
			case checkDenylist:
				if len(r.Words) > 0 {
					quoted := make([]string, len(r.Words))
					for j, w := range r.Words {
						quoted[j] = regexp.QuoteMeta(w)
					}
					c.detectors = append(c.detectors, detector{typ: checkDenylist,
						re: regexp.MustCompile(`(?i)\b(?:` + strings.Join(quoted, "|") + `)\b`)})
				}
				for _, p := range r.Patterns {
					re, err := regexp.Compile(p)
					if err != nil {
						return nil, fmt.Errorf("%s guardrail %d: pattern %q: %w", point, i+1, p, err)
					}
					c.detectors = append(c.detectors, detector{typ: checkDenylist, re: re})
				}
			case "":
				c.name = checkCEL
				ast, iss := celEnv.Compile(r.CEL)
				if iss.Err() != nil {
					return nil, fmt.Errorf("%s guardrail %d: %w", point, i+1, iss.Err())
				}
				prg, err := celEnv.Program(ast)
				if err != nil {
					return nil, fmt.Errorf("%s guardrail %d: %w", point, i+1, err)
				}
				c.program = prg
			default:
				return nil, fmt.Errorf("%s guardrail %d: unknown check %q", point, i+1, r.Check)
			}
			if c.action == actionRedact && c.detectors == nil {
				return nil, fmt.Errorf("%s guardrail %d: redact works only with the secrets, pii, and denylist checks", point, i+1)
			}
			out = append(out, c)
		}
		return out, nil
	}
	in, err := compile("input", g.Input)
	if err != nil {
		return nil, err
	}
	out, err := compile("output", g.Output)
	if err != nil {
		return nil, err
	}
	results, err := compile("toolResults", g.ToolResults)
	if err != nil {
		return nil, err
	}
	return &guards{input: in, output: out, toolResults: results}, nil
}

// CheckGuardrails reports why an interface's guardrails are invalid, if they are.
func CheckGuardrails(g *crewkubev1alpha1.Guardrails) error {
	_, err := compileGuardrails(g)
	return err
}

// mapStrings applies f to every string value of a decoded JSON value.
func mapStrings(v any, f func(string) string) any {
	switch t := v.(type) {
	case string:
		return f(t)
	case map[string]any:
		for k, e := range t {
			t[k] = mapStrings(e, f)
		}
	case []any:
		for i, e := range t {
			t[i] = mapStrings(e, f)
		}
	}
	return v
}

// matches reports whether the detector finds valid content in s, and s with each such match redacted.
func (d detector) redact(s string) (string, bool) {
	found := false
	out := d.re.ReplaceAllStringFunc(s, func(m string) string {
		if d.valid != nil && !d.valid(m) {
			return m
		}
		found = true
		return "[REDACTED:" + d.typ + "]"
	})
	return out, found
}

// apply runs guardrails on a JSON value in order. It answers the value, redacted where a guardrail
// says so, the first guardrail that blocks (empty if none; with a guard's reason after a colon), and
// the decisions as "<check>:<action>", never the matched content. ask calls guard agents.
func apply(list []guard, value json.RawMessage, ask askGuard) (json.RawMessage, string, []string) {
	if len(list) == 0 {
		return value, "", nil
	}
	var v any
	if json.Unmarshal(value, &v) != nil {
		return value, "", nil // the schema check before has already refused anything else
	}
	var decisions []string
	changed := false
	for _, g := range list {
		hit, reason := false, ""
		switch {
		case g.target != "":
			current, _ := json.Marshal(v) // what the guard sees includes earlier redactions
			var allow bool
			allow, reason = ask(g.target, current)
			hit = !allow
		case g.program != nil:
			out, _, err := g.program.Eval(map[string]any{"self": v})
			ok, _ := out.Value().(bool)
			hit = err != nil || !ok
		case g.name == checkSize:
			if g.maxBytes > 0 {
				b, _ := json.Marshal(v)
				hit = len(b) > g.maxBytes
			}
			if g.maxLength > 0 {
				mapStrings(v, func(s string) string {
					hit = hit || utf8.RuneCountInString(s) > g.maxLength
					return s
				})
			}
		default:
			v = mapStrings(v, func(s string) string {
				for _, d := range g.detectors {
					redacted, found := d.redact(s)
					if found {
						hit = true
						if g.action == actionRedact {
							s = redacted
						}
					}
				}
				return s
			})
		}
		if !hit {
			continue
		}
		decisions = append(decisions, g.name+":"+g.action)
		switch g.action {
		case actionBlock:
			if reason != "" {
				return value, g.name + ": " + reason, decisions
			}
			return value, g.name, decisions
		case actionRedact:
			changed = true
		}
	}
	if changed {
		value, _ = json.Marshal(v)
	}
	return value, "", decisions
}
