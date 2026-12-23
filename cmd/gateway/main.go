package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"ocipkg.local/gateway/internal/config"
	"ocipkg.local/gateway/internal/gateway"
)

var version = "dev"

func main() {
	filename := flag.String("config", config.DefaultPath, "YAML configuration")
	printVersion := flag.Bool("version", false, "show Gateway version")
	flag.Usage = printHelp
	if len(os.Args) == 2 && os.Args[1] == "help" {
		flag.CommandLine.SetOutput(os.Stdout)
		flag.Usage()
		return
	}
	flag.Parse()
	if *printVersion {
		fmt.Println(version)
		return
	}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, *filename, logger); err != nil {
		logger.Error("gateway stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, filename string, logger *slog.Logger) error {
	cfg, err := config.Load(filename)
	if err != nil {
		return err
	}
	gw, err := gateway.New(cfg, logger)
	if err != nil {
		return err
	}
	indexContext, stopIndexers := context.WithCancel(context.Background())
	indexersStopped := make(chan struct{})
	go func() {
		defer close(indexersStopped)
		gw.RunIndexers(indexContext)
	}()
	defer func() {
		stopIndexers()
		<-indexersStopped
	}()
	server := &http.Server{
		Addr:              cfg.Server.Listen,
		Handler:           gw.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
		WriteTimeout:      cfg.Server.DownloadTimeout,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
	}
	stopped := make(chan error, 1)
	go func() {
		logger.Info("starting gateway", "listen", cfg.Server.Listen)
		if cfg.Server.TLSCertFile != "" {
			stopped <- server.ListenAndServeTLS(cfg.Server.TLSCertFile, cfg.Server.TLSKeyFile)
			return
		}
		stopped <- server.ListenAndServe()
	}()
	select {
	case err := <-stopped:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
		grace, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(grace); err != nil {
			server.Close()
			return err
		}
		return nil
	}
}
