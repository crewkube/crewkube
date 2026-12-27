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

package oci

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const skillMD = "---\nname: triage\ndescription: Triage an incident.\n---\n\n1. Read the alert.\n"

// registry is an in-memory registry; with token set, it asks for a bearer token from /token.
type registry struct {
	blobs   map[string][]byte // manifests and blobs by digest
	token   string
	user    string
	tamper  bool // serves a different layer than the manifest names
	gotUser string
}

func (r *registry) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req.URL.Path == "/token" {
		r.gotUser, _, _ = req.BasicAuth()
		_, _ = w.Write([]byte(`{"token":"` + r.token + `"}`))
		return
	}
	if r.token != "" && req.Header.Get("Authorization") != "Bearer "+r.token {
		w.Header().Set("WWW-Authenticate", `Bearer realm="http://`+req.Host+`/token",service="test"`)
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	d := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
	b, ok := r.blobs[d]
	if !ok {
		http.NotFound(w, req)
		return
	}
	if r.tamper && strings.Contains(req.URL.Path, "/blobs/") {
		b = append([]byte(nil), b...)
		b[len(b)-1] ^= 1
	}
	_, _ = w.Write(b)
}

func serve(t *testing.T, files map[string][]byte) (*registry, Reference) {
	t.Helper()
	manifest, digest, blobs, err := Build(files)
	if err != nil {
		t.Fatal(err)
	}
	blobs[digest] = manifest
	reg := &registry{blobs: blobs}
	srv := httptest.NewServer(reg)
	t.Cleanup(srv.Close)
	ref, err := ParseReference(strings.TrimPrefix(srv.URL, "http://") + "/team/triage@" + digest)
	if err != nil {
		t.Fatal(err)
	}
	return reg, ref
}

func TestFetch(t *testing.T) {
	files := map[string][]byte{"triage/SKILL.md": []byte(skillMD), "triage/scripts/check.sh": []byte("echo ok")}
	reg, ref := serve(t, files)
	c := &Client{HTTP: http.DefaultClient, PlainHTTP: true}
	got, err := c.Fetch(context.Background(), ref, SkillFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(got["SKILL.md"]) != skillMD || string(got["scripts/check.sh"]) != "echo ok" || len(got) != 2 {
		t.Errorf("the folder was not stripped: %v", got)
	}

	reg.token, reg.user = "secret-token", "puller"
	c = &Client{HTTP: http.DefaultClient, PlainHTTP: true, Username: "puller", Password: "pw"}
	if _, err := c.Fetch(context.Background(), ref, SkillFile); err != nil || reg.gotUser != "puller" {
		t.Errorf("bearer flow: %v, user %q", err, reg.gotUser)
	}

	reg.token, reg.tamper = "", true
	c = &Client{HTTP: http.DefaultClient, PlainHTTP: true}
	if _, err := c.Fetch(context.Background(), ref, SkillFile); err == nil || !strings.Contains(err.Error(), "digest") {
		t.Errorf("a tampered layer was accepted: %v", err)
	}
	reg.tamper = false
	other := ref
	other.Digest = "sha256:" + strings.Repeat("0", 64)
	if _, err := c.Fetch(context.Background(), other, SkillFile); err == nil {
		t.Error("a missing manifest was accepted")
	}
}

func TestParseReference(t *testing.T) {
	for _, bad := range []string{"registry.svc/a:latest", "registry.svc/a", "a@sha256:00", "registry.svc/A@sha256:" + strings.Repeat("a", 64)} {
		if _, err := ParseReference(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	r, err := ParseReference("registry.skills.svc:5000/team/x@sha256:" + strings.Repeat("a", 64))
	if err != nil || r.Registry != "registry.skills.svc:5000" || r.Repository != "team/x" {
		t.Errorf("%+v %v", r, err)
	}
}

func tgz(t *testing.T, entries ...tar.Header) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range entries {
		h.Size = int64(len(h.Linkname)) // the content is the Linkname of regular files, for brevity
		body := h.Linkname
		if h.Typeflag == tar.TypeReg {
			h.Linkname = ""
		} else {
			h.Size = 0
			body = ""
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(body))
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func TestUnpack(t *testing.T) {
	reg := func(name, body string) tar.Header {
		return tar.Header{Name: name, Typeflag: tar.TypeReg, Linkname: body}
	}
	got, err := Unpack(bytes.NewReader(tgz(t, reg("SKILL.md", skillMD), reg("ref/a.md", "a"),
		tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"})), SkillFile)
	if err != nil || len(got) != 2 || string(got["ref/a.md"]) != "a" {
		t.Errorf("root skill: %v %v", got, err)
	}
	for name, entries := range map[string][]tar.Header{
		"traversal":   {reg("SKILL.md", skillMD), reg("../evil", "x")},
		"absolute":    {reg("/SKILL.md", skillMD)},
		"no SKILL.md": {reg("a/README.md", "x")},
		"two folders": {reg("a/SKILL.md", skillMD), reg("b/x.md", "x")},
	} {
		if _, err := Unpack(bytes.NewReader(tgz(t, entries...)), SkillFile); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if got, err := Unpack(bytes.NewReader(tgz(t, reg("cases.yaml", "- name: a"))), "cases.yaml"); err != nil || len(got) != 1 {
		t.Error("a dataset with its own marker file:", got, err)
	}
	if _, err := Unpack(strings.NewReader("not gzip"), SkillFile); err == nil {
		t.Error("not gzip: accepted")
	}
}

func TestFrontmatter(t *testing.T) {
	name, desc, err := Frontmatter([]byte(skillMD))
	if err != nil || name != "triage" || desc != "Triage an incident." {
		t.Errorf("%q %q %v", name, desc, err)
	}
	for _, bad := range []string{"no frontmatter", "---\nname: x\n", "---\nname: x\n---\nbody"} {
		if _, _, err := Frontmatter([]byte(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestCredentials(t *testing.T) {
	auth := base64.StdEncoding.EncodeToString([]byte("u:p"))
	cfg := []byte(`{"auths":{"https://registry.svc:5000":{"auth":"` + auth + `"},"other.svc":{"username":"a","password":"b"}}}`)
	if u, p, err := Credentials(cfg, "registry.svc:5000"); err != nil || u != "u" || p != "p" {
		t.Errorf("auth: %q %q %v", u, p, err)
	}
	if u, p, err := Credentials(cfg, "other.svc"); err != nil || u != "a" || p != "b" {
		t.Errorf("username: %q %q %v", u, p, err)
	}
	if _, _, err := Credentials(cfg, "missing.svc"); err == nil {
		t.Error("missing registry accepted")
	}
}

func TestWriteAndPush(t *testing.T) {
	dir := t.TempDir()
	if err := Write(dir, map[string][]byte{"SKILL.md": []byte(skillMD), "scripts/a.sh": []byte("x")}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(dir, "scripts", "a.sh")); err != nil || fi.Mode().Perm() != 0o555 {
		t.Errorf("script mode: %v %v", fi, err)
	}

	stored := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			w.Header().Set("Location", "/upload/1")
			w.WriteHeader(http.StatusAccepted)
		case http.MethodPut:
			b := new(bytes.Buffer)
			_, _ = b.ReadFrom(r.Body)
			d := r.URL.Query().Get("digest")
			if d == "" {
				d = r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			}
			stored[d] = b.Bytes()
			w.WriteHeader(http.StatusCreated)
		default:
			b, ok := stored[r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(b)
		}
	}))
	defer srv.Close()
	digest, err := Push(context.Background(), http.DefaultClient, srv.URL, "team/triage", map[string][]byte{"SKILL.md": []byte(skillMD)})
	if err != nil {
		t.Fatal(err)
	}
	ref, _ := ParseReference(strings.TrimPrefix(srv.URL, "http://") + "/team/triage@" + digest)
	got, err := (&Client{HTTP: http.DefaultClient, PlainHTTP: true}).Fetch(context.Background(), ref, SkillFile)
	if err != nil || string(got["SKILL.md"]) != skillMD {
		t.Errorf("round trip: %v %v", got, err)
	}
}

func TestFetchIntoAndCopyTree(t *testing.T) {
	files := map[string][]byte{"SKILL.md": []byte(skillMD), "scripts/run.sh": []byte("x"), "ref.md": []byte("r")}
	_, ref := serve(t, files)
	dir := t.TempDir()
	cfg := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfg, []byte(`{"auths":{"`+ref.Registry+`":{"username":"u","password":"p"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	item := FetchItem{Name: "triage", Reference: ref.Registry + "/" + ref.Repository + "@" + ref.Digest, PlainHTTP: true,
		PullSecret: cfg, IgnoreScripts: true}
	if err := FetchInto(context.Background(), http.DefaultClient, []FetchItem{item}, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "triage", "ref.md")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "triage", "scripts", "run.sh")); err == nil {
		t.Error("a script was written despite ignoreScripts")
	}

	// A ConfigMap volume: files under a timestamped folder, reached through the ..data link.
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "..2026", "greeting"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "..2026", "greeting", "SKILL.md"), []byte(skillMD), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("..2026", filepath.Join(src, "..data")); err != nil {
		t.Fatal(err)
	}
	if err := CopyTree(src, dir); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "greeting", "SKILL.md")); err != nil || string(b) != skillMD {
		t.Errorf("inline skill not copied: %v", err)
	}
}
