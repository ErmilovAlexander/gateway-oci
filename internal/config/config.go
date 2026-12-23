package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"time"

	"go.yaml.in/yaml/v3"
)

const DefaultPath = "/etc/ocipkg/gateway.yaml"
const DefaultMaxFileBytes = 10 << 30

type Config struct {
	Server       Server                `yaml:"server"`
	Registries   map[string]Registry   `yaml:"registries"`
	Repositories map[string]Repository `yaml:"repositories"`
}

type Server struct {
	Listen              string        `yaml:"listen"`
	TLSCertFile         string        `yaml:"tlsCertFile"`
	TLSKeyFile          string        `yaml:"tlsKeyFile"`
	StagingDir          string        `yaml:"stagingDir"`
	MaxFileBytes        int64         `yaml:"maxFileBytes"`
	ConcurrentDownloads int           `yaml:"concurrentDownloads"`
	DownloadTimeout     time.Duration `yaml:"downloadTimeout"`
}

type Registry struct {
	Endpoint    string `yaml:"endpoint"`
	CAFile      string `yaml:"caFile"`
	UsernameEnv string `yaml:"usernameEnv"`
	PasswordEnv string `yaml:"passwordEnv"`
}

type Repository struct {
	Format      string     `yaml:"format"`
	Registry    string     `yaml:"registry"`
	OCIPath     string     `yaml:"ociPath"`
	Snapshot    string     `yaml:"snapshot"`
	Access      string     `yaml:"access"`
	BasicUser   string     `yaml:"basicUser"`
	PasswordEnv string     `yaml:"passwordEnv"`
	AutoIndex   *AutoIndex `yaml:"autoIndex"`
}

type AutoIndex struct {
	Distribution string        `yaml:"distribution"`
	Architecture string        `yaml:"architecture"`
	SigningKey   string        `yaml:"signingKey"`
	GPGHome      string        `yaml:"gpgHome"`
	Interval     time.Duration `yaml:"interval"`
}

var repoName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

func Load(filename string) (Config, error) {
	cfg := Config{Server: Server{
		Listen: "127.0.0.1:8080", MaxFileBytes: DefaultMaxFileBytes,
		ConcurrentDownloads: 4, DownloadTimeout: 15 * time.Minute,
	}}
	f, err := os.Open(filename)
	if err != nil {
		return Config{}, err
	}
	defer f.Close()
	d := yaml.NewDecoder(f)
	d.KnownFields(true)
	if err := d.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode configuration: %w", err)
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("configuration must contain exactly one YAML document")
	}
	cfg.Server.Listen = envOr("OCIPKG_LISTEN", cfg.Server.Listen)
	if (cfg.Server.TLSCertFile == "") != (cfg.Server.TLSKeyFile == "") {
		return Config{}, errors.New("server TLS certificate and key must be set together")
	}
	if cfg.Server.Listen == "" || cfg.Server.MaxFileBytes <= 0 ||
		cfg.Server.ConcurrentDownloads <= 0 || cfg.Server.DownloadTimeout <= 0 {
		return Config{}, errors.New("server listen address and positive download limits are required")
	}
	if len(cfg.Repositories) == 0 {
		return Config{}, errors.New("at least one repository is required")
	}
	for name, repo := range cfg.Repositories {
		if !repoName.MatchString(name) || (repo.Format != "apt" && repo.Format != "rpm") {
			return Config{}, fmt.Errorf("repository %q needs a valid route name and format apt or rpm", name)
		}
		if _, ok := cfg.Registries[repo.Registry]; !ok {
			return Config{}, fmt.Errorf("repository %q references unknown registry %q", name, repo.Registry)
		}
		if repo.OCIPath == "" {
			return Config{}, fmt.Errorf("repository %q requires ociPath", name)
		}
	}
	return cfg, nil
}

func envOr(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	return fallback
}
