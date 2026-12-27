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

// Package oci fetches Agent Skills packaged as OCI artifacts (the Agent Skills OCI draft format: one
// tar+gzip layer holding the skill folder), pinned by digest. The operator fetches to validate a
// Skill; the gate's fetch mode fetches into an agent Pod. Both verify every digest.
package oci

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"
)

const (
	// MaxLayer is the largest skill artifact layer (0001 §5).
	MaxLayer = 10 << 20
	// maxUnpacked bounds the unpacked files, against compression bombs.
	maxUnpacked  = 50 << 20
	maxManifest  = 1 << 20
	manifestType = "application/vnd.oci.image.manifest.v1+json"
	// ArtifactType is the Agent Skills OCI draft artifact type.
	ArtifactType = "application/vnd.agentskills.skill.v1"
	// SkillFile is the skill's main file.
	SkillFile    = "SKILL.md"
	keyMediaType = "mediaType"
)

var reference = regexp.MustCompile(`^([A-Za-z0-9.-]+(?::[0-9]+)?)/([a-z0-9]+(?:[._/-][a-z0-9]+)*)@(sha256:[a-f0-9]{64})$`)

// Reference is a parsed <registry>/<repository>@sha256:<hex>.
type Reference struct{ Registry, Repository, Digest string }

// ParseReference parses a digest-pinned reference; tags are refused.
func ParseReference(s string) (Reference, error) {
	m := reference.FindStringSubmatch(s)
	if m == nil {
		return Reference{}, fmt.Errorf("%q is not <registry>/<repository>@sha256:<digest>", s)
	}
	return Reference{m[1], m[2], m[3]}, nil
}

// Client fetches from one registry.
type Client struct {
	HTTP      *http.Client
	PlainHTTP bool
	// Username and Password, from a pull secret, if the registry needs them.
	Username, Password string
	token              string
}

// Credentials returns the user and password for registry from a kubernetes.io/dockerconfigjson
// Secret's .dockerconfigjson.
func Credentials(dockerConfig []byte, registry string) (user, password string, err error) {
	var cfg struct {
		Auths map[string]struct {
			Username, Password, Auth string
		} `json:"auths"`
	}
	if err := json.Unmarshal(dockerConfig, &cfg); err != nil {
		return "", "", fmt.Errorf("the pull secret is not a docker config: %w", err)
	}
	for host, a := range cfg.Auths {
		if strings.TrimPrefix(strings.TrimPrefix(host, "https://"), "http://") != registry {
			continue
		}
		if a.Auth != "" {
			raw, err := base64.StdEncoding.DecodeString(a.Auth)
			if err != nil {
				return "", "", errors.New("the pull secret's auth is not base64")
			}
			u, p, _ := strings.Cut(string(raw), ":")
			return u, p, nil
		}
		return a.Username, a.Password, nil
	}
	return "", "", fmt.Errorf("the pull secret has no credentials for %s", registry)
}

// Fetch returns the skill's files by relative path, after checking the manifest and layer digests
// and the size limits.
// marker is the file at the artifact's root, such as SkillFile.
func (c *Client) Fetch(ctx context.Context, ref Reference, marker string) (map[string][]byte, error) {
	raw, err := c.get(ctx, ref, "manifests/"+ref.Digest, manifestType, maxManifest)
	if err != nil {
		return nil, err
	}
	if err := verify(raw, ref.Digest); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	var m struct {
		MediaType    string `json:"mediaType"`
		ArtifactType string `json:"artifactType"`
		Layers       []struct {
			MediaType string `json:"mediaType"`
			Digest    string `json:"digest"`
			Size      int64  `json:"size"`
		} `json:"layers"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	if m.MediaType != "" && m.MediaType != manifestType {
		return nil, fmt.Errorf("the artifact is %s, not an OCI image manifest", m.MediaType)
	}
	if len(m.Layers) != 1 || !strings.HasSuffix(m.Layers[0].MediaType, "tar+gzip") {
		return nil, errors.New("the artifact has exactly one tar+gzip layer")
	}
	layer := m.Layers[0]
	if layer.Size > MaxLayer {
		return nil, fmt.Errorf("the artifact has %d bytes; at most %d", layer.Size, MaxLayer)
	}
	blob, err := c.get(ctx, ref, "blobs/"+layer.Digest, "", MaxLayer)
	if err != nil {
		return nil, err
	}
	if err := verify(blob, layer.Digest); err != nil {
		return nil, fmt.Errorf("layer: %w", err)
	}
	return Unpack(bytes.NewReader(blob), marker)
}

func verify(b []byte, digest string) error {
	if got := sum(b); got != digest {
		return fmt.Errorf("digest %s, want %s", got, digest)
	}
	return nil
}

// get reads one manifest or blob, answering a bearer-token challenge once.
func (c *Client) get(ctx context.Context, ref Reference, what, accept string, limit int64) ([]byte, error) {
	scheme := "https"
	if c.PlainHTTP {
		scheme = "http"
	}
	u := fmt.Sprintf("%s://%s/v2/%s/%s", scheme, ref.Registry, ref.Repository, what)
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		switch {
		case c.token != "":
			req.Header.Set("Authorization", "Bearer "+c.token)
		case c.Username != "":
			req.SetBasicAuth(c.Username, c.Password)
		}
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		challenge := resp.Header.Get("WWW-Authenticate")
		switch {
		case resp.StatusCode == http.StatusOK && int64(len(body)) > limit:
			return nil, fmt.Errorf("%s is larger than %d bytes", what, limit)
		case resp.StatusCode == http.StatusOK:
			return body, nil
		case resp.StatusCode == http.StatusUnauthorized && attempt == 0 && strings.HasPrefix(challenge, "Bearer "):
			if c.token, err = c.bearer(ctx, challenge, ref); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("GET %s: %s", what, resp.Status)
		}
	}
}

var challengeParam = regexp.MustCompile(`(\w+)="([^"]*)"`)

// bearer gets a token as the registry's challenge asks (the distribution token protocol).
func (c *Client) bearer(ctx context.Context, challenge string, ref Reference) (string, error) {
	params := map[string]string{}
	for _, m := range challengeParam.FindAllStringSubmatch(challenge, -1) {
		params[m[1]] = m[2]
	}
	realm, err := url.Parse(params["realm"])
	if err != nil || realm.Host == "" {
		return "", errors.New("the registry's token challenge has no realm")
	}
	q := realm.Query()
	if params["service"] != "" {
		q.Set("service", params["service"])
	}
	scope := params["scope"]
	if scope == "" {
		scope = "repository:" + ref.Repository + ":pull"
	}
	q.Set("scope", scope)
	realm.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, realm.String(), nil)
	if err != nil {
		return "", err
	}
	if c.Username != "" {
		req.SetBasicAuth(c.Username, c.Password)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("registry token: %s", resp.Status)
	}
	var t struct{ Token, AccessToken string }
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&t); err != nil {
		return "", fmt.Errorf("registry token: %w", err)
	}
	if t.Token == "" {
		t.Token = t.AccessToken
	}
	return t.Token, nil
}

// Unpack reads a tar+gzip folder, such as a skill: regular files only, clean relative paths. The marker
// file, such as SKILL.md, is at the root, or the archive holds one folder with it, which is stripped.
func Unpack(r io.Reader, marker string) (map[string][]byte, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("the layer is not gzip: %w", err)
	}
	tr := tar.NewReader(gz)
	files := map[string][]byte{}
	var total int64
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("the layer is not tar: %w", err)
		}
		if h.Typeflag != tar.TypeReg {
			continue // folders are implied; links and devices are never part of a skill
		}
		name := strings.TrimPrefix(h.Name, "./")
		clean := path.Clean(name)
		if name == "" || clean != name || path.IsAbs(name) || clean == ".." || strings.HasPrefix(clean, "../") {
			return nil, fmt.Errorf("the file %q needs a clean relative path", h.Name)
		}
		total += h.Size
		if total > maxUnpacked {
			return nil, fmt.Errorf("the artifact unpacks to more than %d bytes", maxUnpacked)
		}
		b, err := io.ReadAll(io.LimitReader(tr, h.Size))
		if err != nil {
			return nil, err
		}
		files[name] = b
	}
	if _, ok := files[marker]; ok {
		return files, nil
	}
	var root string
	for p := range files {
		dir, _, _ := strings.Cut(p, "/")
		if root != "" && dir != root || dir == p {
			return nil, fmt.Errorf("the artifact has no %s at its root", marker)
		}
		root = dir
	}
	if _, ok := files[root+"/"+marker]; !ok {
		return nil, fmt.Errorf("the artifact has no %s", marker)
	}
	stripped := make(map[string][]byte, len(files))
	for p, b := range files {
		stripped[strings.TrimPrefix(p, root+"/")] = b
	}
	return stripped, nil
}

// Frontmatter returns the name and description of a SKILL.md.
func Frontmatter(skill []byte) (name, description string, err error) {
	rest, ok := bytes.CutPrefix(bytes.ReplaceAll(skill, []byte("\r\n"), []byte("\n")), []byte("---\n"))
	if !ok {
		return "", "", errors.New("SKILL.md has no frontmatter")
	}
	front, _, ok := bytes.Cut(rest, []byte("\n---"))
	if !ok {
		return "", "", errors.New("SKILL.md's frontmatter does not end")
	}
	var fm struct{ Name, Description string }
	if err := yaml.Unmarshal(front, &fm); err != nil {
		return "", "", fmt.Errorf("SKILL.md's frontmatter: %w", err)
	}
	if strings.TrimSpace(fm.Description) == "" {
		return "", "", errors.New("SKILL.md's frontmatter has no description")
	}
	return fm.Name, strings.TrimSpace(fm.Description), nil
}

// Write puts the files under dir, read-only; files under scripts/ are executable.
func Write(dir string, files map[string][]byte) error {
	for p, b := range files {
		target := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o444)
		if strings.HasPrefix(p, "scripts/") {
			mode = 0o555
		}
		if err := os.WriteFile(target, b, mode); err != nil {
			return err
		}
	}
	return nil
}

// Build packs files as a skill artifact: the manifest, its digest, and the blobs by digest
// (the empty config and the tar+gzip layer). Used by tests and to publish skills.
func Build(files map[string][]byte) (manifest []byte, digest string, blobs map[string][]byte, err error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, p := range sortedKeys(files) {
		if err := tw.WriteHeader(&tar.Header{Name: p, Mode: 0o644, Size: int64(len(files[p])), Typeflag: tar.TypeReg}); err != nil {
			return nil, "", nil, err
		}
		if _, err := tw.Write(files[p]); err != nil {
			return nil, "", nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, "", nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, "", nil, err
	}
	empty := []byte("{}")
	blobs = map[string][]byte{sum(empty): empty, sum(buf.Bytes()): buf.Bytes()}
	manifest, err = json.Marshal(map[string]any{
		"schemaVersion": 2, keyMediaType: manifestType, "artifactType": ArtifactType,
		"config": map[string]any{keyMediaType: "application/vnd.oci.empty.v1+json", "digest": sum(empty), "size": len(empty)},
		"layers": []any{map[string]any{keyMediaType: "application/vnd.oci.image.layer.v1.tar+gzip",
			"digest": sum(buf.Bytes()), "size": buf.Len()}},
	})
	return manifest, sum(manifest), blobs, err
}

// Push uploads a skill artifact to a registry over plain HTTP and returns its digest.
func Push(ctx context.Context, hc *http.Client, base, repository string, files map[string][]byte) (string, error) {
	manifest, digest, blobs, err := Build(files)
	if err != nil {
		return "", err
	}
	do := func(method, u, contentType string, body []byte, want int) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		resp, err := hc.Do(req)
		if err != nil {
			return nil, err
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			return nil, fmt.Errorf("%s %s: %s", method, u, resp.Status)
		}
		return resp, nil
	}
	for d, b := range blobs {
		resp, err := do(http.MethodPost, base+"/v2/"+repository+"/blobs/uploads/", "", nil, http.StatusAccepted)
		if err != nil {
			return "", err
		}
		loc, err := url.Parse(resp.Header.Get("Location"))
		if err != nil {
			return "", err
		}
		upload, _ := url.Parse(base)
		upload = upload.ResolveReference(loc)
		q := upload.Query()
		q.Set("digest", d)
		upload.RawQuery = q.Encode()
		if _, err := do(http.MethodPut, upload.String(), "application/octet-stream", b, http.StatusCreated); err != nil {
			return "", err
		}
	}
	_, err = do(http.MethodPut, base+"/v2/"+repository+"/manifests/"+digest, manifestType, manifest, http.StatusCreated)
	return digest, err
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}

func sortedKeys(m map[string][]byte) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// FetchItem is one OCI skill an agent Pod fetches before its runner starts.
type FetchItem struct {
	Name      string `json:"name"`
	Reference string `json:"reference"`
	PlainHTTP bool   `json:"plainHTTP,omitempty"`
	// PullSecret is the path of the mounted .dockerconfigjson, if the registry needs credentials.
	PullSecret    string `json:"pullSecret,omitempty"`
	IgnoreScripts bool   `json:"ignoreScripts,omitempty"`
}

// FetchInto fetches each skill into dir/<name>, checking its digests, and leaves out scripts where
// asked: the gate's fetch mode, run as the agent Pod's init container.
func FetchInto(ctx context.Context, hc *http.Client, items []FetchItem, dir string) error {
	for _, it := range items {
		ref, err := ParseReference(it.Reference)
		if err != nil {
			return err
		}
		c := &Client{HTTP: hc, PlainHTTP: it.PlainHTTP}
		if it.PullSecret != "" {
			cfg, err := os.ReadFile(it.PullSecret)
			if err != nil {
				return err
			}
			if c.Username, c.Password, err = Credentials(cfg, ref.Registry); err != nil {
				return err
			}
		}
		files, err := c.Fetch(ctx, ref, SkillFile)
		if err != nil {
			return fmt.Errorf("skill %s: %w", it.Name, err)
		}
		if it.IgnoreScripts {
			for p := range files {
				if strings.HasPrefix(p, "scripts/") {
					delete(files, p)
				}
			}
		}
		if err := Write(filepath.Join(dir, it.Name), files); err != nil {
			return err
		}
	}
	return nil
}

// CopyTree copies the files of a mounted ConfigMap volume (its ..data folder) under dst.
func CopyTree(src, dst string) error {
	root, err := filepath.EvalSymlinks(filepath.Join(src, "..data"))
	if err != nil {
		return err
	}
	files := map[string][]byte{}
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		files[filepath.ToSlash(rel)] = b
		return err
	})
	if err != nil {
		return err
	}
	return Write(dst, files)
}
