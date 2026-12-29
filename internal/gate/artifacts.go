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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/crewkube/crewkube/internal/protocol"
)

// Artifacts by reference (0001 §6.5, §14.4 P1–P3, V8): a runner writes a file through the gate and puts
// the reference it gets back into its output; callers download it through the gate. Objects live under
// <namespace>/<agent>/<runId>/<name> in the namespace's s3 StateStore, with the owner of the run in
// their metadata, and expire with the run's retention.

// ArtifactFormat is the JSON Schema format that marks an artifact reference in an interface's schema.
const ArtifactFormat = "crewkube-artifact"

// ArtifactRetention is how long an artifact can be read: as long as its run is kept (0001 §6.2).
const ArtifactRetention = 7 * 24 * time.Hour

// DefaultMaxArtifactBytes bounds one artifact when the Agent sets no limits.maxArtifactBytes.
const DefaultMaxArtifactBytes = 100 << 20

const (
	// ArtifactStoreUnavailable is the Agent's reason when a StateStore claims artifacts and is not ready.
	ArtifactStoreUnavailable = "ArtifactStoreUnavailable"
	// ArtifactsUnavailable: no artifact store serves the namespace, or it failed (0002 §4.5).
	ArtifactsUnavailable = "ArtifactsUnavailable"
	// ArtifactExists: the run already wrote an artifact of that name (0002 §4.5).
	ArtifactExists   = "ArtifactExists"
	errArtifactStore = "the artifact store failed"
	errNoArtifacts   = "no StateStore in the namespace serves artifacts"
)

// Artifact is the reference a runner gets back and puts into an output (0001 §14.4 P1).
type Artifact struct {
	URI       string `json:"uri"`
	MediaType string `json:"mediaType"`
	Size      int64  `json:"size"`
	Digest    string `json:"digest"`
}

// ArtifactMeta is what the store keeps with an object: its reference and its run's owner.
type ArtifactMeta struct {
	Artifact
	Caller, User, UserIssuer string
	Created                  time.Time
}

// ErrArtifactNotFound is a missing object.
var ErrArtifactNotFound = errors.New("artifact not found")

// ArtifactStore keeps the namespace's artifacts.
type ArtifactStore interface {
	// Put stores size bytes of r under key (size -1 is unknown) with meta, then the digest, which digest
	// answers once r is read to its end.
	Put(ctx context.Context, key string, r io.Reader, size int64, meta ArtifactMeta, digest func() string) error
	// Stat answers an object's metadata, or ErrArtifactNotFound.
	Stat(ctx context.Context, key string) (ArtifactMeta, error)
	// Get answers an object's content and metadata, or ErrArtifactNotFound.
	Get(ctx context.Context, key string) (io.ReadCloser, ArtifactMeta, error)
	// Presign answers a URL that reads the object for a while without credentials.
	Presign(ctx context.Context, key string, expiry time.Duration) (*url.URL, error)
	// Bucket is the bucket the references name.
	Bucket() string
}

// artifactName is a name the runner gives an artifact (0002 §4.5); notPlain also refuses "." and "..".
var artifactName = regexp.MustCompile(`^[a-z0-9._-]{1,128}$`)

// artifactKey is an artifact's object key.
func (g *Gate) artifactKey(runID, name string) string {
	a := g.cfg.Agent.Agent
	return a.Namespace + "/" + a.Name + "/" + runID + "/" + name
}

// keyOf answers the object key a reference URI names, when it is one of this namespace's artifacts.
func (g *Gate) keyOf(uri string) (string, bool) {
	rest, ok := strings.CutPrefix(uri, "s3://"+g.cfg.Artifacts.Bucket()+"/")
	parts := strings.Split(rest, "/")
	if !ok || len(parts) != 4 || parts[0] != g.cfg.Agent.Agent.Namespace || slices.ContainsFunc(parts[1:], notPlain) {
		return "", false
	}
	return rest, true
}

// notPlain says whether a key segment is not a plain name: "." and ".." match the name pattern but
// would name another object in a store that resolves them.
func notPlain(segment string) bool {
	return segment == "." || segment == ".." || !artifactName.MatchString(segment)
}

// artifactRefs finds the artifact references in a JSON value: objects with exactly the reference's fields.
// shortcut: references are found by their shape, not by the schema's format annotation; walk the schema
// when an interface needs objects of that shape that are not artifacts.
func artifactRefs(raw json.RawMessage) []Artifact {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	var out []Artifact
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			if _, ok := x["uri"].(string); ok && len(x) == 4 && x["mediaType"] != nil && x["size"] != nil && x["digest"] != nil {
				b, _ := json.Marshal(x)
				var a Artifact
				if json.Unmarshal(b, &a) == nil {
					out = append(out, a)
					return
				}
			}
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(v)
	return out
}

// sameArtifact says whether a reference matches what the store keeps for it.
func sameArtifact(ref Artifact, m ArtifactMeta) bool {
	return ref.URI == m.URI && ref.Digest == m.Digest && ref.Size == m.Size && ref.MediaType == m.MediaType
}

// checkInputArtifacts refuses an input whose references name no artifact of the caller (and user), or
// do not match it: a caller passes on only references it got itself, unchanged.
func (g *Gate) checkInputArtifacts(ctx context.Context, current *run, input []byte) (int, string, string) {
	refs := artifactRefs(input)
	if len(refs) == 0 {
		return 0, "", ""
	}
	if g.cfg.Artifacts == nil {
		return http.StatusServiceUnavailable, ArtifactsUnavailable, errNoArtifacts
	}
	for _, ref := range refs {
		key, ok := g.keyOf(ref.URI)
		if !ok {
			return http.StatusBadRequest, protocol.InvalidInput, "the artifact " + ref.URI + " is not one of the namespace's"
		}
		m, err := g.cfg.Artifacts.Stat(ctx, key)
		switch {
		case errors.Is(err, ErrArtifactNotFound) || err == nil && (expired(m) || !ownedBy(m, current)):
			return http.StatusBadRequest, protocol.InvalidInput, "the artifact " + ref.URI + " does not exist"
		case err != nil:
			return http.StatusServiceUnavailable, ArtifactsUnavailable, errArtifactStore
		case !sameArtifact(ref, m):
			return http.StatusBadRequest, protocol.InvalidInput, "the artifact " + ref.URI + " does not match its reference"
		}
	}
	return 0, "", ""
}

// checkOutputArtifacts refuses an output whose references are not, exactly, artifacts the run wrote or
// got in its input or a tool result.
func (g *Gate) checkOutputArtifacts(current *run, output []byte) string {
	for _, ref := range artifactRefs(output) {
		if seen, ok := current.readableArtifact(ref.URI); !ok || seen != ref {
			return "the output names the artifact " + ref.URI + ", which the run neither wrote nor got"
		}
	}
	return ""
}

// seeArtifacts makes the references in a value readable by the run: its input, a tool result, a write.
func (r *run) seeArtifacts(refs ...Artifact) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.readable == nil {
		r.readable = map[string]Artifact{}
	}
	for _, ref := range refs {
		r.readable[ref.URI] = ref
	}
}

func (r *run) readableArtifact(uri string) (Artifact, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ref, ok := r.readable[uri]
	return ref, ok
}

func expired(m ArtifactMeta) bool { return time.Since(m.Created) > ArtifactRetention }

func ownedBy(m ArtifactMeta, current *run) bool {
	return m.Caller == current.caller && m.User == current.user && m.UserIssuer == current.userIssuer
}

// putArtifact serves the runner's PUT /internal/artifacts/{name}: it streams the body into the store,
// at most limits.maxArtifactBytes, and answers the reference.
func (g *Gate) putArtifact(w http.ResponseWriter, r *http.Request) {
	current := g.liveRun(w, r)
	if current == nil {
		return
	}
	name := r.PathValue("name")
	switch {
	case g.cfg.Artifacts == nil:
		protocol.WriteProblem(w, http.StatusConflict, ArtifactsUnavailable, errNoArtifacts)
		return
	case notPlain(name):
		protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput, "an artifact name is 1 to 128 characters of a-z, 0-9, '.', '_', and '-'")
		return
	case r.ContentLength > g.maxArtifactBytes():
		protocol.WriteProblem(w, http.StatusRequestEntityTooLarge, protocol.PayloadTooLarge,
			fmt.Sprintf("an artifact may have at most %d bytes", g.maxArtifactBytes()))
		return
	}
	mediaType := r.Header.Get("Content-Type")
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}
	key := g.artifactKey(current.id, name)
	// The store, not the run, says what was written: a resumed run is a new run of the same ID.
	switch _, err := g.cfg.Artifacts.Stat(r.Context(), key); {
	case err == nil:
		protocol.WriteProblem(w, http.StatusConflict, ArtifactExists, "the run already wrote "+name)
		return
	case !errors.Is(err, ErrArtifactNotFound):
		protocol.WriteProblem(w, http.StatusServiceUnavailable, ArtifactsUnavailable, errArtifactStore)
		return
	}
	hash := sha256.New()
	body := io.TeeReader(http.MaxBytesReader(w, r.Body, g.maxArtifactBytes()), hash)
	meta := ArtifactMeta{URI: "s3://" + g.cfg.Artifacts.Bucket() + "/" + key, MediaType: mediaType,
		Caller: current.caller, User: current.user, UserIssuer: current.userIssuer, Created: time.Now()}
	counted := &countingReader{r: body}
	digest := func() string { return "sha256:" + hex.EncodeToString(hash.Sum(nil)) }
	err := g.cfg.Artifacts.Put(r.Context(), key, counted, r.ContentLength, meta, digest)
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		protocol.WriteProblem(w, http.StatusRequestEntityTooLarge, protocol.PayloadTooLarge,
			fmt.Sprintf("an artifact may have at most %d bytes", g.maxArtifactBytes()))
		return
	case err != nil:
		protocol.WriteProblem(w, http.StatusServiceUnavailable, ArtifactsUnavailable, errArtifactStore)
		return
	}
	meta.Size, meta.Digest = counted.n, digest()
	current.seeArtifacts(meta.Artifact)
	protocol.WriteJSON(w, http.StatusCreated, meta.Artifact)
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func (g *Gate) maxArtifactBytes() int64 {
	own := g.cfg.MaxArtifactBytes
	if own == 0 {
		own = DefaultMaxArtifactBytes
	}
	return ceiling(own, g.currentPolicy().MaxArtifactBytes)
}

// getArtifact serves the runner's GET /internal/artifacts?uri=: an artifact the run wrote or got in its
// input or a tool result, still as that reference says (0002 §4.5).
func (g *Gate) getArtifact(w http.ResponseWriter, r *http.Request) {
	current := g.liveRun(w, r)
	if current == nil {
		return
	}
	if g.cfg.Artifacts == nil {
		protocol.WriteProblem(w, http.StatusConflict, ArtifactsUnavailable, errNoArtifacts)
		return
	}
	uri := r.URL.Query().Get("uri")
	ref, seen := current.readableArtifact(uri)
	key, ok := g.keyOf(uri)
	if !ok || !seen {
		protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, "the run may read only artifacts it wrote or got")
		return
	}
	g.serveArtifact(w, r, key, func(m ArtifactMeta) bool { return sameArtifact(ref, m) })
}

// serveArtifact streams an object, if it is not expired and allowed says yes to it.
func (g *Gate) serveArtifact(w http.ResponseWriter, r *http.Request, key string, allowed func(ArtifactMeta) bool) {
	body, m, err := g.cfg.Artifacts.Get(r.Context(), key)
	if err == nil && (expired(m) || !allowed(m)) {
		_ = body.Close()
		err = ErrArtifactNotFound
	}
	switch {
	case errors.Is(err, ErrArtifactNotFound):
		protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, "no such artifact")
		return
	case err != nil:
		protocol.WriteProblem(w, http.StatusServiceUnavailable, ArtifactsUnavailable, errArtifactStore)
		return
	}
	defer func() { _ = body.Close() }()
	w.Header().Set("Content-Type", m.MediaType)
	w.Header().Set("Content-Length", strconv.FormatInt(m.Size, 10))
	w.Header().Set("Digest", m.Digest)
	_, _ = io.Copy(w, body)
}

// downloadArtifact serves GET /v1/runs/{id}/artifacts/{name} to the caller (and user) whose run wrote
// it, with the same caller check as reading the run; another caller's artifact is NotFound.
func (g *Gate) downloadArtifact(w http.ResponseWriter, r *http.Request) {
	subject, refused := g.authenticate(r)
	if refused != "" {
		protocol.WriteProblem(w, http.StatusUnauthorized, protocol.Unauthenticated, refused)
		return
	}
	requester := &run{caller: subject}
	var status int
	var c, detail string
	if requester.user, requester.userIssuer, _, status, c, detail = g.requestUser(r); c != "" {
		protocol.WriteProblem(w, status, c, detail)
		return
	}
	id, name := r.PathValue("id"), r.PathValue("name")
	if g.cfg.Artifacts == nil || notPlain(name) || notPlain(id) {
		protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, "no such artifact")
		return
	}
	key := g.artifactKey(id, name)
	g.cfg.Audit.Info("artifact", "agent", g.cfg.Agent.Agent.Namespace+"/"+g.cfg.Agent.Agent.Name,
		"caller", subject, "runId", id, "artifact", name)
	owned := func(m ArtifactMeta) bool { return ownedBy(m, requester) }
	if !g.cfg.PresignArtifacts {
		g.serveArtifact(w, r, key, owned)
		return
	}
	m, err := g.cfg.Artifacts.Stat(r.Context(), key)
	switch {
	case errors.Is(err, ErrArtifactNotFound) || err == nil && (expired(m) || !owned(m)):
		protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, "no such artifact")
		return
	case err != nil:
		protocol.WriteProblem(w, http.StatusServiceUnavailable, ArtifactsUnavailable, errArtifactStore)
		return
	}
	u, err := g.cfg.Artifacts.Presign(r.Context(), key, 15*time.Minute)
	if err != nil {
		protocol.WriteProblem(w, http.StatusServiceUnavailable, ArtifactsUnavailable, errArtifactStore)
		return
	}
	http.Redirect(w, r, u.String(), http.StatusTemporaryRedirect)
}

// s3Artifacts is an ArtifactStore on S3-compatible object storage.
type s3Artifacts struct {
	client *minio.Client
	bucket string
}

// Object metadata keys (x-amz-meta-*): the reference and the run's owner.
const (
	metaDigest     = "Crewkube-Digest"
	metaCaller     = "Crewkube-Caller"
	metaUser       = "Crewkube-User"
	metaUserIssuer = "Crewkube-User-Issuer"
)

// NewArtifactStore connects to the s3 StateStore: its URL is http(s)://<host>/<bucket>[?region=],
// Username the access key ID, the password file the secret access key.
func NewArtifactStore(cfg *StoreConfig) (ArtifactStore, error) {
	secret, err := os.ReadFile(cfg.PasswordFile)
	if err != nil {
		return nil, err
	}
	return newS3Artifacts(cfg.URL, cfg.Username, strings.TrimSpace(string(secret)))
}

func newS3Artifacts(rawURL, accessKey, secretKey string) (*s3Artifacts, error) {
	client, bucket, err := S3Client(rawURL, accessKey, secretKey)
	if err != nil {
		return nil, err
	}
	return &s3Artifacts{client: client, bucket: bucket}, nil
}

// S3Client connects to an s3 StateStore's endpoint and answers its bucket; the operator checks stores with it.
func S3Client(rawURL, accessKey, secretKey string) (*minio.Client, string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, "", err
	}
	bucket := strings.Trim(u.Path, "/")
	if u.Host == "" || bucket == "" || strings.Contains(bucket, "/") || u.Scheme != schemeHTTP && u.Scheme != schemeHTTPS {
		return nil, "", errors.New("the URL must be http(s)://<host>/<bucket>")
	}
	region := u.Query().Get("region")
	if region == "" {
		region = "us-east-1"
	}
	client, err := minio.New(u.Host, &minio.Options{Creds: credentials.NewStaticV4(accessKey, secretKey, ""),
		Secure: u.Scheme == schemeHTTPS, Region: region, BucketLookup: minio.BucketLookupPath})
	return client, bucket, err
}

func (s *s3Artifacts) Bucket() string { return s.bucket }

// Put writes the object, then its digest: S3 takes metadata with the content, and the digest is known
// only after it, so the object is copied onto itself with the digest added. Until then it has no
// digest, and no reference matches it.
func (s *s3Artifacts) Put(ctx context.Context, key string, r io.Reader, size int64, m ArtifactMeta, digest func() string) error {
	meta := map[string]string{metaCaller: m.Caller, metaUser: url.PathEscape(m.User), metaUserIssuer: m.UserIssuer}
	// 5 MiB parts (the S3 minimum) bound the memory of an upload of unknown size.
	_, err := s.client.PutObject(ctx, s.bucket, key, r, size, minio.PutObjectOptions{ContentType: m.MediaType,
		UserMetadata: meta, PartSize: 5 << 20})
	if err != nil {
		return err
	}
	meta[metaDigest] = digest()
	meta["Content-Type"] = m.MediaType // replaced metadata replaces the content type too
	_, err = s.client.CopyObject(ctx, minio.CopyDestOptions{Bucket: s.bucket, Object: key, UserMetadata: meta,
		ReplaceMetadata: true}, minio.CopySrcOptions{Bucket: s.bucket, Object: key})
	return err
}

func (s *s3Artifacts) Stat(ctx context.Context, key string) (ArtifactMeta, error) {
	info, err := s.client.StatObject(ctx, s.bucket, key, minio.StatObjectOptions{})
	if err != nil {
		return ArtifactMeta{}, s3Err(err)
	}
	return s.metaOf(key, info), nil
}

func (s *s3Artifacts) Get(ctx context.Context, key string) (io.ReadCloser, ArtifactMeta, error) {
	m, err := s.Stat(ctx, key)
	if err != nil {
		return nil, ArtifactMeta{}, err
	}
	obj, err := s.client.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, ArtifactMeta{}, s3Err(err)
	}
	return obj, m, nil
}

func (s *s3Artifacts) Presign(ctx context.Context, key string, expiry time.Duration) (*url.URL, error) {
	return s.client.PresignedGetObject(ctx, s.bucket, key, expiry, nil)
}

func (s *s3Artifacts) metaOf(key string, info minio.ObjectInfo) ArtifactMeta {
	user, _ := url.PathUnescape(info.UserMetadata[metaUser])
	return ArtifactMeta{URI: "s3://" + s.bucket + "/" + key, MediaType: info.ContentType,
		Size: info.Size, Digest: info.UserMetadata[metaDigest],
		Caller: info.UserMetadata[metaCaller], User: user, UserIssuer: info.UserMetadata[metaUserIssuer],
		Created: info.LastModified}
}

func s3Err(err error) error {
	if minio.ToErrorResponse(err).StatusCode == http.StatusNotFound {
		return ErrArtifactNotFound
	}
	return err
}
