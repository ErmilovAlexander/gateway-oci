package gateway

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	spec "github.com/opencontainers/image-spec/specs-go/v1"
	"ocipkg.local/gateway/internal/config"
	"ocipkg.local/gateway/internal/indexer"
	"ocipkg.local/gateway/internal/registry"
	"ocipkg.local/gateway/internal/snapshot"
)

type repository struct {
	snapshot *snapshot.Snapshot
	index    *indexer.Index
	public   bool
	username [sha256.Size]byte
	password [sha256.Size]byte
}

type Gateway struct {
	repositories map[string]repository
	logger       *slog.Logger
	server       config.Server
	slots        chan struct{}
}

func New(cfg config.Config, logger *slog.Logger) (*Gateway, error) {
	g := &Gateway{
		repositories: make(map[string]repository, len(cfg.Repositories)),
		logger:       logger,
		server:       cfg.Server,
		slots:        make(chan struct{}, cfg.Server.ConcurrentDownloads),
	}
	registries := make(map[string]*registry.Registry, len(cfg.Registries))
	for name, settings := range cfg.Registries {
		client, err := registry.New(settings)
		if err != nil {
			return nil, fmt.Errorf("registry %q: %w", name, err)
		}
		registries[name] = client
	}
	for name, settings := range cfg.Repositories {
		remote, err := registries[settings.Registry].Repository(settings.OCIPath)
		if err != nil {
			return nil, fmt.Errorf("repository %q: %w", name, err)
		}
		var entry repository
		if settings.AutoIndex != nil {
			if settings.Snapshot != "" {
				return nil, fmt.Errorf("repository %q cannot specify both snapshot and autoIndex", name)
			}
			entry.index, err = indexer.New(remote, settings.Format, cfg.Server.StagingDir,
				cfg.Server.MaxFileBytes, *settings.AutoIndex)
		} else {
			entry.snapshot, err = snapshot.New(remote, settings.Snapshot, settings.Format, cfg.Server.MaxFileBytes)
		}
		if err != nil {
			return nil, fmt.Errorf("repository %q: %w", name, err)
		}
		switch settings.Access {
		case "public":
			if settings.BasicUser != "" || settings.PasswordEnv != "" {
				return nil, fmt.Errorf("public repository %q cannot specify Basic credentials", name)
			}
			entry.public = true
		case "basic":
			password := os.Getenv(settings.PasswordEnv)
			if settings.BasicUser == "" || strings.Contains(settings.BasicUser, ":") || password == "" {
				return nil, fmt.Errorf("repository %q requires basicUser and a nonempty passwordEnv", name)
			}
			entry.username = sha256.Sum256([]byte(settings.BasicUser))
			entry.password = sha256.Sum256([]byte(password))
		default:
			return nil, fmt.Errorf("repository %q requires access: basic or public", name)
		}
		g.repositories[settings.Format+"/"+name] = entry
	}
	return g, nil
}

// RunIndexers reconciles automatic repositories until ctx is canceled.
func (g *Gateway) RunIndexers(ctx context.Context) {
	var workers sync.WaitGroup
	for name, repo := range g.repositories {
		if repo.index != nil {
			workers.Go(func() { repo.index.Run(ctx, g.logger, name) })
		}
	}
	workers.Wait()
}

func (g *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /readyz", g.ready)
	mux.HandleFunc("GET /{format}/{repo}/{file...}", g.serveFile)
	return mux
}

func (g *Gateway) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	for name, repo := range g.repositories {
		if repo.index != nil {
			if !repo.index.Ready() {
				http.Error(w, "repository index not ready", http.StatusServiceUnavailable)
				return
			}
			continue
		}
		if err := repo.snapshot.Check(ctx); err != nil {
			g.logger.Warn("snapshot unavailable", "repository", name)
			http.Error(w, "repository snapshot unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	w.WriteHeader(http.StatusOK)
}

func (g *Gateway) serveFile(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("format") + "/" + r.PathValue("repo")
	repo, ok := g.repositories[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	if !repo.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Basic realm="ocipkg"`)
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), g.server.DownloadTimeout)
	defer cancel()
	select {
	case g.slots <- struct{}{}:
		defer func() { <-g.slots }()
	case <-ctx.Done():
		http.Error(w, "download capacity unavailable", http.StatusServiceUnavailable)
		return
	}
	filename := r.PathValue("file")
	if repo.index != nil {
		g.serveIndexedFile(ctx, w, r, name, filename, repo.index)
		return
	}
	desc, err := repo.snapshot.Lookup(ctx, filename)
	if errors.Is(err, snapshot.ErrFileNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		g.logger.Warn("snapshot lookup failed", "repository", name)
		http.Error(w, "repository snapshot unavailable", http.StatusBadGateway)
		return
	}
	g.serveBlob(ctx, w, r, name, filename, desc, repo.snapshot.CopyVerified)
}

func (g *Gateway) serveBlob(ctx context.Context, w http.ResponseWriter, r *http.Request, name, filename string,
	desc spec.Descriptor, fetch func(context.Context, spec.Descriptor, io.Writer) error,
) {
	if r.Method == http.MethodHead {
		// ServeContent only seeks for HEAD, since both media type and size are known.
		serveContent(w, r, filename, desc.MediaType, desc.Digest.String(), io.NewSectionReader(nil, 0, desc.Size))
		return
	}
	file, err := os.CreateTemp(g.server.StagingDir, "ocipkg-blob-*")
	if err != nil {
		g.logger.Error("cannot create staging file", "repository", name)
		http.Error(w, "download staging unavailable", http.StatusServiceUnavailable)
		return
	}
	defer func() {
		file.Close()
		if err := os.Remove(file.Name()); err != nil {
			g.logger.Warn("cannot remove staging file", "repository", name)
		}
	}()
	if err := fetch(ctx, desc, file); err != nil {
		g.logger.Warn("blob fetch or verification failed", "repository", name, "digest", desc.Digest)
		http.Error(w, "package repository content unavailable", http.StatusBadGateway)
		return
	}
	if _, err := file.Seek(0, 0); err != nil {
		http.Error(w, "cannot read staged content", http.StatusInternalServerError)
		return
	}
	serveContent(w, r, filename, desc.MediaType, desc.Digest.String(), file)
}

func (g *Gateway) serveIndexedFile(ctx context.Context, w http.ResponseWriter, r *http.Request, name, filename string, index *indexer.Index) {
	file, desc, err := index.Open(filename)
	switch {
	case errors.Is(err, snapshot.ErrFileNotFound):
		http.NotFound(w, r)
	case errors.Is(err, indexer.ErrNotReady):
		http.Error(w, "repository index not ready", http.StatusServiceUnavailable)
	case err != nil:
		g.logger.Warn("indexed file is unavailable", "file", filename)
		http.Error(w, "indexed file unavailable", http.StatusBadGateway)
	case file == nil:
		g.serveBlob(ctx, w, r, name, filename, desc, index.CopyPackage)
	default:
		defer file.Close()
		serveContent(w, r, filename, desc.MediaType, desc.Digest.String(), file)
	}
}

func serveContent(w http.ResponseWriter, r *http.Request, filename, mediaType, digest string, file io.ReadSeeker) {
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", `"`+digest+`"`)
	http.ServeContent(w, r, path.Base(filename), time.Time{}, file)
}

func (repo repository) authorized(r *http.Request) bool {
	if repo.public {
		return true
	}
	user, password, ok := r.BasicAuth()
	if !ok {
		return false
	}
	u := sha256.Sum256([]byte(user))
	p := sha256.Sum256([]byte(password))
	return subtle.ConstantTimeCompare(u[:], repo.username[:])&
		subtle.ConstantTimeCompare(p[:], repo.password[:]) == 1
}
