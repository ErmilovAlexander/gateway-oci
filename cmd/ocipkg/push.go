package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"ocipkg.local/gateway/internal/config"
	"ocipkg.local/gateway/internal/packageoci"
	"ocipkg.local/gateway/internal/registry"
)

func push(ctx context.Context, args []string, output io.Writer) error {
	flags := flag.NewFlagSet("push", flag.ContinueOnError)
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Usage\n  ocipkg push -repo NAME [-config FILE] [-dir DIRECTORY] [PACKAGE...]\n  ocipkg push -harbor URL -oci-path PROJECT/REPOSITORY [-dir DIRECTORY] [PACKAGE...]\n\nOptions")
		flags.PrintDefaults()
		fmt.Fprintln(flags.Output(), "\nInclude -dir, package paths, or both. Supply options before package paths.")
	}
	filename := flags.String("config", os.Getenv("OCIPKG_CONFIG"), "Gateway YAML file, defaults to "+config.DefaultPath+" with -repo (OCIPKG_CONFIG)")
	name := flags.String("repo", os.Getenv("OCIPKG_REPO"), "logical repository in the YAML file (OCIPKG_REPO)")
	dir := flags.String("dir", "", "recursively scan a directory for .deb or .rpm files")
	address := flags.String("harbor", "", "Harbor endpoint URL (HARBOR_ENDPOINT)")
	ociPath := flags.String("oci-path", "", "destination project/repository path (HARBOR_OCI_PATH)")
	caFile := flags.String("ca-file", "", "PEM file for the Harbor CA (HARBOR_CA_FILE in direct mode)")
	format := flags.String("format", "", "select apt or rpm; inferred from packages in direct mode")
	username := flags.String("username", "", "Harbor robot username; defaults to the configured variable or HARBOR_USERNAME")
	passwordFile := flags.String("password-file", os.Getenv("HARBOR_PASSWORD_FILE"), "read one password from a file (HARBOR_PASSWORD_FILE); default password source is HARBOR_PASSWORD or the variable set in YAML")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *dir == "" && flags.NArg() == 0 {
		return errors.New("push requires -dir or one or more package files")
	}

	var target config.Registry
	limit := int64(config.DefaultMaxFileBytes)
	requireCredentials := false
	if *name != "" {
		if *address != "" || *ociPath != "" {
			return errors.New("choose either -repo from YAML or -harbor and -oci-path")
		}
		cfg, err := config.Load(cmp.Or(*filename, config.DefaultPath))
		if err != nil {
			return err
		}
		repo, ok := cfg.Repositories[*name]
		if !ok {
			return fmt.Errorf("unknown repository %q", *name)
		}
		if *format != "" && *format != repo.Format {
			return fmt.Errorf("repository %q requires format %s", *name, repo.Format)
		}
		target = cfg.Registries[repo.Registry]
		requireCredentials = target.UsernameEnv != "" || target.PasswordEnv != ""
		*format, *ociPath, limit = repo.Format, repo.OCIPath, cfg.Server.MaxFileBytes
	} else {
		if *filename != "" {
			return errors.New("select a repository from the YAML file with -repo or OCIPKG_REPO")
		}
		target = config.Registry{
			Endpoint:    cmp.Or(*address, os.Getenv("HARBOR_ENDPOINT")),
			CAFile:      os.Getenv("HARBOR_CA_FILE"),
			UsernameEnv: "HARBOR_USERNAME",
			PasswordEnv: "HARBOR_PASSWORD",
		}
		*ociPath = cmp.Or(*ociPath, os.Getenv("HARBOR_OCI_PATH"))
		if target.Endpoint == "" || *ociPath == "" {
			return errors.New("direct mode requires -harbor and -oci-path or HARBOR_ENDPOINT and HARBOR_OCI_PATH")
		}
	}

	files, selectedFormat, err := collectPackages(*dir, flags.Args(), *format, limit)
	if err != nil {
		return err
	}
	if (target.UsernameEnv == "") != (target.PasswordEnv == "") {
		return errors.New("registry usernameEnv and passwordEnv must be set together")
	}
	user := cmp.Or(*username, os.Getenv(target.UsernameEnv))
	password := os.Getenv(target.PasswordEnv)
	if *passwordFile != "" {
		password, err = readPasswordFile(*passwordFile)
		if err != nil {
			return err
		}
	}
	if requireCredentials && (user == "" || password == "") {
		return errors.New("supply the username and password required by the registry configuration")
	}
	client, err := registry.NewWithCredentials(target.Endpoint, cmp.Or(*caFile, target.CAFile), user, password)
	if err != nil {
		return err
	}
	repo, err := client.Repository(*ociPath)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(output)
	for _, file := range files {
		result, err := packageoci.Publish(ctx, repo, file, selectedFormat, limit)
		if err != nil {
			return fmt.Errorf("push %q: %w", file, err)
		}
		if err := encoder.Encode(result); err != nil {
			return err
		}
	}
	return nil
}

func collectPackages(dir string, paths []string, format string, limit int64) ([]string, string, error) {
	if format != "" && format != "apt" && format != "rpm" {
		return nil, "", fmt.Errorf("unknown format %q; use apt or rpm", format)
	}
	candidates := append([]string(nil), paths...)
	if dir != "" {
		root, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return nil, "", err
		}
		info, err := os.Stat(root)
		if err != nil {
			return nil, "", err
		}
		if !info.IsDir() {
			return nil, "", fmt.Errorf("%q is not a directory", dir)
		}
		err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			kind := packageFormat(path)
			if entry.Type().IsRegular() && kind != "" && (format == "" || kind == format) {
				candidates = append(candidates, path)
			}
			return nil
		})
		if err != nil {
			return nil, "", err
		}
	}
	if len(candidates) == 0 {
		return nil, "", errors.New("no packages selected; check the directory and repository format")
	}

	files := make([]string, 0, len(candidates))
	seen := make(map[string]bool, len(candidates))
	for _, path := range candidates {
		kind := packageFormat(path)
		if kind == "" {
			return nil, "", fmt.Errorf("%q must be a .deb or .rpm file", path)
		}
		format = cmp.Or(format, kind)
		if kind != format {
			return nil, "", fmt.Errorf("%q does not match the %s destination; publish DEB and RPM to separate paths", path, format)
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, "", err
		}
		canonical, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return nil, "", err
		}
		if seen[canonical] {
			continue
		}
		info, err := os.Stat(abs)
		if err != nil {
			return nil, "", err
		}
		if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limit {
			return nil, "", fmt.Errorf("%q must be a nonempty regular file within the %d byte limit", path, limit)
		}
		seen[canonical] = true
		files = append(files, abs)
	}
	return files, format, nil
}

func packageFormat(path string) string {
	switch filepath.Ext(path) {
	case ".deb":
		return "apt"
	case ".rpm":
		return "rpm"
	default:
		return ""
	}
}

func readPasswordFile(path string) (string, error) {
	const maxSize = 64 << 10
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > maxSize {
		return "", errors.New("password file must be a nonempty regular file up to 64 KiB")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxSize+1))
	if err != nil {
		return "", err
	}
	password := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	if len(data) > maxSize || password == "" || strings.ContainsAny(password, "\r\n\x00") {
		return "", errors.New("password file must contain one nonempty line up to 64 KiB")
	}
	return password, nil
}
