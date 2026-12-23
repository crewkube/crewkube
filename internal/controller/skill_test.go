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

package controller

import (
	"errors"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
)

func testSkill() *crewkubev1alpha1.Skill {
	return &crewkubev1alpha1.Skill{
		Name: "incident-triage", Namespace: "shop",
		Spec: crewkubev1alpha1.SkillSpec{
			Description:  "Triage an incident.",
			Instructions: "Rate the severity with severity-scale.md.",
			Files:        map[string]string{"severity-scale.md": "critical: outage", "references/api.md": "GET /x"},
		},
	}
}

func TestCheckSkill(t *testing.T) {
	for name, tc := range map[string]struct {
		skill string
		files map[string]string
		want  string
	}{
		"valid":            {"incident-triage", map[string]string{"a.md": "x", "references/b.md": "y"}, ""},
		"uppercase name":   {"Incident", nil, "not a valid skill name"},
		"double hyphen":    {"a--b", nil, "not a valid skill name"},
		"name too long":    {strings.Repeat("a", 65), nil, "not a valid skill name"},
		"absolute path":    {"s", map[string]string{"/etc/x": ""}, "clean relative path"},
		"parent path":      {"s", map[string]string{"../x": ""}, "clean relative path"},
		"unclean path":     {"s", map[string]string{"a/../b": ""}, "clean relative path"},
		"SKILL.md as file": {"s", map[string]string{"SKILL.md": ""}, "generated"},
		"too large":        {"s", map[string]string{"big.md": strings.Repeat("x", 300<<10)}, "at most 262144"},
	} {
		t.Run(name, func(t *testing.T) {
			spec := &crewkubev1alpha1.SkillSpec{Description: "d", Instructions: "i", Files: tc.files}
			got := checkSkill(tc.skill, spec)
			if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSkillFilesAndDigest(t *testing.T) {
	s := testSkill()
	s.Spec.Files["scripts/run.sh"] = "echo"
	paths, files := skillFiles(s.Name, &s.Spec, true)
	if strings.Join(paths, ",") != "SKILL.md,references/api.md,severity-scale.md" {
		t.Errorf("paths without scripts: %v", paths)
	}
	if files["SKILL.md"] != "---\nname: incident-triage\ndescription: \"Triage an incident.\"\n---\n\nRate the severity with severity-scale.md." {
		t.Errorf("SKILL.md: %q", files["SKILL.md"])
	}
	d := skillDigest(s.Name, &s.Spec)
	s.Spec.Files["severity-scale.md"] = "critical: outage or data loss"
	if skillDigest(s.Name, &s.Spec) == d {
		t.Error("a changed file keeps the digest")
	}
}

func TestEffectiveSkills(t *testing.T) {
	a := testAgent()
	a.Spec.Skills = []crewkubev1alpha1.SkillRef{{Name: "incident-triage"}}
	skills := map[string]*crewkubev1alpha1.Skill{"incident-triage": testSkill()}
	e, err := effectiveConfig(a, testProvider(), &references{skills: skills}, "r")
	if err != nil {
		t.Fatal(err)
	}
	sk := e.agent.Skills[0]
	if sk.Path != protocol.SkillsPath+"/incident-triage" || len(sk.Files) != 3 || sk.Digest == "" {
		t.Errorf("skill config: %+v", sk)
	}
	if len(e.skillItems) != 3 || e.skillItems[1].Path != "incident-triage/references/api.md" || e.skillData[e.skillItems[1].Key] != "GET /x" {
		t.Errorf("mount items: %+v", e.skillItems)
	}
	objs, err := render(e, testCluster)
	if err != nil {
		t.Fatal(err)
	}
	pod := deployment(e, testCluster).Spec.Template.Spec
	if len(pod.Containers[1].VolumeMounts) != 2 || pod.Containers[1].VolumeMounts[1].MountPath != protocol.SkillsPath ||
		!pod.Containers[1].VolumeMounts[1].ReadOnly || len(pod.Containers[0].VolumeMounts) != 3 {
		t.Errorf("skills are mounted read-only into the runner only: gate %+v runner %+v",
			pod.Containers[0].VolumeMounts, pod.Containers[1].VolumeMounts)
	}
	if len(objs) == 0 {
		t.Fatal("nothing rendered")
	}

	changed := testSkill()
	changed.Spec.Instructions = "New steps."
	e2, _ := effectiveConfig(a, testProvider(), &references{skills: map[string]*crewkubev1alpha1.Skill{"incident-triage": changed}}, "r")
	if e2.digest == e.digest {
		t.Error("a changed skill must roll the agent out")
	}

	for name, tc := range map[string]struct {
		change func(*crewkubev1alpha1.Agent, *crewkubev1alpha1.Skill) map[string]*crewkubev1alpha1.Skill
		reason string
	}{
		"missing skill": {func(_ *crewkubev1alpha1.Agent, _ *crewkubev1alpha1.Skill) map[string]*crewkubev1alpha1.Skill {
			return nil
		}, "SkillNotFound"},
		"invalid skill": {func(_ *crewkubev1alpha1.Agent, s *crewkubev1alpha1.Skill) map[string]*crewkubev1alpha1.Skill {
			s.Spec.Files["../x"] = ""
			return map[string]*crewkubev1alpha1.Skill{s.Name: s}
		}, "SkillNotReady"},
		"required tool": {func(_ *crewkubev1alpha1.Agent, s *crewkubev1alpha1.Skill) map[string]*crewkubev1alpha1.Skill {
			s.Spec.Requires = &crewkubev1alpha1.SkillRequirements{Tools: []string{"summarizeLogs"}}
			return map[string]*crewkubev1alpha1.Skill{s.Name: s}
		}, "SkillToolMissing"},
		"scripts": {func(_ *crewkubev1alpha1.Agent, s *crewkubev1alpha1.Skill) map[string]*crewkubev1alpha1.Skill {
			s.Spec.Files["scripts/run.sh"] = "echo"
			return map[string]*crewkubev1alpha1.Skill{s.Name: s}
		}, "UnsupportedCapability"},
	} {
		t.Run(name, func(t *testing.T) {
			agent := testAgent()
			agent.Spec.Skills = []crewkubev1alpha1.SkillRef{{Name: "incident-triage"}}
			_, err := effectiveConfig(agent, testProvider(), &references{skills: tc.change(agent, testSkill())}, "r")
			var invalid *invalidSpec
			if !errors.As(err, &invalid) || invalid.reason != tc.reason {
				t.Errorf("got %v, want %s", err, tc.reason)
			}
			if tc.reason == "SkillToolMissing" && !strings.Contains(invalid.message, "summarizeLogs") {
				t.Errorf("the message names the tool: %s", invalid.message)
			}
		})
	}

	s := testSkill()
	s.Spec.Files["scripts/run.sh"] = "echo"
	a.Spec.Skills[0].IgnoreScripts = true
	e3, err := effectiveConfig(a, testProvider(), &references{skills: map[string]*crewkubev1alpha1.Skill{s.Name: s}}, "r")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range e3.skillItems {
		if strings.Contains(it.Path, "scripts/") {
			t.Errorf("ignoreScripts mounts no scripts: %s", it.Path)
		}
	}
}

const testOCIDigest = "sha256:0f3a000000000000000000000000000000000000000000000000000000000001"

// ociTestSkill is an OCI skill as the Skill reconciler reports it once fetched.
func ociTestSkill() *crewkubev1alpha1.Skill {
	return &crewkubev1alpha1.Skill{
		Name: "runbook", Namespace: "shop", Generation: 1,
		Spec: crewkubev1alpha1.SkillSpec{Source: &crewkubev1alpha1.SkillSource{OCI: crewkubev1alpha1.OCISkillSource{
			Reference: "registry.skills.svc:5000/team/runbook@" + testOCIDigest, PlainHTTP: true,
			PullSecretRef: &corev1.LocalObjectReference{Name: "pull"},
		}}},
		Status: crewkubev1alpha1.SkillStatus{
			ObservedGeneration: 1, Source: "oci", Description: "Follow the runbook.", Digest: testOCIDigest,
			Files: []string{"SKILL.md", "ref.md", "scripts/x.sh"}, Scripts: true,
			Conditions: []metav1.Condition{{Type: condReady, Status: metav1.ConditionTrue, Reason: condReady}},
		},
	}
}

func TestEffectiveOCISkills(t *testing.T) {
	a := testAgent()
	a.Spec.Skills = []crewkubev1alpha1.SkillRef{{Name: "incident-triage"}, {Name: "runbook", IgnoreScripts: true}}
	skills := map[string]*crewkubev1alpha1.Skill{"incident-triage": testSkill(), "runbook": ociTestSkill()}
	e, err := effectiveConfig(a, testProvider(), &references{skills: skills}, "r")
	if err != nil {
		t.Fatal(err)
	}
	sk := e.agent.Skills[1]
	if sk.Digest != testOCIDigest || sk.Description != "Follow the runbook." || !slices.Equal(sk.Files, []string{"SKILL.md", "ref.md"}) {
		t.Errorf("OCI skill config: %+v", sk)
	}
	pod := deployment(e, testCluster).Spec.Template.Spec
	if len(pod.InitContainers) != 1 {
		t.Fatalf("init containers: %+v", pod.InitContainers)
	}
	fetch := pod.InitContainers[0]
	args := strings.Join(fetch.Args, " ")
	if fetch.Image != testCluster.gateImage || !strings.Contains(args, `"ignoreScripts":true`) ||
		!strings.Contains(args, "/etc/crewkube/pull/pull/config.json") || !strings.Contains(args, "-inline-skills=/inline") {
		t.Errorf("fetch container: %s %s", fetch.Image, args)
	}
	vols := map[string]corev1.Volume{}
	for _, v := range pod.Volumes {
		vols[v.Name] = v
	}
	if vols["skills"].EmptyDir == nil || vols["inline-skills"].ConfigMap == nil || vols["pull-pull"].Secret == nil {
		t.Errorf("volumes: %+v", pod.Volumes)
	}
	for _, c := range pod.Containers {
		for _, m := range c.VolumeMounts {
			if m.Name == "pull-pull" {
				t.Errorf("container %s mounts the pull secret; only the init container may", c.Name)
			}
		}
	}

	notReady := ociTestSkill()
	notReady.Status.Conditions[0].Status, notReady.Status.Conditions[0].Message = metav1.ConditionFalse, "cannot fetch"
	_, err = effectiveConfig(a, testProvider(), &references{skills: map[string]*crewkubev1alpha1.Skill{
		"incident-triage": testSkill(), "runbook": notReady}}, "r")
	var invalid *invalidSpec
	if !errors.As(err, &invalid) || invalid.reason != "SkillNotReady" || !strings.Contains(invalid.message, "cannot fetch") {
		t.Errorf("a skill that is not ready: %v", err)
	}
	a.Spec.Skills[1].IgnoreScripts = false
	_, err = effectiveConfig(a, testProvider(), &references{skills: skills}, "r")
	if !errors.As(err, &invalid) || invalid.reason != "UnsupportedCapability" {
		t.Errorf("an OCI skill with scripts: %v", err)
	}
}
