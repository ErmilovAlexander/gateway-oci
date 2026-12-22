package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"ocipkg.local/gateway/internal/config"
	"ocipkg.local/gateway/internal/registry"
	"ocipkg.local/gateway/internal/snapshot"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	if len(os.Args) < 2 || os.Args[1] != "publish" {
		return errors.New("usage: ocipkg publish -config config.yaml -repo NAME -dir SIGNED_REPOSITORY")
	}
	flags := flag.NewFlagSet("publish", flag.ContinueOnError)
	filename := flags.String("config", "config.yaml", "YAML configuration")
	name := flags.String("repo", "", "logical repository name from configuration")
	dir := flags.String("dir", "", "path to a signed repository tree")
	if err := flags.Parse(os.Args[2:]); err != nil {
		return err
	}
	if *name == "" || *dir == "" || flags.NArg() != 0 {
		return errors.New("publish requires -repo and -dir")
	}
	cfg, err := config.Load(*filename)
	if err != nil {
		return err
	}
	repo, ok := cfg.Repositories[*name]
	if !ok {
		return fmt.Errorf("unknown repository %q", *name)
	}
	client, err := registry.New(cfg.Registries[repo.Registry])
	if err != nil {
		return err
	}
	remote, err := client.Repository(repo.OCIPath)
	if err != nil {
		return err
	}
	result, err := snapshot.Publish(ctx, remote, *dir, repo.Format, cfg.Server.MaxFileBytes)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}
