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
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// fakeProbe stands in for a Redis server: a store whose URL names "open" lets its credential reach every key.
func fakeProbe(_ context.Context, s *crewkubev1alpha1.StateStore, password string) (string, string, bool) {
	if password != "store-password" {
		return "StoreAccessDenied", "wrong password", false
	}
	if strings.Contains(s.Spec.URL, "open") {
		return "StoreNotIsolated", "the credential can reach the key store-check", false
	}
	return "", "", strings.Contains(s.Spec.URL, "pgvector")
}

var _ = Describe("StateStores", func() {
	store := func(ns, name, url string) *crewkubev1alpha1.StateStore {
		return &crewkubev1alpha1.StateStore{Namespace: ns, Name: name,
			Spec: crewkubev1alpha1.StateStoreSpec{Type: crewkubev1alpha1.StateStoreRedis, URL: url,
				CredentialRef: crewkubev1alpha1.SecretKeyRef{Name: "redis", Key: "password"},
				Serves:        []crewkubev1alpha1.StatePurpose{crewkubev1alpha1.PurposeSessions}}}
	}
	secret := func(ns, usableBy string) *corev1.Secret {
		return &corev1.Secret{Namespace: ns, Name: "redis",
			Annotations: map[string]string{annotationUsableBy: usableBy},
			StringData:  map[string]string{"password": "store-password"}}
	}
	ready := func(ns, name string) func() string {
		return func() string {
			var s crewkubev1alpha1.StateStore
			if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &s); err != nil {
				return err.Error()
			}
			c := meta.FindStatusCondition(s.Status.Conditions, condReady)
			if c == nil || c.ObservedGeneration != s.Generation {
				return ""
			}
			return string(c.Status) + "/" + c.Reason
		}
	}

	It("is ready when isolated, and not when its credential reaches other keys or is not usable", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, secret(ns, "statestore/first,statestore/open"))).To(Succeed())
		Expect(k8sClient.Create(ctx, store(ns, "first", "redis://redis.data.svc:6379"))).To(Succeed())
		Eventually(ready(ns, "first")).Should(Equal("True/Ready"))

		empty := store(ns, "empty", "redis://redis.data.svc:6379")
		empty.Spec.Serves = []crewkubev1alpha1.StatePurpose{}
		Expect(k8sClient.Create(ctx, empty)).NotTo(Succeed(), "serves needs at least one purpose")

		other := newNamespace()
		Expect(k8sClient.Create(ctx, secret(other, "statestore/open"))).To(Succeed())
		Expect(k8sClient.Create(ctx, store(other, "open", "redis://open.data.svc:6379"))).To(Succeed())
		Eventually(ready(other, "open")).Should(Equal("False/StoreNotIsolated"))

		Expect(k8sClient.Create(ctx, store(other, "stranger", "redis://redis.data.svc:6379"))).To(Succeed())
		Eventually(ready(other, "stranger")).Should(Equal("False/StoreConflict"))
		Expect(k8sClient.Delete(ctx, store(other, "open", ""))).To(Succeed())
		Eventually(ready(other, "stranger")).Should(Equal("False/" + reasonSecretNotUsable))
	})

	It("admits an s3 store only for artifacts, with an access key and a bucket", func() {
		ns := newNamespace()
		s3 := func(change func(*crewkubev1alpha1.StateStoreSpec)) *crewkubev1alpha1.StateStore {
			s := store(ns, "files", "https://s3.example.com/agents")
			s.Spec.Type, s.Spec.Username, s.Spec.PresignedURLs = crewkubev1alpha1.StateStoreS3, "AKIA", true
			s.Spec.Serves = []crewkubev1alpha1.StatePurpose{crewkubev1alpha1.PurposeArtifacts}
			change(&s.Spec)
			return s
		}
		Expect(k8sClient.Create(ctx, s3(func(*crewkubev1alpha1.StateStoreSpec) {}))).To(Succeed())
		for why, change := range map[string]func(*crewkubev1alpha1.StateStoreSpec){
			"no bucket":     func(s *crewkubev1alpha1.StateStoreSpec) { s.URL = "https://s3.example.com" },
			"no access key": func(s *crewkubev1alpha1.StateStoreSpec) { s.Username = "" },
			"more purposes": func(s *crewkubev1alpha1.StateStoreSpec) {
				s.Serves = append(s.Serves, crewkubev1alpha1.PurposeRuns)
			},
			"artifacts on redis": func(s *crewkubev1alpha1.StateStoreSpec) {
				s.Type, s.URL, s.PresignedURLs = crewkubev1alpha1.StateStoreRedis, "redis://redis.data.svc:6379", false
			},
			"presigned on redis": func(s *crewkubev1alpha1.StateStoreSpec) {
				s.Type, s.URL, s.Serves = crewkubev1alpha1.StateStoreRedis, "redis://redis.data.svc:6379",
					[]crewkubev1alpha1.StatePurpose{crewkubev1alpha1.PurposeSessions}
			},
		} {
			Expect(k8sClient.Create(ctx, s3(change))).NotTo(Succeed(), why)
		}
	})

	It("checks an unreachable store again soon: its server may only be starting", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, secret(ns, "statestore/down"))).To(Succeed())
		Expect(k8sClient.Create(ctx, store(ns, "down", "redis://down.data.svc:6379"))).To(Succeed())
		r := &StateStoreReconciler{Client: k8sClient, APIReader: k8sClient,
			Probe: func(context.Context, *crewkubev1alpha1.StateStore, string) (string, string, bool) {
				return reasonStoreUnreachable, "connection refused", false
			}}
		// The running manager updates the same status, so a call may meet a conflict.
		Eventually(func() (time.Duration, error) {
			res, err := r.Reconcile(ctx, ctrl.Request{Namespace: ns, Name: "down"})
			return res.RequeueAfter, err
		}).Should(Equal(storeRetry))
	})

	It("lets the older store keep a purpose; the newer one reports StoreConflict until the older one goes", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, secret(ns, "statestore/a,statestore/b"))).To(Succeed())
		Expect(k8sClient.Create(ctx, store(ns, "b", "redis://b.data.svc:6379"))).To(Succeed())
		Eventually(ready(ns, "b")).Should(Equal("True/Ready"))
		time.Sleep(time.Second) // creation timestamps have a resolution of one second
		Expect(k8sClient.Create(ctx, store(ns, "a", "redis://a.data.svc:6379"))).To(Succeed())
		Eventually(ready(ns, "a")).Should(Equal("False/StoreConflict"))
		Consistently(ready(ns, "b"), 2*time.Second).Should(Equal("True/Ready"))

		var a crewkubev1alpha1.StateStore
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "a"}, &a)).To(Succeed())
		Expect(a.Status.Serves).To(BeEmpty())
		Expect(meta.FindStatusCondition(a.Status.Conditions, condReady).Message).To(ContainSubstring("served by StateStore b"))

		Expect(k8sClient.Delete(ctx, store(ns, "b", ""))).To(Succeed())
		Eventually(ready(ns, "a")).Should(Equal("True/Ready"))
	})
})
