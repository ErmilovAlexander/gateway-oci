// Package indexer reconciles packages in OCI with signed local repository indexes.
package indexer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/opencontainers/go-digest"
	spec "github.com/opencontainers/image-spec/specs-go/v1"
	"ocipkg.local/gateway/internal/config"
	"ocipkg.local/gateway/internal/packageoci"
	"ocipkg.local/gateway/internal/snapshot"
	"oras.land/oras-go/v2/registry/remote"
)

var ErrNotReady = errors.New("automatic repository index is not ready")
var routeSegment = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

type Index struct {
	repo     *remote.Repository
	settings config.AutoIndex
	format   string
	staging  string
	maxBytes int64

	mu          sync.RWMutex
	generations []*generation
}

type generation struct {
	root     string
	tags     []string
	packages map[string]packageFile
	files    map[string]indexFile
}

type packageFile struct {
	layer spec.Descriptor
	meta  packageoci.Metadata
	info  packageoci.PackageInfo
}

type indexFile struct {
	path string
	desc spec.Descriptor
}

func New(repo *remote.Repository, format, staging string, maxBytes int64, settings config.AutoIndex) (*Index, error) {
	if !routeSegment.MatchString(settings.Distribution) || !routeSegment.MatchString(settings.Architecture) {
		return nil, errors.New("autoIndex requires a distribution and architecture")
	}
	if settings.Architecture == "all" || settings.Architecture == "noarch" {
		return nil, errors.New("autoIndex architecture must be the target machine architecture")
	}
	if settings.SigningKey == "" || settings.GPGHome == "" {
		return nil, errors.New("autoIndex requires signingKey and gpgHome")
	}
	if settings.Interval == 0 {
		settings.Interval = time.Minute
	}
	if settings.Interval < 0 {
		return nil, errors.New("autoIndex interval must be positive")
	}
	if format != "apt" && format != "rpm" {
		return nil, fmt.Errorf("unknown repository format %q", format)
	}
	if _, err := exec.LookPath("gpg"); err != nil {
		return nil, fmt.Errorf("automatic %s index requires gpg: %w", format, err)
	}
	home, err := filepath.Abs(settings.GPGHome)
	if err != nil {
		return nil, err
	}
	settings.GPGHome = home
	return &Index{repo: repo, settings: settings, format: format, staging: staging, maxBytes: maxBytes}, nil
}

// Run makes the first index at startup, then reconciles periodically. A failed
// refresh leaves the previous signed generation available.
func (i *Index) Run(ctx context.Context, logger *slog.Logger, name string) {
	defer i.close()
	for {
		refresh, cancel := context.WithTimeout(ctx, 30*time.Minute)
		changed, err := i.reconcile(refresh)
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			logger.Warn("automatic index refresh failed", "repository", name, "error", err)
		} else if changed {
			logger.Info("repository index activated", "repository", name, "packages", len(i.generations[0].packages))
		}
		timer := time.NewTimer(i.settings.Interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (i *Index) Ready() bool {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return len(i.generations) != 0
}

// Open returns a nil file for a package whose bytes are held in the registry.
func (i *Index) Open(name string) (*os.File, spec.Descriptor, error) {
	if !snapshot.ValidPath(name) {
		return nil, spec.Descriptor{}, snapshot.ErrFileNotFound
	}
	i.mu.RLock()
	defer i.mu.RUnlock()
	if len(i.generations) == 0 {
		return nil, spec.Descriptor{}, ErrNotReady
	}
	recent := i.generations[:1]
	if immutablePath(name) {
		recent = i.generations
	}
	for _, candidate := range recent {
		if file, ok := candidate.files[name]; ok {
			if file.path == "" {
				return nil, file.desc, nil
			}
			opened, err := os.Open(filepath.Join(candidate.root, filepath.FromSlash(file.path)))
			return opened, file.desc, err
		}
	}
	return nil, spec.Descriptor{}, snapshot.ErrFileNotFound
}

func (i *Index) CopyPackage(ctx context.Context, desc spec.Descriptor, output io.Writer) error {
	return packageoci.CopyVerified(ctx, i.repo, desc, output)
}

func (i *Index) reconcile(ctx context.Context) (bool, error) {
	var tags []string
	err := i.repo.Tags(ctx, "", func(page []string) error {
		for _, tag := range page {
			if _, ok := packageoci.DigestFromTag(tag); ok {
				tags = append(tags, tag)
			}
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("list package tags: %w", err)
	}
	slices.Sort(tags)
	tags = slices.Compact(tags)
	var previous *generation
	if len(i.generations) > 0 {
		previous = i.generations[0]
		if slices.Equal(tags, previous.tags) {
			return false, nil
		}
	}
	root, err := os.MkdirTemp(i.staging, "ocipkg-index-*")
	if err != nil {
		return false, err
	}
	next := &generation{
		root: root, tags: tags, packages: map[string]packageFile{}, files: map[string]indexFile{},
	}
	if err := i.collect(ctx, next, previous); err != nil {
		os.RemoveAll(root)
		return false, err
	}
	if err := i.generate(ctx, next); err != nil {
		os.RemoveAll(root)
		return false, err
	}
	i.activate(next)
	return true, nil
}

func (i *Index) collect(ctx context.Context, next, previous *generation) error {
	identities := map[string]digest.Digest{}
	contents := map[digest.Digest]bool{}
	legacy := map[digest.Digest]string{}
	for _, tag := range next.tags {
		var pkg packageFile
		var reused bool
		if previous != nil {
			pkg, reused = previous.packages[tag]
		}
		if !reused {
			ref, _ := packageoci.DigestFromTag(tag)
			layers, err := packageoci.Describe(ctx, i.repo, ref, i.format, i.maxBytes)
			if err != nil {
				return fmt.Errorf("read package %s: %w", tag, err)
			}
			if layers.Metadata.Digest == "" {
				legacy[layers.Package.Digest] = tag
				continue
			}
			pkg.layer = layers.Package
			if contents[pkg.layer.Digest] {
				continue
			}
			pkg.meta, err = packageoci.ReadMetadata(ctx, i.repo, layers.Metadata)
			if err != nil {
				return fmt.Errorf("read metadata for %s: %w", tag, err)
			}
			pkg.info, err = pkg.meta.Validate(i.format, pkg.layer)
			if err != nil {
				return fmt.Errorf("validate metadata for %s: %w", tag, err)
			}
		}
		if contents[pkg.layer.Digest] {
			continue
		}
		contents[pkg.layer.Digest] = true
		arch := pkg.info.Architecture
		independent := "all"
		if i.format == "rpm" {
			independent = "noarch"
		}
		if arch != i.settings.Architecture && arch != independent {
			// A single repository can publish packages for several architectures.
			next.packages[tag] = pkg
			continue
		}
		if old, ok := identities[pkg.info.Identity]; ok && old != pkg.layer.Digest {
			return fmt.Errorf("repository has different package bytes for %s", pkg.info.Identity)
		}
		identities[pkg.info.Identity] = pkg.layer.Digest
		next.packages[tag] = pkg
		next.files[i.packagePath(pkg.layer)] = indexFile{desc: pkg.layer}
	}
	for sha, tag := range legacy {
		if !contents[sha] {
			return fmt.Errorf("package %s has no index metadata: publish it again with ocipkg push", tag)
		}
	}
	return nil
}

func (i *Index) packagePath(desc spec.Descriptor) string {
	subpath := packageoci.RelativePath(i.format, desc)
	if i.format == "apt" {
		return subpath
	}
	return path.Join(i.settings.Distribution, i.settings.Architecture, subpath)
}

func (i *Index) activate(next *generation) {
	i.mu.Lock()
	i.generations = append([]*generation{next}, i.generations...)
	var expired []*generation
	if len(i.generations) > 3 {
		expired = i.generations[3:]
		i.generations = i.generations[:3]
	}
	i.mu.Unlock()
	for _, gen := range expired {
		os.RemoveAll(gen.root)
	}
}

func (i *Index) close() {
	i.mu.Lock()
	defer i.mu.Unlock()
	for _, gen := range i.generations {
		os.RemoveAll(gen.root)
	}
	i.generations = nil
}

func immutablePath(name string) bool {
	if strings.Contains(name, "/by-hash/") || strings.HasPrefix(name, "pool/main/") ||
		strings.Contains(name, "/Packages/") {
		return true
	}
	if path.Base(path.Dir(name)) == "repodata" {
		return !strings.HasPrefix(path.Base(name), "repomd.xml")
	}
	return false
}
