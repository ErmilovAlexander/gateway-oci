package registry

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"

	"ocipkg.local/gateway/internal/config"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
)

type Registry struct {
	endpoint *url.URL
	client   *auth.Client
}

func New(cfg config.Registry) (*Registry, error) {
	if (cfg.UsernameEnv == "") != (cfg.PasswordEnv == "") {
		return nil, errors.New("registry usernameEnv and passwordEnv must be set together")
	}
	var username, password string
	if cfg.UsernameEnv != "" {
		username, password = os.Getenv(cfg.UsernameEnv), os.Getenv(cfg.PasswordEnv)
		if username == "" || password == "" {
			return nil, errors.New("registry credential environment variables must be nonempty")
		}
	}
	return NewWithCredentials(cfg.Endpoint, cfg.CAFile, username, password)
}

func NewWithCredentials(address, caFile, username, password string) (*Registry, error) {
	endpoint, err := url.Parse(address)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil ||
		(endpoint.Path != "" && endpoint.Path != "/") || endpoint.RawQuery != "" ||
		endpoint.ForceQuery || endpoint.Fragment != "" {
		return nil, errors.New("registry endpoint must be a URL with a host and without credentials, path or query")
	}
	if endpoint.Scheme != "https" {
		ip := net.ParseIP(endpoint.Hostname())
		if endpoint.Scheme != "http" || (ip == nil || !ip.IsLoopback()) {
			return nil, errors.New("registry endpoint requires HTTPS (HTTP is limited to loopback IPs for development)")
		}
	}
	if (username == "") != (password == "") {
		return nil, errors.New("registry requires both username and password when using credentials")
	}
	if username != "" && endpoint.Scheme != "https" {
		return nil, errors.New("registry credentials require HTTPS")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableCompression = true
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read registry CA: %w", err)
		}
		roots, err := x509.SystemCertPool()
		if err != nil {
			return nil, fmt.Errorf("load system roots: %w", err)
		}
		if !roots.AppendCertsFromPEM(pem) {
			return nil, errors.New("registry CA file has no PEM certificates")
		}
		transport.TLSClientConfig.RootCAs = roots
	}
	client := &auth.Client{
		Client: &http.Client{Transport: transport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many registry redirects")
			}
			if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
				return errors.New("registry redirect attempted to downgrade HTTPS")
			}
			return nil
		}},
		Cache:      auth.NewCache(),
		Credential: auth.StaticCredential(endpoint.Host, auth.Credential{Username: username, Password: password}),
	}
	return &Registry{endpoint: endpoint, client: client}, nil
}

func (r *Registry) Repository(ociPath string) (*remote.Repository, error) {
	if !strings.Contains(ociPath, "/") || strings.ContainsAny(ociPath, ":@") {
		return nil, errors.New("ociPath must be a project/repository path without a tag or digest")
	}
	repo, err := remote.NewRepository(r.endpoint.Host + "/" + ociPath)
	if err != nil {
		return nil, err
	}
	repo.Client = r.client
	repo.PlainHTTP = r.endpoint.Scheme == "http"
	return repo, nil
}
