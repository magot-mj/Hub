package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"hub/server/internal/api"
	"hub/server/internal/auth"
	"hub/server/internal/broker"
	"hub/server/internal/cli"
	"hub/server/internal/registry"
	"hub/server/internal/store"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
)

const version = "0.1.0"

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}
	switch args[0] {
	case "serve":
		if err := runServe(args[1:], stdout, stderr); err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return 1
		}
		return 0
	case "ctl":
		return cli.Run(args[1:], stdout, stderr)
	case "password":
		if err := runPassword(args[1:], stdin, stdout, stderr); err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return 1
		}
		return 0
	case "version", "--version", "-v":
		fmt.Fprintf(stdout, "hub v%s\n", version)
		return 0
	case "help", "--help", "-h":
		printUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "error: unknown command %q\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func runServe(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", defaultDataDir(), "Hub runtime data directory")
	tsSock := fs.String("tailscale-sock", auth.DefaultTailscaleSockPath, "Path to tailscaled Unix socket")
	tz := fs.String("tz", detectSystemTimezone(), "Default IANA timezone")
	if err := fs.Parse(args); err != nil {
		return err
	}

	st, err := store.NewJSONStore(*dataDir)
	if err != nil {
		return err
	}
	cfg, err := st.LoadConfig(*tz)
	if err != nil {
		return err
	}

	resolver := auth.NewTailscaleWhoisResolver(*tsSock)
	guard := auth.NewGuard(cfg.AdminToken, cfg.TrustedAdminNodes, resolver)
	guard.SetPasswordHash(cfg.AdminPasswordHash)

	br := broker.New()
	mgr := registry.NewManager(st, br)
	srv, err := api.NewServer(cfg, st, guard, mgr, br, nil)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := mgr.Start(ctx); err != nil {
		return err
	}
	defer mgr.Stop()

	sighup := make(chan os.Signal, 1)
	signal.Notify(sighup, syscall.SIGHUP)
	defer signal.Stop(sighup)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-sighup:
				if err := mgr.Reload(); err != nil {
					fmt.Fprintln(stderr, "SIGHUP reload error:", err)
				}
			}
		}
	}()

	fmt.Fprintf(stdout, "hub v%s serving (https=%s, http=%s, local=%s, data=%s)\n",
		version, cfg.ListenHTTPS, cfg.ListenHTTP, cfg.ListenLocal, *dataDir)
	return srv.Run(ctx)
}

func runPassword(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "set" {
		return fmt.Errorf("usage: hub password set [--data-dir DIR]")
	}
	fs := flag.NewFlagSet("password set", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", defaultDataDir(), "Hub runtime data directory")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}

	st, err := store.NewJSONStore(*dataDir)
	if err != nil {
		return err
	}
	cfg, err := st.LoadConfig(detectSystemTimezone())
	if err != nil {
		return err
	}

	fmt.Fprint(stdout, "Enter new admin password (min 8 chars): ")
	rd := bufio.NewReader(stdin)
	line, err := rd.ReadString('\n')
	if err != nil && len(line) == 0 {
		return err
	}
	hash, err := auth.HashPassword(strings.TrimRight(line, "\r\n"))
	if err != nil {
		return err
	}
	cfg.AdminPasswordHash = hash
	if err := st.SaveConfig(cfg); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "Updated admin password in config.json")
	return nil
}

func defaultDataDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ".hub-data"
	}
	return filepath.Join(home, ".local", "share", "hub")
}

func detectSystemTimezone() string {
	if envTZ := strings.TrimSpace(os.Getenv("TZ")); envTZ != "" {
		return envTZ
	}
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if _, tz, ok := strings.Cut(target, "zoneinfo/"); ok && tz != "" {
			return tz
		}
	}
	return "UTC"
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: hub <serve|ctl|password|version> [options]")
}
