// Command studio is the RCS Studio API.
package main

import (
	"flag"
	"fmt"
	"log/slog"
	"os"

	"github.com/dana-team/studio/internal/config"
)

func main() {
	path := flag.String("config", "/etc/studio/studio.yaml", "path to the configuration file")
	flag.Parse()
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	cfg, err := config.Load(*path, os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	log.Info("configuration loaded", "listen", cfg.Listen, "clusters", len(cfg.Clusters))
}
