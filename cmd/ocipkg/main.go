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
	"ocipkg.local/gateway/internal/packageoci"
	"ocipkg.local/gateway/internal/registry"
	"ocipkg.local/gateway/internal/snapshot"
)

var version = "dev"

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "-version") {
		fmt.Println(version)
		return
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	if len(os.Args) < 2 || (os.Args[1] != "publish" && os.Args[1] != "push") {
		return errors.New("usage: ocipkg publish -repo NAME -dir SIGNED_REPOSITORY or ocipkg push -repo NAME PACKAGE...")
	}
	action := os.Args[1]
	flags := flag.NewFlagSet(action, flag.ContinueOnError)
	filename := flags.String("config", config.DefaultPath, "YAML configuration")
	name := flags.String("repo", "", "logical repository name from configuration")
	dir := flags.String("dir", "", "path to a signed repository tree")
	if err := flags.Parse(os.Args[2:]); err != nil {
		return err
	}
	if action == "publish" && (*name == "" || *dir == "" || flags.NArg() != 0) {
		return errors.New("publish requires -repo and -dir")
	}
	if action == "push" && (*name == "" || *dir != "" || flags.NArg() == 0) {
		return errors.New("push requires -repo and one or more package files")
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
	encoder := json.NewEncoder(os.Stdout)
	if action == "push" {
		for _, file := range flags.Args() {
			result, err := packageoci.Publish(ctx, remote, file, repo.Format, cfg.Server.MaxFileBytes)
			if err != nil {
				return fmt.Errorf("push %q: %w", file, err)
			}
			if err := encoder.Encode(result); err != nil {
				return err
			}
		}
		return nil
	}
	result, err := snapshot.Publish(ctx, remote, *dir, repo.Format, cfg.Server.MaxFileBytes)
	if err != nil {
		return err
	}
	return encoder.Encode(result)
}
