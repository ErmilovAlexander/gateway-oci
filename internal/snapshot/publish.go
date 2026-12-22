package snapshot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go"
	spec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote"
)

type Published struct {
	Repository string        `json:"repository"`
	Tag        string        `json:"tag"`
	Digest     digest.Digest `json:"digest"`
}

// Publish takes a finished, signed repository tree which must remain unchanged
// while it is being published. The tag is derived from the exact manifest bytes.
func Publish(ctx context.Context, repo *remote.Repository, root, format string, maxBytes int64) (Published, error) {
	source, err := os.OpenRoot(root)
	if err != nil {
		return Published{}, fmt.Errorf("open snapshot directory: %w", err)
	}
	defer source.Close()
	tree := source.FS()
	manifest := spec.Manifest{
		Versioned:    specs.Versioned{SchemaVersion: 2},
		MediaType:    spec.MediaTypeImageManifest,
		ArtifactType: artifactType(format),
		Config:       spec.DescriptorEmptyJSON,
	}
	err = fs.WalkDir(tree, ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() || !ValidPath(name) {
			return fmt.Errorf("snapshot path must be a regular file: %q", name)
		}
		desc, err := describe(ctx, tree, name, maxBytes)
		if err != nil {
			return fmt.Errorf("describe %q: %w", name, err)
		}
		manifest.Layers = append(manifest.Layers, desc)
		return nil
	})
	if err != nil {
		return Published{}, err
	}
	if _, err := catalog(manifest, format, maxBytes); err != nil {
		return Published{}, err
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		return Published{}, err
	}
	if len(raw) > maxManifestSize {
		return Published{}, fmt.Errorf("snapshot manifest exceeds %d bytes", maxManifestSize)
	}
	desc := spec.Descriptor{
		MediaType: manifest.MediaType,
		Digest:    digest.FromBytes(raw),
		Size:      int64(len(raw)),
	}
	result := Published{
		Repository: repo.Reference.Registry + "/" + repo.Reference.Repository,
		Tag:        "snapshot-" + desc.Digest.Encoded(),
		Digest:     desc.Digest,
	}
	found, err := repo.Resolve(ctx, result.Tag)
	switch {
	case err == nil && found.Digest == desc.Digest:
		return result, nil
	case err == nil:
		return Published{}, errors.New("snapshot tag points to unexpected content")
	case !errors.Is(err, errdef.ErrNotFound):
		return Published{}, fmt.Errorf("resolve snapshot tag: %w", err)
	}
	if err := pushBlob(ctx, repo, manifest.Config, bytes.NewReader(manifest.Config.Data)); err != nil {
		return Published{}, fmt.Errorf("push snapshot config: %w", err)
	}
	for _, layer := range manifest.Layers {
		name := layer.Annotations[spec.AnnotationTitle]
		f, err := tree.Open(name)
		if err != nil {
			return Published{}, err
		}
		err = pushBlob(ctx, repo, layer, f)
		f.Close()
		if err != nil {
			return Published{}, fmt.Errorf("push %q: %w", name, err)
		}
	}
	if err := repo.PushReference(ctx, desc, bytes.NewReader(raw), result.Tag); err != nil {
		// An immutable tag can already exist after a concurrent identical
		// publication or after a lost response from the registry.
		found, resolveErr := repo.Resolve(ctx, result.Tag)
		if resolveErr != nil || found.Digest != desc.Digest {
			return Published{}, fmt.Errorf("push snapshot manifest: %w", err)
		}
	}
	return result, nil
}

func describe(ctx context.Context, tree fs.FS, name string, maxBytes int64) (spec.Descriptor, error) {
	f, err := tree.Open(name)
	if err != nil {
		return spec.Descriptor{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return spec.Descriptor{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxBytes {
		return spec.Descriptor{}, errors.New("expected a regular file within the configured maximum size")
	}
	hash := sha256.New()
	annotations := map[string]string{spec.AnnotationTitle: name}
	var sink io.Writer = hash
	byHash := sha512.New()
	isAPTIndex := aptIndex(name)
	if isAPTIndex {
		sink = io.MultiWriter(hash, byHash)
	}
	n, err := io.Copy(sink, io.LimitReader(contextReader{ctx: ctx, Reader: f}, info.Size()))
	if err != nil {
		return spec.Descriptor{}, err
	}
	if n != info.Size() {
		return spec.Descriptor{}, errors.New("source file size changed during publication")
	}
	if isAPTIndex {
		annotations[aptSHA512] = hex.EncodeToString(byHash.Sum(nil))
	}
	return spec.Descriptor{
		MediaType:   fileMediaType(name),
		Digest:      digest.NewDigestFromEncoded(digest.SHA256, hex.EncodeToString(hash.Sum(nil))),
		Size:        n,
		Annotations: annotations,
	}, nil
}

func pushBlob(ctx context.Context, repo *remote.Repository, desc spec.Descriptor, data io.Reader) error {
	exists, err := repo.Blobs().Exists(ctx, desc)
	if err != nil || exists {
		return err
	}
	return repo.Blobs().Push(ctx, desc, data)
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}
