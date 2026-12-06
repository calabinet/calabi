package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/calabinet/calabi/apps/calabi-manager/internal/auth"
	"github.com/calabinet/calabi/apps/calabi-manager/internal/coordclient"
	"github.com/calabinet/calabi/apps/calabi-manager/internal/server"
	"github.com/calabinet/calabi/apps/calabi-manager/internal/web"
)

var version = "dev"

const (
	defaultListenAddr = "127.0.0.1:9510"
	defaultCoordAddr  = "127.0.0.1:9500"
	defaultDataDir    = "./manager-data"
	defaultMeshnetID  = int64(1)
)

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}

	args := flag.Args()
	if len(args) > 0 {
		switch args[0] {
		case "init-admin":
			os.Exit(runPasswordCommand(false, args[1:], os.Stdin, os.Stderr))
		case "reset-password":
			os.Exit(runPasswordCommand(true, args[1:], os.Stdin, os.Stderr))
		default:
			fmt.Fprintf(os.Stderr, "unknown command %q (commands: init-admin, reset-password; flags: -version)\n", args[0])
			os.Exit(2)
		}
	}

	os.Exit(runServer())
}

type serverConfig struct {
	ListenAddr     string
	CoordAddr      string
	CoordToken     string
	PublicAddr     string
	MeshnetID      int64
	DataDir        string
	SessionTTL     time.Duration
	AllowedOrigins []string
	CookieSecure   bool
}

func loadServerConfig() (serverConfig, error) {
	cfg := serverConfig{
		ListenAddr: envOrDefault("CALABI_MANAGER_ADDR", defaultListenAddr),
		CoordAddr:  firstNonEmpty(os.Getenv("CALABI_MANAGER_COORD_ADDR"), os.Getenv("CALABI_COORD_MESH_ADMIN_ADDR"), defaultCoordAddr),
		CoordToken: firstNonEmpty(os.Getenv("CALABI_MANAGER_COORD_TOKEN"), os.Getenv("CALABI_COORD_MESH_ADMIN_TOKEN")),
		PublicAddr: firstNonEmpty(os.Getenv("CALABI_MANAGER_PUBLIC_ADDR"), os.Getenv("CALABI_COORD_PUBLIC_ADDR")),
		DataDir:    envOrDefault("CALABI_MANAGER_DATA_DIR", defaultDataDir),
		MeshnetID:  defaultMeshnetID,
		SessionTTL: auth.DefaultSessionTTL,
	}
	if cfg.CoordToken == "" {
		return serverConfig{}, errors.New("CALABI_MANAGER_COORD_TOKEN (or CALABI_COORD_MESH_ADMIN_TOKEN) is required")
	}
	if raw := strings.TrimSpace(os.Getenv("CALABI_MANAGER_MESHNET_ID")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			return serverConfig{}, fmt.Errorf("CALABI_MANAGER_MESHNET_ID must be a positive integer, got %q", raw)
		}
		cfg.MeshnetID = id
	}
	if raw := strings.TrimSpace(os.Getenv("CALABI_MANAGER_SESSION_TTL")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < time.Minute {
			return serverConfig{}, fmt.Errorf("CALABI_MANAGER_SESSION_TTL must be a duration >= 1m, got %q", raw)
		}
		cfg.SessionTTL = d
	}
	if raw := strings.TrimSpace(os.Getenv("CALABI_MANAGER_ALLOWED_ORIGINS")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if p := strings.TrimSpace(part); p != "" {
				cfg.AllowedOrigins = append(cfg.AllowedOrigins, p)
			}
		}
	}
	if raw := strings.TrimSpace(os.Getenv("CALABI_MANAGER_COOKIE_SECURE")); raw == "1" || strings.EqualFold(raw, "true") {
		cfg.CookieSecure = true
	}
	return cfg, nil
}

func runServer() int {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg, err := loadServerConfig()
	if err != nil {
		logger.Error("calabi-manager refusing to start", "err", err)
		return 1
	}
	store, err := auth.Open(cfg.DataDir, cfg.SessionTTL)
	if err != nil {
		logger.Error("calabi-manager failed to open auth store", "data_dir", cfg.DataDir, "err", err)
		return 1
	}
	coord, err := coordclient.New(cfg.CoordAddr, cfg.CoordToken, cfg.MeshnetID)
	if err != nil {
		logger.Error("calabi-manager failed to configure coordinator client", "err", err)
		return 1
	}

	initialized, err := store.Initialized()
	if err != nil {
		logger.Error("calabi-manager failed to check admin credentials", "err", err)
		return 1
	}
	if !initialized {
		logger.Warn("calabi-manager has no administrator password yet; run `calabi-manager init-admin` on the server host", "data_dir", cfg.DataDir)
	}

	srv := &http.Server{
		Addr: cfg.ListenAddr,
		Handler: server.New(server.Config{
			Auth:           store,
			Coord:          coord,
			PublicAddr:     cfg.PublicAddr,
			StaticFS:       web.StaticFS(),
			AllowedOrigins: cfg.AllowedOrigins,
			CookieSecure:   cfg.CookieSecure,
			SessionTTL:     cfg.SessionTTL,
			Logger:         logger,
		}),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	logger.Info("calabi-manager listening", "version", version, "addr", cfg.ListenAddr, "meshnet", cfg.MeshnetID, "coord_admin", cfg.CoordAddr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("calabi-manager server error", "err", err)
		return 1
	}
	return 0
}

func runPasswordCommand(reset bool, args []string, in io.Reader, stderr io.Writer) int {
	cmdName := "init-admin"
	if reset {
		cmdName = "reset-password"
	}
	fs := flag.NewFlagSet(cmdName, flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", envOrDefault("CALABI_MANAGER_DATA_DIR", defaultDataDir), "directory holding manager credentials and sessions")
	username := fs.String("username", auth.DefaultUsername, "administrator username")
	passwordStdin := fs.Bool("password-stdin", false, "read password from stdin (single line)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	store, err := auth.Open(*dataDir, auth.DefaultSessionTTL)
	if err != nil {
		fmt.Fprintf(stderr, "calabi-manager %s: %v\n", cmdName, err)
		return 1
	}

	var password string
	if *passwordStdin {
		line, err := readLine(in)
		if err != nil {
			fmt.Fprintf(stderr, "calabi-manager %s: read password from stdin: %v\n", cmdName, err)
			return 1
		}
		password = line
	} else {
		p, err := promptPassword(in, stderr)
		if err != nil {
			fmt.Fprintf(stderr, "calabi-manager %s: %v\n", cmdName, err)
			return 1
		}
		password = p
	}

	if reset {
		err = store.ResetPassword(*username, password)
	} else {
		err = store.InitAdmin(*username, password)
	}
	if err != nil {
		fmt.Fprintf(stderr, "calabi-manager %s: %v\n", cmdName, err)
		return 1
	}
	if reset {
		fmt.Fprintf(stderr, "Administrator password updated in %s. Existing browser sessions were signed out.\n", *dataDir)
	} else {
		fmt.Fprintf(stderr, "Administrator %q initialized in %s.\n", strings.ToLower(strings.TrimSpace(*username)), *dataDir)
	}
	return 0
}

func readLine(r io.Reader) (string, error) {
	br := bufio.NewReader(r)
	line, err := br.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	line = strings.TrimRight(line, "\r\n")
	// Strip a leading UTF-8 BOM (Windows PowerShell 5.1 pipes UTF-8 with BOM).
	return strings.TrimPrefix(line, "\ufeff"), nil
}

func promptPassword(in io.Reader, stderr io.Writer) (string, error) {
	f, isFile := in.(*os.File)
	if !isFile || !term.IsTerminal(int(f.Fd())) {
		return "", errors.New("stdin is not a terminal; pass --password-stdin to provide the password non-interactively")
	}
	fmt.Fprintf(stderr, "New password (min %d characters): ", auth.MinPasswordLength)
	p1, err := term.ReadPassword(int(f.Fd()))
	fmt.Fprintln(stderr)
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}
	fmt.Fprint(stderr, "Confirm password: ")
	p2, err := term.ReadPassword(int(f.Fd()))
	fmt.Fprintln(stderr)
	if err != nil {
		return "", fmt.Errorf("confirm password: %w", err)
	}
	if string(p1) != string(p2) {
		return "", errors.New("passwords do not match")
	}
	return string(p1), nil
}

func envOrDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
