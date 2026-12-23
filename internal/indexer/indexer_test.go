package indexer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go"
	spec "github.com/opencontainers/image-spec/specs-go/v1"
	"ocipkg.local/gateway/internal/config"
	"ocipkg.local/gateway/internal/packageoci"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/registry/remote"
)

func TestCollectFetchesOnlyMetadataUntilPackageRequested(t *testing.T) {
	const root = "/v2/test/packages"
	payload := []byte("example deb bytes")
	layer := content.NewDescriptorFromBytes("application/vnd.debian.binary-package", payload)
	layer.Annotations = map[string]string{spec.AnnotationTitle: "demo_1_amd64.deb"}
	filename := packageoci.RelativePath("apt", layer)
	metadata, err := json.Marshal(packageoci.Metadata{APT: fmt.Sprintf(
		"Package: demo\nVersion: 1\nArchitecture: amd64\nFilename: %s\nSHA256: %s\nSize: %d\n",
		filename, layer.Digest.Encoded(), layer.Size,
	)})
	if err != nil {
		t.Fatal(err)
	}
	meta := content.NewDescriptorFromBytes(packageoci.MetadataMediaType, metadata)
	manifest, err := json.Marshal(spec.Manifest{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: spec.MediaTypeImageManifest, ArtifactType: "application/vnd.ocipkg.deb.v1",
		Config: spec.DescriptorEmptyJSON, Layers: []spec.Descriptor{layer, meta},
	})
	if err != nil {
		t.Fatal(err)
	}
	ref := content.NewDescriptorFromBytes(spec.MediaTypeImageManifest, manifest)
	var metadataGets, packageGets atomic.Int64
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case root + "/manifests/" + ref.Digest.String():
			w.Header().Set("Content-Type", ref.MediaType)
			w.Header().Set("Docker-Content-Digest", ref.Digest.String())
			w.Write(manifest)
		case root + "/blobs/" + meta.Digest.String():
			metadataGets.Add(1)
			w.Write(metadata)
		case root + "/blobs/" + layer.Digest.String():
			packageGets.Add(1)
			w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer registry.Close()
	repo, err := remote.NewRepository(registry.Listener.Addr().String() + "/test/packages")
	if err != nil {
		t.Fatal(err)
	}
	repo.PlainHTTP = true
	index := &Index{repo: repo, format: "apt", maxBytes: 1024, settings: config.AutoIndex{Architecture: "amd64"}}
	first := &generation{
		tags:     []string{packageoci.TagPrefix + ref.Digest.Encoded()},
		packages: map[string]packageFile{}, files: map[string]indexFile{},
	}
	if err := index.collect(t.Context(), first, nil); err != nil {
		t.Fatal(err)
	}
	second := &generation{tags: first.tags, packages: map[string]packageFile{}, files: map[string]indexFile{}}
	if err := index.collect(t.Context(), second, first); err != nil {
		t.Fatal(err)
	}
	index.generations = []*generation{second}
	file, desc, err := index.Open(filename)
	if err != nil || file != nil || desc.Digest != layer.Digest || metadataGets.Load() != 1 || packageGets.Load() != 0 {
		t.Fatalf("indexed file: %v, %v, %v, metadata reads %d, package reads %d",
			file, desc, err, metadataGets.Load(), packageGets.Load())
	}
	var result bytes.Buffer
	if err := index.CopyPackage(t.Context(), desc, &result); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(result.Bytes(), payload) || packageGets.Load() != 1 {
		t.Fatalf("package request: body %q, reads %d", result.Bytes(), packageGets.Load())
	}
}

func TestReconcilePaginatesAndKeepsLastIndexOnFailure(t *testing.T) {
	const repository = "/v2/test/packages"
	tags := make([]string, 1000)
	for i := range tags {
		tags[i] = fmt.Sprintf("pkg-%064x", i+1)
	}
	var missing atomic.Bool
	var listings, blobRequests atomic.Int64
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != repository+"/tags/list" {
			blobRequests.Add(1)
			http.NotFound(w, r)
			return
		}
		listings.Add(1)
		page := append([]string{"snapshot-ignored"}, tags[:500]...)
		if r.URL.Query().Get("last") == "" {
			w.Header().Set("Link", "<"+repository+"/tags/list?last=previous>; rel=\"next\"")
		} else {
			page = append([]string{tags[499]}, tags[500:]...)
			if missing.Load() {
				page = append(page, fmt.Sprintf("pkg-%064x", len(tags)+1))
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"name": "test/packages", "tags": page})
	}))
	defer registry.Close()
	repo, err := remote.NewRepository(registry.Listener.Addr().String() + "/test/packages")
	if err != nil {
		t.Fatal(err)
	}
	repo.PlainHTTP = true
	root := t.TempDir()
	const file = "InRelease"
	if err := os.WriteFile(filepath.Join(root, file), []byte("last index"), 0o600); err != nil {
		t.Fatal(err)
	}
	index := &Index{
		repo: repo, staging: t.TempDir(), format: "apt", maxBytes: 1024,
		generations: []*generation{{
			root: root, tags: tags, files: map[string]indexFile{file: {path: file, desc: spec.Descriptor{Digest: digest.FromString("last index")}}},
		}},
	}
	changed, err := index.reconcile(t.Context())
	if changed || err != nil || listings.Load() != 2 || blobRequests.Load() != 0 {
		t.Fatalf("unchanged inventory: changed=%v err=%v tag pages=%d extra fetches=%d",
			changed, err, listings.Load(), blobRequests.Load())
	}

	missing.Store(true)
	changed, err = index.reconcile(t.Context())
	if changed || err == nil {
		t.Fatalf("missing manifest: changed=%v err=%v", changed, err)
	}
	opened, _, err := index.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	data, err := io.ReadAll(opened)
	if err != nil || string(data) != "last index" {
		t.Fatalf("previous index: %q, err=%v", data, err)
	}
}
