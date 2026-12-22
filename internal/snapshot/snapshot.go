// Package snapshot projects a signed APT or RPM directory tree from an OCI manifest.
package snapshot

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"sync"

	"github.com/opencontainers/go-digest"
	spec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/registry/remote"
)

const (
	maxManifestSize = 4 << 20
	aptArtifact     = "application/vnd.ocipkg.apt.index.v1"
	rpmArtifact     = "application/vnd.ocipkg.rpm.index.v1"
	aptSHA512       = "io.ocipkg.apt.sha512"
)

var ErrFileNotFound = errors.New("file not found in snapshot")

type Snapshot struct {
	repo     *remote.Repository
	digest   digest.Digest
	format   string
	maxBytes int64

	mu    sync.RWMutex
	files map[string]spec.Descriptor
}

func New(repo *remote.Repository, reference, format string, maxBytes int64) (*Snapshot, error) {
	d := digest.Digest(reference)
	if !validDigest(d) {
		return nil, errors.New("snapshot must be pinned to a SHA-256 manifest digest")
	}
	return &Snapshot{repo: repo, digest: d, format: format, maxBytes: maxBytes}, nil
}

func (s *Snapshot) Check(ctx context.Context) error {
	_, err := s.catalog(ctx)
	return err
}

func (s *Snapshot) Lookup(ctx context.Context, name string) (spec.Descriptor, error) {
	if !ValidPath(name) {
		return spec.Descriptor{}, ErrFileNotFound
	}
	files, err := s.catalog(ctx)
	if err != nil {
		return spec.Descriptor{}, err
	}
	desc, ok := files[name]
	if !ok {
		return spec.Descriptor{}, ErrFileNotFound
	}
	return desc, nil
}

// CopyVerified writes the blob to dst. Callers must discard dst on error.
func (s *Snapshot) CopyVerified(ctx context.Context, desc spec.Descriptor, dst io.Writer) error {
	body, err := s.repo.Blobs().Fetch(ctx, desc)
	if err != nil {
		return fmt.Errorf("fetch blob: %w", err)
	}
	defer body.Close()
	reader := content.NewVerifyReader(body, desc)
	if _, err := io.Copy(dst, reader); err != nil {
		return fmt.Errorf("copy blob: %w", err)
	}
	return reader.Verify()
}

func (s *Snapshot) catalog(ctx context.Context) (map[string]spec.Descriptor, error) {
	s.mu.RLock()
	files := s.files
	s.mu.RUnlock()
	if files != nil {
		return files, nil
	}
	desc, body, err := s.repo.FetchReference(ctx, s.digest.String())
	if err != nil {
		return nil, fmt.Errorf("fetch snapshot: %w", err)
	}
	defer body.Close()
	if desc.Digest != s.digest || desc.Size <= 0 || desc.Size > maxManifestSize ||
		desc.MediaType != spec.MediaTypeImageManifest {
		return nil, errors.New("unexpected snapshot manifest descriptor")
	}
	raw, err := content.ReadAll(body, desc)
	if err != nil {
		return nil, fmt.Errorf("verify snapshot: %w", err)
	}
	var manifest spec.Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, fmt.Errorf("decode snapshot: %w", err)
	}
	files, err = catalog(manifest, s.format, s.maxBytes)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.files = files
	s.mu.Unlock()
	return files, nil
}

func catalog(manifest spec.Manifest, format string, maxBytes int64) (map[string]spec.Descriptor, error) {
	if manifest.SchemaVersion != 2 || manifest.MediaType != spec.MediaTypeImageManifest ||
		manifest.ArtifactType != artifactType(format) ||
		manifest.Config.MediaType != spec.MediaTypeEmptyJSON || manifest.Config.Digest != spec.DescriptorEmptyJSON.Digest ||
		manifest.Config.Size != spec.DescriptorEmptyJSON.Size {
		return nil, errors.New("unexpected repository snapshot format")
	}
	files := make(map[string]spec.Descriptor, len(manifest.Layers))
	for _, layer := range manifest.Layers {
		name := layer.Annotations[spec.AnnotationTitle]
		if !ValidPath(name) || !validDigest(layer.Digest) || layer.Size < 0 ||
			layer.Size > maxBytes || layer.MediaType != fileMediaType(name) {
			return nil, fmt.Errorf("invalid layer in snapshot for %q", name)
		}
		if _, exists := files[name]; exists {
			return nil, fmt.Errorf("duplicate path in snapshot: %q", name)
		}
		files[name] = layer
	}
	if err := checkLayout(files, format); err != nil {
		return nil, err
	}
	if format == "apt" {
		for _, layer := range manifest.Layers {
			name := layer.Annotations[spec.AnnotationTitle]
			if !aptIndex(name) {
				continue
			}
			dir := path.Join(path.Dir(name), "by-hash")
			if err := addAlias(files, path.Join(dir, "SHA256", layer.Digest.Encoded()), layer); err != nil {
				return nil, err
			}
			if hash := layer.Annotations[aptSHA512]; hash != "" {
				if _, err := hex.DecodeString(hash); err != nil || len(hash) != 128 || strings.ToLower(hash) != hash {
					return nil, fmt.Errorf("invalid APT SHA-512 annotation on %q", name)
				}
				if err := addAlias(files, path.Join(dir, "SHA512", hash), layer); err != nil {
					return nil, err
				}
			}
		}
	}
	return files, nil
}

func addAlias(files map[string]spec.Descriptor, name string, layer spec.Descriptor) error {
	if other, ok := files[name]; ok && (other.Digest != layer.Digest || other.Size != layer.Size) {
		return fmt.Errorf("conflicting APT by-hash path: %q", name)
	}
	files[name] = layer
	return nil
}

func checkLayout(files map[string]spec.Descriptor, format string) error {
	switch format {
	case "apt":
		hasIndex := false
		for name := range files {
			dir := path.Dir(name)
			if !aptIndex(name) {
				continue
			}
			parts := strings.Split(dir, "/")
			suite := path.Join(parts[0], parts[1])
			if !hasFile(files, suite+"/InRelease") &&
				!(hasFile(files, suite+"/Release") && hasFile(files, suite+"/Release.gpg")) {
				return fmt.Errorf("APT suite %q is missing signed release metadata", suite)
			}
			hasIndex = true
		}
		if hasIndex {
			return nil
		}
		return errors.New("APT snapshot needs at least one dists/<suite>/<component>/binary-*/Packages index")
	case "rpm":
		hasIndex := false
		for name := range files {
			if path.Base(name) != "repomd.xml" || path.Base(path.Dir(name)) != "repodata" {
				continue
			}
			if !hasFile(files, name+".asc") {
				return fmt.Errorf("RPM metadata %q is missing its .asc signature", name)
			}
			hasIndex = true
		}
		if hasIndex {
			return nil
		}
		return errors.New("RPM snapshot needs at least one repodata/repomd.xml")
	default:
		return errors.New("unsupported repository format")
	}
}

func hasFile(files map[string]spec.Descriptor, name string) bool {
	desc, ok := files[name]
	return ok && desc.Size > 0
}

func aptIndex(name string) bool {
	parts := strings.Split(name, "/")
	if len(parts) != 5 || parts[0] != "dists" || !strings.HasPrefix(parts[3], "binary-") {
		return false
	}
	switch parts[4] {
	case "Packages", "Packages.gz", "Packages.xz":
		return true
	default:
		return false
	}
}

func artifactType(format string) string {
	switch format {
	case "apt":
		return aptArtifact
	case "rpm":
		return rpmArtifact
	default:
		return ""
	}
}

func fileMediaType(name string) string {
	switch path.Ext(name) {
	case ".deb":
		return "application/vnd.debian.binary-package"
	case ".rpm":
		return "application/x-rpm"
	default:
		return "application/octet-stream"
	}
}

func validDigest(d digest.Digest) bool {
	return strings.HasPrefix(d.String(), "sha256:") && d.Validate() == nil
}

func ValidPath(name string) bool {
	if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\?#%") {
		return false
	}
	for _, r := range name {
		if r < 32 || r == 127 {
			return false
		}
	}
	return true
}
