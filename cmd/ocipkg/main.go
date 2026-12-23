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

var version = "dev"

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "-version") {
		fmt.Println(version)
		return
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	const usage = "Usage\n  ocipkg push [options] [-dir DIRECTORY] [PACKAGE...]\n  ocipkg publish -repo NAME -dir SIGNED_REPOSITORY\n\nRun ocipkg push --help for Harbor connection options."
	if len(os.Args) < 2 {
		return errors.New(usage)
	}
	switch os.Args[1] {
	case "push":
		return push(ctx, os.Args[2:], os.Stdout)
	case "publish":
		return publishSnapshot(ctx, os.Args[2:])
	case "help", "-h", "--help":
		fmt.Println(usage)
		return nil
	default:
		return errors.New(usage)
	}
}

func publishSnapshot(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("publish", flag.ContinueOnError)
	filename := flags.String("config", config.DefaultPath, "YAML configuration")
	name := flags.String("repo", "", "logical repository name from configuration")
	dir := flags.String("dir", "", "path to a signed repository tree")
	if err := flags.Parse(args); err != nil {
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
