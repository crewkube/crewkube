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
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/minio/minio-go/v7"
	"github.com/redis/go-redis/v9"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
)

// storeCheckEvery is how often the operator checks a StateStore again, so a credential widened later is
// noticed (0001 §14.2 D9).
const storeCheckEvery = 10 * time.Minute

// storeRetry is how soon an unreachable store is checked again: it may only be starting.
const storeRetry = 15 * time.Second

const (
	reasonStoreUnreachable  = "StoreUnreachable"
	reasonStoreAccessDenied = "StoreAccessDenied"
	reasonStoreNotIsolated  = "StoreNotIsolated"
	reasonInvalidURL        = "InvalidURL"
	reasonStoreUnsuitable   = "StoreUnsuitable"
)

// StoreProbe connects to a store with its password and returns why it cannot hold the namespace's state,
// or empty reason when it can, and whether it can hold vectors.
type StoreProbe func(ctx context.Context, s *crewkubev1alpha1.StateStore, password string) (reason, msg string, vector bool)

// StateStoreReconciler checks each StateStore: its credential, that no older store of the namespace claims
// its purposes, and, by connecting, that the store is reachable and isolated to the namespace (0003 §4).
type StateStoreReconciler struct {
	client.Client
	// APIReader reads Secrets uncached: the operator caches only their metadata.
	APIReader client.Reader
	// Probe checks the store itself; nil means ProbeRedis or ProbePostgres, by the store's type.
	Probe StoreProbe
}

// +kubebuilder:rbac:groups=crewkube.com,resources=statestores,verbs=get;list;watch
// +kubebuilder:rbac:groups=crewkube.com,resources=statestores/status,verbs=get;update;patch

// Reconcile checks one StateStore and checks it again after storeCheckEvery.
func (r *StateStoreReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var s crewkubev1alpha1.StateStore
	if err := r.Get(ctx, req.NamespacedName, &s); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	var stores crewkubev1alpha1.StateStoreList
	if err := r.List(ctx, &stores, client.InNamespace(s.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	serves, reason, msg := claimed(&s, stores.Items)
	var vector bool
	if reason == "" {
		var err error
		if reason, msg, vector, err = r.check(ctx, &s); err != nil {
			return ctrl.Result{}, err
		}
	}
	scope := "keys under crewkube:" + s.Namespace + ":"
	switch s.Spec.Type {
	case crewkubev1alpha1.StateStorePostgreSQL:
		scope = "schema " + gate.PostgresSchema(s.Namespace)
	case crewkubev1alpha1.StateStoreS3:
		scope = "objects under " + s.Namespace + "/"
	}
	ready := metav1.Condition{Type: condReady, Status: metav1.ConditionTrue, Reason: condReady,
		Message: "reachable and isolated to " + scope, ObservedGeneration: s.Generation}
	if reason != "" {
		ready.Status, ready.Reason, ready.Message = metav1.ConditionFalse, reason, msg
	}

	status := s.Status.DeepCopy()
	status.ObservedGeneration, status.Serves, status.LastChecked = s.Generation, serves, &metav1.Time{Time: time.Now()}
	status.VectorSearch = vector
	meta.SetStatusCondition(&status.Conditions, ready)
	s.Status = *status
	if err := r.Status().Update(ctx, &s); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if reason == reasonStoreUnreachable {
		return ctrl.Result{RequeueAfter: storeRetry}, nil
	}
	return ctrl.Result{RequeueAfter: storeCheckEvery}, nil
}

// claimed returns the purposes s holds, and StoreConflict when an older StateStore of the namespace claims
// one of them: the older one keeps it, so nothing switches silently.
func claimed(s *crewkubev1alpha1.StateStore, stores []crewkubev1alpha1.StateStore) (serves []crewkubev1alpha1.StatePurpose, reason, msg string) {
	older := func(o *crewkubev1alpha1.StateStore) bool {
		if !o.CreationTimestamp.Equal(&s.CreationTimestamp) {
			return o.CreationTimestamp.Before(&s.CreationTimestamp)
		}
		return o.Name < s.Name
	}
	var conflicts []string
	for _, p := range s.Spec.Serves {
		i := slices.IndexFunc(stores, func(o crewkubev1alpha1.StateStore) bool {
			return o.Name != s.Name && o.DeletionTimestamp == nil && older(&o) && slices.Contains(o.Spec.Serves, p)
		})
		if i >= 0 {
			conflicts = append(conflicts, fmt.Sprintf("%s is served by StateStore %s", p, stores[i].Name))
			continue
		}
		serves = append(serves, p)
	}
	if len(conflicts) > 0 {
		return serves, "StoreConflict", strings.Join(conflicts, "; ") + ", which is older"
	}
	return serves, "", ""
}

// check reads the store's credential and probes the store with it.
func (r *StateStoreReconciler) check(ctx context.Context, s *crewkubev1alpha1.StateStore) (reason, msg string, vector bool, err error) {
	ref := s.Spec.CredentialRef
	var secret corev1.Secret
	err = r.APIReader.Get(ctx, types.NamespacedName{Namespace: s.Namespace, Name: ref.Name}, &secret)
	if apierrors.IsNotFound(err) {
		return reasonSecretNotFound, fmt.Sprintf("Secret %s does not exist", ref.Name), false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	if !usableBy(&metav1.PartialObjectMetadata{ObjectMeta: secret.ObjectMeta}, "statestore/"+s.Name) {
		return reasonSecretNotUsable, fmt.Sprintf("Secret %s does not allow this StateStore: its %s annotation must list statestore/%s",
			ref.Name, annotationUsableBy, s.Name), false, nil
	}
	password, ok := secret.Data[ref.Key]
	if !ok {
		return reasonSecretKeyMissing, fmt.Sprintf("Secret %s has no key %s", ref.Name, ref.Key), false, nil
	}
	probe := r.Probe
	switch {
	case probe != nil:
	case s.Spec.Type == crewkubev1alpha1.StateStorePostgreSQL:
		probe = ProbePostgres
	case s.Spec.Type == crewkubev1alpha1.StateStoreS3:
		probe = ProbeS3
	default:
		probe = ProbeRedis
	}
	reason, msg, vector = probe(ctx, s, string(password))
	return reason, msg, vector, nil
}

// ProbeRedis checks that the credential can write under crewkube:<namespace>: and is refused everywhere
// else: a key just outside the prefix (which also catches a pattern without the closing colon), a key
// outside crewkube:, and KEYS and SCAN, whose results no key pattern limits.
func ProbeRedis(ctx context.Context, s *crewkubev1alpha1.StateStore, password string) (reason, msg string, vector bool) {
	opts, err := redis.ParseURL(s.Spec.URL)
	if err != nil {
		return reasonInvalidURL, err.Error(), false
	}
	opts.Username, opts.Password = s.Spec.Username, password
	opts.DialTimeout, opts.ReadTimeout, opts.WriteTimeout = 5*time.Second, 5*time.Second, 5*time.Second
	opts.MaxRetries, opts.DisableIdentity = -1, true
	c := redis.NewClient(opts)
	defer func() { _ = c.Close() }()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	own := "crewkube:" + s.Namespace + ":store-check"
	if err := c.Set(ctx, own, "ok", time.Minute).Err(); err != nil {
		if isNoPerm(err) || strings.Contains(err.Error(), "WRONGPASS") || strings.Contains(err.Error(), "NOAUTH") {
			return reasonStoreAccessDenied, "the credential cannot write keys under crewkube:" + s.Namespace + ": " + err.Error(), false
		}
		return reasonStoreUnreachable, err.Error(), false
	}
	outside := []string{"crewkube:" + s.Namespace + "-:store-check", "store-check"}
	for _, key := range outside {
		if !isNoPerm(c.Get(ctx, key).Err()) || !isNoPerm(c.Set(ctx, key, "x", time.Minute).Err()) {
			return reasonStoreNotIsolated, fmt.Sprintf("the credential can reach the key %s; it must reach only keys under crewkube:%s:", key, s.Namespace), false
		}
	}
	if !isNoPerm(c.Keys(ctx, "crewkube:*").Err()) || !isNoPerm(c.Scan(ctx, 0, "crewkube:*", 1).Err()) {
		return reasonStoreNotIsolated, "the credential may run KEYS or SCAN, which list the keys of every namespace", false
	}
	return probeQueryEngine(ctx, c, s)
}

// probeQueryEngine checks the Query Engine, which memory on Redis needs: the credential may search its
// own indexes, and may not run the commands that see past its prefix: FT._LIST names every namespace's
// indexes, the FT.DICT* dictionaries and FT.CONFIG are shared by all (0001 §14.6 D11). vector reports
// a usable Query Engine.
func probeQueryEngine(ctx context.Context, c *redis.Client, s *crewkubev1alpha1.StateStore) (reason, msg string, vector bool) {
	memory := slices.Contains(s.Spec.Serves, crewkubev1alpha1.PurposeMemory)
	unknown := func(err error) bool {
		return err != nil && strings.Contains(strings.ToLower(err.Error()), "unknown command")
	}
	err := c.Do(ctx, "FT.INFO", "crewkube:"+s.Namespace+":index:store-check").Err()
	switch {
	case unknown(err) && memory:
		return reasonStoreUnsuitable, "the server has no Query Engine, which memory on Redis needs: use Redis 8 or later", false
	case isNoPerm(err) && memory:
		return reasonStoreAccessDenied, "the credential may not use the Query Engine (+@search), which memory on Redis needs", false
	case unknown(err) || isNoPerm(err):
		return "", "", false
	}
	for _, cmd := range [][]any{{"FT._LIST"}, {"FT.DICTDUMP", "crewkube-store-check"}, {"FT.CONFIG", "GET", "*"}} {
		if err := c.Do(ctx, cmd...).Err(); !isNoPerm(err) && !unknown(err) {
			return reasonStoreNotIsolated, fmt.Sprintf("the credential may run %s, which sees past its prefix; deny it "+
				"(-ft._list -ft.dictadd -ft.dictdel -ft.dictdump -ft.config)", cmd[0]), false
		}
	}
	return "", "", true
}

// ProbePostgres checks that the role can use and create tables in the namespace's schema, and nothing
// beyond it: no superuser or data-reading role, no new schemas, no other namespace's schema.
func ProbePostgres(ctx context.Context, s *crewkubev1alpha1.StateStore, password string) (reason, msg string, vector bool) {
	cfg, err := pgx.ParseConfig(s.Spec.URL)
	if err != nil {
		return reasonInvalidURL, err.Error(), false
	}
	cfg.User, cfg.Password, cfg.ConnectTimeout = s.Spec.Username, password, 5*time.Second
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && (pgErr.Code == "28P01" || pgErr.Code == "28000") {
			return reasonStoreAccessDenied, "the credential is refused: " + pgErr.Message, false
		}
		return reasonStoreUnreachable, err.Error(), false
	}
	defer func() { _ = conn.Close(context.Background()) }()

	schema := gate.PostgresSchema(s.Namespace)
	var wide, createsSchemas, exists, usable bool
	var other string
	err = conn.QueryRow(ctx, `SELECT
		(SELECT rolsuper OR rolbypassrls FROM pg_roles WHERE rolname = current_user)
			OR pg_has_role(current_user, 'pg_read_all_data', 'member') OR pg_has_role(current_user, 'pg_write_all_data', 'member'),
		has_database_privilege(current_database(), 'CREATE'),
		EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1),
		coalesce((SELECT has_schema_privilege(oid, 'USAGE') AND has_schema_privilege(oid, 'CREATE')
			FROM pg_namespace WHERE nspname = $1), false),
		coalesce((SELECT nspname FROM pg_namespace WHERE nspname LIKE 'crewkube\_%' AND nspname <> $1
			AND has_schema_privilege(oid, 'USAGE') ORDER BY nspname LIMIT 1), ''),
		EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'vector' AND has_schema_privilege(extnamespace, 'USAGE'))`, schema).
		Scan(&wide, &createsSchemas, &exists, &usable, &other, &vector)
	switch {
	case err != nil:
		return reasonStoreUnreachable, err.Error(), false
	case wide:
		return reasonStoreNotIsolated, "the role is a superuser or may read all data; it must reach only schema " + schema, false
	case createsSchemas:
		return reasonStoreNotIsolated, "the role may create schemas in the database; it must reach only schema " + schema, false
	case other != "":
		return reasonStoreNotIsolated, fmt.Sprintf("the role can use schema %s; it must reach only schema %s", other, schema), false
	case !exists:
		return reasonStoreAccessDenied, "schema " + schema + " does not exist; the database owner creates it (docs: StateStore)", false
	case !usable:
		return reasonStoreAccessDenied, "the role needs USAGE and CREATE on schema " + schema, false
	}
	return "", "", vector
}

// ProbeS3 checks that the access key can write and list objects under <namespace>/ of the bucket and is
// refused everywhere else: a key just outside the prefix, a key outside every namespace, and a listing of
// the whole bucket. It also deletes the namespace's artifacts older than their retention: the check runs
// every storeCheckEvery, so they go within that of expiring, and the store needs no lifecycle rule.
func ProbeS3(ctx context.Context, s *crewkubev1alpha1.StateStore, secretKey string) (reason, msg string, vector bool) {
	c, bucket, err := gate.S3Client(s.Spec.URL, s.Spec.Username, secretKey)
	if err != nil {
		return reasonInvalidURL, err.Error(), false
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	put := func(key string) error {
		_, err := c.PutObject(ctx, bucket, key, strings.NewReader("ok"), 2, minio.PutObjectOptions{})
		return err
	}
	denied := func(err error) bool {
		code := minio.ToErrorResponse(err).Code
		return code == "AccessDenied" || code == "InvalidAccessKeyId" || code == "SignatureDoesNotMatch"
	}
	prefix := s.Namespace + "/"
	if err := put(prefix + "store-check"); err != nil {
		if denied(err) {
			return reasonStoreAccessDenied, "the access key cannot write objects under " + prefix + ": " + err.Error(), false
		}
		return reasonStoreUnreachable, err.Error(), false
	}
	for _, key := range []string{s.Namespace + "-/store-check", "store-check"} {
		_, getErr := c.StatObject(ctx, bucket, key, minio.StatObjectOptions{})
		if !denied(put(key)) || !denied(getErr) {
			return reasonStoreNotIsolated, fmt.Sprintf("the access key can reach the object %s; it must reach only objects under %s", key, prefix), false
		}
	}
	for o := range c.ListObjects(ctx, bucket, minio.ListObjectsOptions{MaxKeys: 1}) {
		if !denied(o.Err) {
			return reasonStoreNotIsolated, "the access key may list the whole bucket, which names every namespace's objects", false
		}
	}
	for o := range c.ListObjects(ctx, bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		switch {
		case o.Err != nil:
			return reasonStoreAccessDenied, "the access key cannot list objects under " + prefix + ": " + o.Err.Error(), false
		case time.Since(o.LastModified) > gate.ArtifactRetention && o.Key != prefix+"store-check":
			if err := c.RemoveObject(ctx, bucket, o.Key, minio.RemoveObjectOptions{}); err != nil {
				return reasonStoreAccessDenied, "the access key cannot delete expired artifacts: " + err.Error(), false
			}
		}
	}
	return "", "", false
}

func isNoPerm(err error) bool {
	return err != nil && !errors.Is(err, redis.Nil) && strings.HasPrefix(err.Error(), "NOPERM")
}

// SetupWithManager reconciles every StateStore of a namespace when one of them or a Secret there changes:
// a change to one store can end or start another's conflict.
func (r *StateStoreReconciler) SetupWithManager(mgr ctrl.Manager) error {
	inNamespace := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, o client.Object) []reconcile.Request {
		var list crewkubev1alpha1.StateStoreList
		if err := r.List(ctx, &list, client.InNamespace(o.GetNamespace())); err != nil {
			return nil
		}
		reqs := make([]reconcile.Request, 0, len(list.Items))
		for _, s := range list.Items {
			reqs = append(reqs, reconcile.Request{Namespace: s.Namespace, Name: s.Name})
		}
		return reqs
	})
	return ctrl.NewControllerManagedBy(mgr).
		Named("statestore").
		// Spec changes only: every check writes status (lastChecked), which must not start another check.
		Watches(&crewkubev1alpha1.StateStore{}, inNamespace, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&corev1.Secret{}, inNamespace, builder.OnlyMetadata).
		Complete(r)
}
