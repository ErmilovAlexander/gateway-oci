package gateway

import (
	"crypto/sha512"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go"
	spec "github.com/opencontainers/image-spec/specs-go/v1"
	"ocipkg.local/gateway/internal/config"
)

func TestPrivateSnapshotReads(t *testing.T) {
	const root = "/apt/debian/"
	const index = "dists/bookworm/main/binary-amd64/Packages"
	const packageName = "pool/a.deb"
	const contents = "test package bytes"

	desc := func(name, mediaType, payload string) spec.Descriptor {
		return spec.Descriptor{
			MediaType: mediaType, Digest: digest.FromString(payload), Size: int64(len(payload)),
			Annotations: map[string]string{spec.AnnotationTitle: name},
		}
	}
	indexDesc := desc(index, "application/octet-stream", "test index")
	indexHash := fmt.Sprintf("%x", sha512.Sum512([]byte("test index")))
	indexDesc.Annotations["io.ocipkg.apt.sha512"] = indexHash
	manifest, err := json.Marshal(spec.Manifest{
		Versioned:    specs.Versioned{SchemaVersion: 2},
		MediaType:    spec.MediaTypeImageManifest,
		ArtifactType: "application/vnd.ocipkg.apt.index.v1",
		Config:       spec.DescriptorEmptyJSON,
		Layers: []spec.Descriptor{
			desc("dists/bookworm/InRelease", "application/octet-stream", "signed release fixture"),
			indexDesc,
			desc(packageName, "application/vnd.debian.binary-package", contents),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	manifestDigest := digest.FromBytes(manifest)
	var upstreamRequests atomic.Int64
	var corrupt atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamRequests.Add(1)
		switch r.URL.Path {
		case "/v2/test/debian/manifests/" + manifestDigest.String():
			w.Header().Set("Content-Type", spec.MediaTypeImageManifest)
			w.Header().Set("Docker-Content-Digest", manifestDigest.String())
			w.Header().Set("Content-Length", fmt.Sprint(len(manifest)))
			w.Write(manifest)
		case "/v2/test/debian/blobs/" + indexDesc.Digest.String():
			io.WriteString(w, "test index")
		case "/v2/test/debian/blobs/" + digest.FromString(contents).String():
			payload := contents
			if corrupt.Load() {
				payload = strings.Repeat("x", len(payload))
			}
			io.WriteString(w, payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	t.Setenv("TEST_GATEWAY_READER", "test-reader-password")
	cfg := config.Config{
		Server: config.Server{
			StagingDir: t.TempDir(), MaxFileBytes: 1024, ConcurrentDownloads: 1, DownloadTimeout: 5 * time.Second,
		},
		Registries: map[string]config.Registry{"test": {Endpoint: upstream.URL}},
		Repositories: map[string]config.Repository{"debian": {
			Registry: "test", Format: "apt", OCIPath: "test/debian", Snapshot: manifestDigest.String(),
			Access: "basic", BasicUser: "reader", PasswordEnv: "TEST_GATEWAY_READER",
		}},
	}
	gw, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	handler := gw.Handler()
	request := func(method, name, password string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, root+name, nil)
		if password != "" {
			req.SetBasicAuth("reader", password)
		}
		for header, value := range headers {
			req.Header.Set(header, value)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}

	if w := request("GET", packageName, "wrong", map[string]string{"Range": "bytes=0-3"}); w.Code != 401 {
		t.Fatalf("private Range request without permission: got %d", w.Code)
	}
	if upstreamRequests.Load() != 0 {
		t.Fatal("an unauthorized request reached the registry")
	}
	if w := request("GET", packageName, "test-reader-password", map[string]string{"Range": "bytes=0-3"}); w.Code != 206 || w.Body.String() != "test" {
		t.Fatalf("verified Range request: got %d %q", w.Code, w.Body)
	}
	alias := "dists/bookworm/main/binary-amd64/by-hash/SHA256/" + indexDesc.Digest.Encoded()
	if w := request("GET", alias, "test-reader-password", nil); w.Code != 200 || w.Body.String() != "test index" {
		t.Fatalf("APT by-hash request: got %d %q", w.Code, w.Body)
	}
	alias512 := "dists/bookworm/main/binary-amd64/by-hash/SHA512/" + indexHash
	if w := request("GET", alias512, "test-reader-password", nil); w.Code != 200 || w.Body.String() != "test index" {
		t.Fatalf("APT SHA512 by-hash request: got %d %q", w.Code, w.Body)
	}
	if w := request("HEAD", packageName, "test-reader-password", nil); w.Code != 200 ||
		w.Header().Get("ETag") == "" || w.Body.Len() != 0 {
		t.Fatalf("package HEAD response: got %d %v %q", w.Code, w.Header(), w.Body)
	}
	if w := request("GET", alias, "", nil); w.Code != 401 {
		t.Fatalf("private index after manifest caching: got %d", w.Code)
	}
	corrupt.Store(true)
	if w := request(http.MethodGet, packageName, "test-reader-password", nil); w.Code != 502 ||
		strings.Contains(w.Body.String(), "xxxx") {
		t.Fatalf("corrupted blob was exposed: got %d %q", w.Code, w.Body)
	}
}
