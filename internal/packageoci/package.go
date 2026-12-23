// Package packageoci stores original Linux packages as individual OCI artifacts.
package packageoci

import (
	"bytes"
	"context"
	_ "crypto/sha256" // register SHA-256 for go-digest
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go"
	spec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote"
)

const TagPrefix = "pkg-"

var filenamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+~:-]*$`)

type Artifact struct {
	Tag    string        `json:"tag"`
	Digest digest.Digest `json:"digest"`
}

type Layers struct {
	Package  spec.Descriptor
	Metadata spec.Descriptor
}

func Publish(ctx context.Context, repo *remote.Repository, filename, format string, limit int64) (Artifact, error) {
	extension, mediaType, artifactType := packageTypes(format)
	name := filepath.Base(filename)
	if !validFilename(name, extension) || artifactType == "" {
		return Artifact{}, fmt.Errorf("invalid %s package filename %q", format, name)
	}
	file, err := os.Open(filename)
	if err != nil {
		return Artifact{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return Artifact{}, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limit {
		return Artifact{}, errors.New("expected a nonempty regular package within the file size limit")
	}
	hash := digest.SHA256.Digester()
	size, err := io.Copy(hash.Hash(), io.LimitReader(file, info.Size()))
	if err != nil {
		return Artifact{}, err
	}
	if size != info.Size() {
		return Artifact{}, errors.New("package size changed while reading")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return Artifact{}, err
	}
	layer := spec.Descriptor{
		MediaType: mediaType, Digest: hash.Digest(), Size: size,
		Annotations: map[string]string{spec.AnnotationTitle: name},
	}
	meta, err := extractMetadata(ctx, file, format, layer)
	if err != nil {
		return Artifact{}, err
	}
	if _, err := meta.Validate(format, layer); err != nil {
		return Artifact{}, err
	}
	metadata, err := json.Marshal(meta)
	if err != nil {
		return Artifact{}, err
	}
	if len(metadata) > MaxMetadataBytes {
		return Artifact{}, errors.New("package metadata exceeds size limit")
	}
	metadataLayer := content.NewDescriptorFromBytes(MetadataMediaType, metadata)
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return Artifact{}, err
	}
	manifest := spec.Manifest{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: spec.MediaTypeImageManifest, ArtifactType: artifactType,
		Config: spec.DescriptorEmptyJSON, Layers: []spec.Descriptor{layer, metadataLayer},
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		return Artifact{}, err
	}
	desc := content.NewDescriptorFromBytes(spec.MediaTypeImageManifest, data)
	result := Artifact{Tag: TagPrefix + desc.Digest.Encoded(), Digest: desc.Digest}
	found, err := repo.Resolve(ctx, result.Tag)
	switch {
	case err == nil && found.Digest == desc.Digest:
		return result, nil
	case err == nil:
		return Artifact{}, errors.New("content-addressed package tag points to unexpected content")
	case !errors.Is(err, errdef.ErrNotFound):
		return Artifact{}, err
	}
	if err := pushBlob(ctx, repo, manifest.Config, bytes.NewReader(manifest.Config.Data)); err != nil {
		return Artifact{}, err
	}
	if err := pushBlob(ctx, repo, layer, file); err != nil {
		return Artifact{}, err
	}
	if err := pushBlob(ctx, repo, metadataLayer, bytes.NewReader(metadata)); err != nil {
		return Artifact{}, err
	}
	if err := repo.PushReference(ctx, desc, bytes.NewReader(data), result.Tag); err != nil {
		if found, resolveErr := repo.Resolve(ctx, result.Tag); resolveErr != nil || found.Digest != desc.Digest {
			return Artifact{}, err
		}
	}
	return result, nil
}

// DigestFromTag recognises content-addressed tags and pins subsequent reads.
func DigestFromTag(tag string) (digest.Digest, bool) {
	hex, ok := strings.CutPrefix(tag, TagPrefix)
	d := digest.Digest("sha256:" + hex)
	return d, ok && d.Validate() == nil
}

func Describe(ctx context.Context, repo *remote.Repository, ref digest.Digest, format string, limit int64) (Layers, error) {
	desc, body, err := repo.FetchReference(ctx, ref.String())
	if err != nil {
		return Layers{}, err
	}
	defer body.Close()
	if desc.Digest != ref || desc.MediaType != spec.MediaTypeImageManifest || desc.Size <= 0 || desc.Size > 64<<10 {
		return Layers{}, errors.New("unexpected package manifest descriptor")
	}
	raw, err := content.ReadAll(body, desc)
	if err != nil {
		return Layers{}, err
	}
	var manifest spec.Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return Layers{}, err
	}
	extension, mediaType, artifactType := packageTypes(format)
	if manifest.SchemaVersion != 2 || manifest.ArtifactType != artifactType || len(manifest.Layers) < 1 || len(manifest.Layers) > 2 {
		return Layers{}, fmt.Errorf("expected a single %s package", format)
	}
	layer := manifest.Layers[0]
	if layer.MediaType != mediaType || !strings.HasPrefix(layer.Digest.String(), "sha256:") ||
		layer.Digest.Validate() != nil || layer.Size <= 0 || layer.Size > limit ||
		!validFilename(layer.Annotations[spec.AnnotationTitle], extension) {
		return Layers{}, errors.New("invalid package layer")
	}
	result := Layers{Package: layer}
	if len(manifest.Layers) == 2 {
		meta := manifest.Layers[1]
		if meta.MediaType != MetadataMediaType || !strings.HasPrefix(meta.Digest.String(), "sha256:") ||
			meta.Digest.Validate() != nil || meta.Size <= 0 || meta.Size > MaxMetadataBytes {
			return Layers{}, errors.New("invalid package metadata layer")
		}
		result.Metadata = meta
	}
	return result, nil
}

func ReadMetadata(ctx context.Context, repo *remote.Repository, desc spec.Descriptor) (Metadata, error) {
	body, err := repo.Blobs().Fetch(ctx, desc)
	if err != nil {
		return Metadata{}, err
	}
	defer body.Close()
	data, err := content.ReadAll(body, desc)
	if err != nil {
		return Metadata{}, err
	}
	var result Metadata
	err = json.Unmarshal(data, &result)
	return result, err
}

func CopyVerified(ctx context.Context, repo *remote.Repository, desc spec.Descriptor, output io.Writer) error {
	body, err := repo.Blobs().Fetch(ctx, desc)
	if err != nil {
		return err
	}
	defer body.Close()
	reader := content.NewVerifyReader(body, desc)
	if _, err := io.Copy(output, reader); err != nil {
		return err
	}
	return reader.Verify()
}

func packageTypes(format string) (extension, mediaType, artifactType string) {
	switch format {
	case "apt":
		return ".deb", "application/vnd.debian.binary-package", "application/vnd.ocipkg.deb.v1"
	case "rpm":
		return ".rpm", "application/x-rpm", "application/vnd.ocipkg.rpm.v1"
	default:
		return "", "", ""
	}
}

func validFilename(name, extension string) bool {
	return filepath.Ext(name) == extension && len(name) <= 200 && filenamePattern.MatchString(name)
}

func pushBlob(ctx context.Context, repo *remote.Repository, desc spec.Descriptor, source io.Reader) error {
	exists, err := repo.Blobs().Exists(ctx, desc)
	if err != nil || exists {
		return err
	}
	return repo.Blobs().Push(ctx, desc, source)
}
