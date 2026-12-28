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

// Package fakes3 is an in-memory S3-compatible object store for tests: one bucket, path-style
// requests, simple and multipart uploads (aws-chunked bodies included), copy, head, get, delete, and
// ListObjectsV2. Each access key may reach only objects under its key prefix, as an IAM policy with a
// prefix condition allows; requests outside it, and listings of other prefixes, are AccessDenied.
// shortcut: signatures are not verified, only the access key they name; a test server, never storage.
package fakes3

import (
	"bufio"
	"bytes"
	"crypto/md5" //nolint:gosec // S3 ETags are MD5 by definition
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type object struct {
	data        []byte
	contentType string
	meta        http.Header // x-amz-meta-*
	modified    time.Time
}

// Server is the fake store.
type Server struct {
	bucket   string
	prefixes map[string]string // access key -> key prefix it may reach

	mu      sync.Mutex
	objects map[string]*object
	uploads map[string]*upload
	next    int
}

// upload is a multipart upload in progress: its parts and the headers of the request that began it.
type upload struct {
	parts       map[int][]byte
	contentType string
	meta        http.Header
}

// New serves bucket to the access keys in prefixes, each limited to its key prefix ("" for everything).
func New(bucket string, prefixes map[string]string) *Server {
	return &Server{bucket: bucket, prefixes: prefixes, objects: map[string]*object{}, uploads: map[string]*upload{}}
}

// Keys lists the stored object keys, for tests.
func (s *Server) Keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Sorted(maps.Keys(s.objects))
}

// Age makes an object older, for expiry tests.
func (s *Server) Age(key string, by time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if o := s.objects[key]; o != nil {
		o.modified = o.modified.Add(-by)
	}
}

var credential = regexp.MustCompile(`Credential=([^/,\s]+)/`)

func (s *Server) accessKey(r *http.Request) string {
	if m := credential.FindStringSubmatch(r.Header.Get("Authorization")); m != nil {
		return m[1]
	}
	if c := r.URL.Query().Get("X-Amz-Credential"); c != "" {
		return strings.SplitN(c, "/", 2)[0]
	}
	return ""
}

func fail(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?>`+
		`<Error><Code>%s</Code><Message>%s</Message></Error>`, code, msg)
}

// ServeHTTP answers /<bucket>/<key> requests.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	prefix, known := s.prefixes[s.accessKey(r)]
	if !known {
		fail(w, http.StatusForbidden, "InvalidAccessKeyId", "unknown access key")
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/")
	bucket, key, _ := strings.Cut(path, "/")
	if bucket != s.bucket {
		fail(w, http.StatusNotFound, "NoSuchBucket", "no such bucket")
		return
	}
	q := r.URL.Query()
	if key == "" {
		if r.Method == http.MethodGet && q.Get("list-type") == "2" {
			if !strings.HasPrefix(q.Get("prefix"), prefix) {
				fail(w, http.StatusForbidden, "AccessDenied", "listing outside the allowed prefix")
				return
			}
			s.list(w, q.Get("prefix"))
			return
		}
		fail(w, http.StatusForbidden, "AccessDenied", "bucket operations are not allowed")
		return
	}
	if !strings.HasPrefix(key, prefix) {
		fail(w, http.StatusForbidden, "AccessDenied", "the key is outside the allowed prefix")
		return
	}
	if q.Has("uploads") || q.Has("uploadId") {
		s.multipart(w, r, key)
		return
	}
	s.object(w, r, key, prefix)
}

// multipart serves the steps of a multipart upload.
func (s *Server) multipart(w http.ResponseWriter, r *http.Request, key string) {
	q := r.URL.Query()
	switch {
	case r.Method == http.MethodPost && q.Has("uploads"):
		s.mu.Lock()
		s.next++
		id := strconv.Itoa(s.next)
		s.uploads[id] = &upload{parts: map[int][]byte{}, contentType: r.Header.Get("Content-Type"), meta: metaOf(r.Header)}
		s.mu.Unlock()
		writeXML(w, fmt.Sprintf(`<InitiateMultipartUploadResult><Bucket>%s</Bucket><Key>%s</Key>`+
			`<UploadId>%s</UploadId></InitiateMultipartUploadResult>`, s.bucket, key, id))
	case r.Method == http.MethodPut && q.Has("uploadId"):
		data, err := body(r)
		n, _ := strconv.Atoi(q.Get("partNumber"))
		s.mu.Lock()
		up, ok := s.uploads[q.Get("uploadId")]
		if ok && err == nil {
			up.parts[n] = data
		}
		s.mu.Unlock()
		if !ok || err != nil {
			fail(w, http.StatusBadRequest, "InvalidRequest", "no such upload, or a broken body")
			return
		}
		w.Header().Set("ETag", etag(data))
	case r.Method == http.MethodPost && q.Has("uploadId"):
		s.mu.Lock()
		up, ok := s.uploads[q.Get("uploadId")]
		delete(s.uploads, q.Get("uploadId"))
		if !ok {
			s.mu.Unlock()
			fail(w, http.StatusNotFound, "NoSuchUpload", "no such upload")
			return
		}
		var all []byte
		for i := 1; i <= len(up.parts); i++ {
			all = append(all, up.parts[i]...)
		}
		s.objects[key] = &object{data: all, contentType: up.contentType, meta: up.meta, modified: time.Now()}
		s.mu.Unlock()
		writeXML(w, fmt.Sprintf(`<CompleteMultipartUploadResult><Bucket>%s</Bucket><Key>%s</Key>`+
			`<ETag>%s</ETag></CompleteMultipartUploadResult>`, s.bucket, key, etag(all)))
	case r.Method == http.MethodDelete && q.Has("uploadId"):
		s.mu.Lock()
		delete(s.uploads, q.Get("uploadId"))
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		fail(w, http.StatusNotImplemented, "NotImplemented", r.Method)
	}
}

// object serves the requests on one object.
func (s *Server) object(w http.ResponseWriter, r *http.Request, key, prefix string) {
	switch {
	case r.Method == http.MethodPut && r.Header.Get("X-Amz-Copy-Source") != "":
		s.copyObject(w, r, key, prefix)
	case r.Method == http.MethodPut:
		data, err := body(r)
		if err != nil {
			fail(w, http.StatusBadRequest, "IncompleteBody", err.Error())
			return
		}
		s.mu.Lock()
		s.objects[key] = &object{data: data, contentType: r.Header.Get("Content-Type"), meta: metaOf(r.Header),
			modified: time.Now()}
		s.mu.Unlock()
		w.Header().Set("ETag", etag(data))
	case r.Method == http.MethodHead || r.Method == http.MethodGet:
		s.mu.Lock()
		o := s.objects[key]
		s.mu.Unlock()
		if o == nil {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			fail(w, http.StatusNotFound, "NoSuchKey", "no such key")
			return
		}
		maps.Copy(w.Header(), o.meta)
		w.Header().Set("Content-Type", o.contentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(o.data)))
		w.Header().Set("ETag", etag(o.data))
		w.Header().Set("Last-Modified", o.modified.UTC().Format(http.TimeFormat))
		if r.Method == http.MethodGet {
			_, _ = w.Write(o.data)
		}
	case r.Method == http.MethodDelete:
		s.mu.Lock()
		delete(s.objects, key)
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		fail(w, http.StatusNotImplemented, "NotImplemented", r.Method)
	}
}

func (s *Server) copyObject(w http.ResponseWriter, r *http.Request, key, prefix string) {
	src, _ := url.PathUnescape(strings.TrimPrefix(r.Header.Get("X-Amz-Copy-Source"), "/"))
	_, srcKey, _ := strings.Cut(src, "/")
	if !strings.HasPrefix(srcKey, prefix) {
		fail(w, http.StatusForbidden, "AccessDenied", "the source is outside the allowed prefix")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.objects[srcKey]
	if o == nil {
		fail(w, http.StatusNotFound, "NoSuchKey", "no such key")
		return
	}
	c := &object{data: o.data, contentType: o.contentType, meta: o.meta, modified: time.Now()}
	if r.Header.Get("X-Amz-Metadata-Directive") == "REPLACE" {
		c.meta, c.contentType = metaOf(r.Header), r.Header.Get("Content-Type")
	}
	s.objects[key] = c
	writeXML(w, fmt.Sprintf(`<CopyObjectResult><ETag>%s</ETag><LastModified>%s</LastModified></CopyObjectResult>`,
		etag(c.data), c.modified.UTC().Format(time.RFC3339)))
}

func (s *Server) list(w http.ResponseWriter, prefix string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	keys := make([]string, 0, len(s.objects))
	for k := range s.objects {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	_, _ = fmt.Fprintf(&b, `<ListBucketResult><Name>%s</Name><Prefix>%s</Prefix><KeyCount>%d</KeyCount>`+
		`<MaxKeys>1000</MaxKeys><IsTruncated>false</IsTruncated>`, s.bucket, prefix, len(keys))
	for _, k := range keys {
		o := s.objects[k]
		var esc bytes.Buffer
		_ = xml.EscapeText(&esc, []byte(k))
		_, _ = fmt.Fprintf(&b, `<Contents><Key>%s</Key><LastModified>%s</LastModified>`+
			`<ETag>%s</ETag><Size>%d</Size></Contents>`,
			esc.String(), o.modified.UTC().Format(time.RFC3339), etag(o.data), len(o.data))
	}
	b.WriteString(`</ListBucketResult>`)
	writeXML(w, b.String())
}

func metaOf(h http.Header) http.Header {
	m := http.Header{}
	for k, v := range h {
		if strings.HasPrefix(strings.ToLower(k), "x-amz-meta-") {
			m[k] = v
		}
	}
	return m
}

// body reads a request body, decoding aws-chunked (streaming signature) bodies.
func body(r *http.Request) ([]byte, error) {
	if !strings.HasPrefix(r.Header.Get("X-Amz-Content-Sha256"), "STREAMING-") {
		return io.ReadAll(r.Body)
	}
	br := bufio.NewReader(r.Body)
	var out []byte
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		size, err := strconv.ParseInt(strings.TrimSpace(strings.SplitN(line, ";", 2)[0]), 16, 64)
		if err != nil {
			return nil, fmt.Errorf("a broken chunk header %q", line)
		}
		if size == 0 {
			return out, nil // trailers, if any, follow; the fake ignores them
		}
		chunk := make([]byte, size+2)
		if _, err := io.ReadFull(br, chunk); err != nil {
			return nil, err
		}
		out = append(out, chunk[:size]...)
	}
}

func etag(data []byte) string {
	sum := md5.Sum(data) //nolint:gosec // S3 ETags are MD5 by definition
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

func writeXML(w http.ResponseWriter, s string) {
	w.Header().Set("Content-Type", "application/xml")
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+s)
}
