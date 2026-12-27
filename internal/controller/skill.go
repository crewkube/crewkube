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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/oci"
)

const (
	maxInlineSkill = 256 << 10 // 0001 §5: inline skills stay small, like every Kubernetes object
	skillFile      = "SKILL.md"
	scriptsDir     = "scripts/"
)

// Agent Skills names: lowercase letters, digits, and single hyphens, at most 64 characters.
var skillName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// checkSkill returns why a skill is invalid, or "".
func checkSkill(name string, spec *crewkubev1alpha1.SkillSpec) string {
	if len(name) > 64 || !skillName.MatchString(name) {
		return fmt.Sprintf("the name %q is not a valid skill name: lowercase letters, digits, and single hyphens, at most 64 characters", name)
	}
	size := len(spec.Description) + len(spec.Instructions)
	for _, p := range slices.Sorted(maps.Keys(spec.Files)) {
		clean := path.Clean(p)
		if p == "" || clean != p || path.IsAbs(p) || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasSuffix(p, "/") {
			return fmt.Sprintf("the file %q needs a clean relative path", p)
		}
		if p == skillFile {
			return "SKILL.md is generated from description and instructions; it cannot be a file"
		}
		size += len(p) + len(spec.Files[p])
	}
	if size > maxInlineSkill {
		return fmt.Sprintf("the skill has %d bytes; an inline skill has at most %d", size, maxInlineSkill)
	}
	return ""
}

func hasScripts(spec *crewkubev1alpha1.SkillSpec) bool {
	for p := range spec.Files {
		if strings.HasPrefix(p, scriptsDir) {
			return true
		}
	}
	return false
}

// skillMarkdown is the skill's SKILL.md: frontmatter (the description quoted as JSON, which is valid YAML) and instructions.
func skillMarkdown(name string, spec *crewkubev1alpha1.SkillSpec) string {
	desc, _ := json.Marshal(spec.Description)
	return fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n%s", name, desc, spec.Instructions)
}

// skillFiles returns the skill's files by relative path, SKILL.md first, without scripts when ignoreScripts.
func skillFiles(name string, spec *crewkubev1alpha1.SkillSpec, ignoreScripts bool) ([]string, map[string]string) {
	files := map[string]string{skillFile: skillMarkdown(name, spec)}
	paths := []string{skillFile}
	for _, p := range slices.Sorted(maps.Keys(spec.Files)) {
		if ignoreScripts && strings.HasPrefix(p, scriptsDir) {
			continue
		}
		files[p] = spec.Files[p]
		paths = append(paths, p)
	}
	return paths, files
}

// skillDigest identifies a skill's content.
func skillDigest(name string, spec *crewkubev1alpha1.SkillSpec) string {
	paths, files := skillFiles(name, spec, false)
	sum := sha256.New()
	for _, p := range paths {
		_, _ = fmt.Fprintf(sum, "%d:%s%d:%s", len(p), p, len(files[p]), files[p])
	}
	return hex.EncodeToString(sum.Sum(nil))[:12]
}

// SkillReconciler validates Skills and reports their content and users.
type SkillReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	// APIReader reads pull secrets uncached: the operator caches only Secrets' metadata.
	APIReader client.Reader
	// HTTP fetches OCI skills; nil means a client with a 30 s timeout.
	HTTP *http.Client
	// fetched holds the content summary of every OCI skill fetched, by manifest digest: a
	// digest names immutable content, so it is fetched once per operator process.
	fetched sync.Map
}

// ociSkill is what the operator learned from an OCI skill's artifact.
type ociSkill struct {
	description string
	files       []string // SKILL.md first
	scripts     bool
}

// +kubebuilder:rbac:groups=crewkube.com,resources=skills,verbs=get;list;watch
// +kubebuilder:rbac:groups=crewkube.com,resources=skills/status,verbs=get;update;patch

// Reconcile publishes the skill's readiness, digest, files, scripts flag, and users.
func (r *SkillReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var s crewkubev1alpha1.Skill
	if err := r.Get(ctx, req.NamespacedName, &s); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	var agents crewkubev1alpha1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(s.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	var users int32
	for _, a := range agents.Items {
		if slices.ContainsFunc(a.Spec.Skills, func(ref crewkubev1alpha1.SkillRef) bool { return ref.Name == s.Name }) {
			users++
		}
	}
	st := &s.Status
	st.ObservedGeneration, st.Source, st.UsedBy = s.Generation, "inline", users
	cond := metav1.Condition{Type: condReady, Status: metav1.ConditionTrue, Reason: condReady,
		Message: "the skill is valid", ObservedGeneration: s.Generation}
	var result ctrl.Result
	switch {
	case s.Spec.Source != nil:
		st.Source = "oci"
		info, reason, problem, err := r.checkOCI(ctx, &s)
		if err != nil {
			return ctrl.Result{}, err
		}
		if reason != "" {
			cond.Status, cond.Reason, cond.Message = metav1.ConditionFalse, reason, problem
			st.Description, st.Digest, st.Files, st.Scripts = "", "", nil, false
			if reason == reasonPullFailed { // the registry may come back; a configuration problem waits for a change
				result.RequeueAfter = time.Minute
			}
			break
		}
		st.Description, st.Digest, st.Files, st.Scripts = info.description, s.Spec.Source.OCI.Reference[strings.LastIndex(
			s.Spec.Source.OCI.Reference, "@")+1:], info.files, info.scripts
	default:
		if problem := checkSkill(s.Name, &s.Spec); problem != "" {
			cond.Status, cond.Reason, cond.Message = metav1.ConditionFalse, reasonInvalidSkill, problem
			st.Description, st.Digest, st.Files, st.Scripts = "", "", nil, false
			break
		}
		st.Description = s.Spec.Description
		st.Digest = skillDigest(s.Name, &s.Spec)
		st.Files, _ = skillFiles(s.Name, &s.Spec, false)
		st.Scripts = hasScripts(&s.Spec)
	}
	meta.SetStatusCondition(&st.Conditions, cond)
	return result, r.Status().Update(ctx, &s)
}

const (
	reasonPullFailed       = "PullFailed"
	reasonInvalidSkill     = "InvalidSkill"
	reasonSecretNotFound   = "SecretNotFound"
	reasonSecretNotUsable  = "SecretNotUsable"
	reasonSecretKeyMissing = "SecretKeyMissing"
)

const reasonInvalidArtifact = "InvalidArtifact"

// ociClient checks an OCI artifact before it is fetched: its registry is inside the cluster and its pull
// secret, if any, allows user (such as skill/<name>). It answers a client for the registry and the
// parsed reference, else a condition reason and message for a problem, or an error to retry.
func ociClient(ctx context.Context, reader client.Reader, hc *http.Client, namespace string, src *crewkubev1alpha1.OCIArtifact,
	user string) (*oci.Client, oci.Reference, string, string, error) {
	ref, err := oci.ParseReference(src.Reference)
	if err != nil {
		return nil, ref, reasonInvalidArtifact, err.Error(), nil
	}
	if !inCluster("http://" + ref.Registry) {
		return nil, ref, "EgressGatewayRequired", fmt.Sprintf(
			"registry %s is outside the cluster; agent Pods reach only registries inside it (a Service, such as a "+
				"pull-through mirror) until the egress gateway (v0.4)", ref.Registry), nil
	}
	c := &oci.Client{HTTP: hc, PlainHTTP: src.PlainHTTP}
	if c.HTTP == nil {
		c.HTTP = &http.Client{Timeout: 30 * time.Second}
	}
	if src.PullSecretRef != nil {
		var secret corev1.Secret
		err := reader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: src.PullSecretRef.Name}, &secret)
		if apierrors.IsNotFound(err) {
			return nil, ref, reasonSecretNotFound, fmt.Sprintf("Secret %s does not exist", src.PullSecretRef.Name), nil
		}
		if err != nil {
			return nil, ref, "", "", err
		}
		if !usableBy(&metav1.PartialObjectMetadata{ObjectMeta: secret.ObjectMeta}, user) {
			return nil, ref, reasonSecretNotUsable, fmt.Sprintf("Secret %s does not allow %s: its %s annotation must list %s",
				secret.Name, user, annotationUsableBy, user), nil
		}
		if c.Username, c.Password, err = oci.Credentials(secret.Data[corev1.DockerConfigJsonKey], ref.Registry); err != nil {
			return nil, ref, reasonSecretNotUsable, fmt.Sprintf("Secret %s: %v", secret.Name, err), nil
		}
	}
	return c, ref, "", "", nil
}

// checkOCI resolves an OCI skill: its registry is inside the cluster, its pull secret allows the
// Skill, and the artifact is a valid skill with the pinned digest. It answers a condition reason
// and message for a problem, or an error to retry.
func (r *SkillReconciler) checkOCI(ctx context.Context, s *crewkubev1alpha1.Skill) (*ociSkill, string, string, error) {
	src := s.Spec.Source.OCI
	if len(s.Name) > 64 || !skillName.MatchString(s.Name) {
		return nil, reasonInvalidSkill, fmt.Sprintf("the name %q is not a valid skill name", s.Name), nil
	}
	c, ref, reason, problem, err := ociClient(ctx, r.APIReader, r.HTTP, s.Namespace, &src, "skill/"+s.Name)
	if c == nil {
		if reason == reasonInvalidArtifact {
			reason = reasonInvalidSkill
		}
		return nil, reason, problem, err
	}
	if v, ok := r.fetched.Load(ref.Digest); ok {
		return v.(*ociSkill), "", "", nil
	}
	files, err := c.Fetch(ctx, ref, oci.SkillFile)
	if err != nil {
		return nil, reasonPullFailed, fmt.Sprintf("cannot fetch %s: %v", src.Reference, err), nil
	}
	name, description, err := oci.Frontmatter(files[oci.SkillFile])
	if err != nil {
		return nil, reasonInvalidSkill, err.Error(), nil
	}
	if name != "" && name != s.Name {
		return nil, reasonInvalidSkill, fmt.Sprintf("SKILL.md names the skill %q; the Skill is %s", name, s.Name), nil
	}
	info := &ociSkill{description: description, files: []string{oci.SkillFile}}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		if p != oci.SkillFile {
			info.files = append(info.files, p)
			info.scripts = info.scripts || strings.HasPrefix(p, scriptsDir)
		}
	}
	r.fetched.Store(ref.Digest, info)
	return info, "", "", nil
}

// SetupWithManager watches Skills, Agents for the user count, and Secrets for pull secrets.
func (r *SkillReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&crewkubev1alpha1.Skill{}).
		Watches(&crewkubev1alpha1.Agent{}, handler.EnqueueRequestsFromMapFunc(r.skillsOfNamespace)).
		Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(r.skillsOfNamespace), builder.OnlyMetadata).
		Named("skill").
		Complete(r)
}

// skillsOfNamespace enqueues every Skill of an Agent's namespace: an Agent that stopped using a
// skill no longer names it, so its references alone cannot say which counts changed.
func (r *SkillReconciler) skillsOfNamespace(ctx context.Context, o client.Object) []reconcile.Request {
	var skills crewkubev1alpha1.SkillList
	if err := r.List(ctx, &skills, client.InNamespace(o.GetNamespace())); err != nil {
		logf.FromContext(ctx).Error(err, "listing skills for an Agent")
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(skills.Items))
	for i := range skills.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&skills.Items[i])})
	}
	return reqs
}
