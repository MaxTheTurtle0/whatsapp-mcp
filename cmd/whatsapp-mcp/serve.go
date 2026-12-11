package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/MaxTheTurtle0/whatsapp-mcp/internal/client"
	"github.com/MaxTheTurtle0/whatsapp-mcp/internal/daemon"
	"github.com/MaxTheTurtle0/whatsapp-mcp/internal/hub"
	mcpsrv "github.com/MaxTheTurtle0/whatsapp-mcp/internal/mcp"
	"github.com/MaxTheTurtle0/whatsapp-mcp/internal/security"
	"github.com/MaxTheTurtle0/whatsapp-mcp/internal/store"
	"github.com/MaxTheTurtle0/whatsapp-mcp/internal/transfer"
)

func runServe(storeDir string, redactor *security.Redactor, args []string) int {
	var (
		addr          string
		allowRemote   bool
		readOnly      bool
		labelsEnabled bool
	)
	if value := os.Getenv("WHATSAPP_MCP_READ_ONLY"); value != "" {
		var err error
		readOnly, err = strconv.ParseBool(value)
		if err != nil {
			fmt.Fprintln(os.Stderr, "WHATSAPP_MCP_READ_ONLY must be a boolean (for example, 1 or 0)")
			return 2
		}
	}
	if value := os.Getenv("WHATSAPP_MCP_LABELS"); value != "" {
		var err error
		labelsEnabled, err = strconv.ParseBool(value)
		if err != nil {
			fmt.Fprintln(os.Stderr, "WHATSAPP_MCP_LABELS must be a boolean (for example, 1 or 0)")
			return 2
		}
	}
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	agentAddr := fs.String("agents", "", "enable managed mode with a separate agent listener and private operator dashboard on -addr")
	msgDays := fs.Int("message-days", 0, "message retention in days (0 keeps history)")
	mediaDays := fs.Int("media-days", 0, "download retention in days (0 keeps media)")
	transferAddr := fs.String("transfer-addr", "", "enable a private transfer listener at this literal loopback address")
	fs.StringVar(&addr, "addr", "", "HTTP bind address (default: 127.0.0.1:8765, env WHATSAPP_MCP_ADDR)")
	fs.BoolVar(&allowRemote, "allow-remote", false, "allow binding to a non-loopback address")
	fullHistoryFlag := registerFullHistory(fs)
	archiveTypes := fs.String("archive-media", "", "archive selected incoming media: image,audio,video,document (default: off)")
	archiveFileLimit := fs.Int64("archive-file-limit", client.DefaultArchiveFileLimit, "maximum archived file size in bytes")
	archiveBudget := fs.Int64("archive-budget", client.DefaultArchiveBudget, "total archive budget in bytes")
	fs.BoolVar(&readOnly, "read-only", readOnly, "exclude tools that send or mutate WhatsApp (env WHATSAPP_MCP_READ_ONLY)")
	fs.BoolVar(&labelsEnabled, "enable-labels", labelsEnabled, "enable WhatsApp Business label sync and tools (env WHATSAPP_MCP_LABELS)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	fullHistory, fullHistoryErr := resolveFullHistory(fs, *fullHistoryFlag, os.Getenv)
	if fullHistoryErr != nil {
		fmt.Fprintf(os.Stderr, "serve: %v\n", fullHistoryErr)
		return 2
	}

	archiveCfg, err := client.ParseMediaArchiveConfig(*archiveTypes, *archiveFileLimit, *archiveBudget)
	if err != nil {
		fmt.Fprintf(os.Stderr, "serve: %v\n", err)
		return 2
	}

	addr = resolveAddr(addr)
	if !allowRemote && !isLoopbackAddr(addr) {
		fmt.Fprintf(os.Stderr, "refusing to bind to non-loopback address %q; pass -allow-remote if you mean it\n", addr)
		return 2
	}

	// When binding to a non-loopback address we require a shared bearer
	// token. Loopback-only operation intentionally keeps no token so local
	// editors and curl can hit the daemon without extra setup.
	var authToken string
	if allowRemote {
		authToken = os.Getenv("WHATSAPP_MCP_TOKEN")
		if authToken == "" && *agentAddr == "" {
			fmt.Fprintln(os.Stderr, "-allow-remote requires WHATSAPP_MCP_TOKEN to be set in the environment")
			return 2
		}
	}

	if *agentAddr != "" && ((*transferAddr != "" || *archiveTypes != "") || (!allowRemote && !isLoopbackAddr(*agentAddr))) {
		fmt.Fprintln(os.Stderr, "managed mode requires loopback or -allow-remote, and excludes legacy transfer/archive flags")
		return 2
	}
	transferToken := os.Getenv("WHATSAPP_MCP_TRANSFER_BACKEND_TOKEN")
	if *transferAddr != "" && (!transfer.IsLoopbackLiteral(*transferAddr) || transferToken == "" ||
		transferToken == authToken || transferToken == os.Getenv("WHATSAPP_MCP_TRANSFER_TOKEN")) {
		fmt.Fprintln(os.Stderr, "serve: -transfer-addr requires a literal loopback address and a distinct WHATSAPP_MCP_TRANSFER_BACKEND_TOKEN")
		return 2
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	lock, err := store.TryLock(storeDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}
	defer lock.Release()

	absStore, err := filepath.Abs(storeDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "resolve store dir: %v\n", err)
		return 1
	}
	allowedMediaRoot := os.Getenv("WHATSAPP_MCP_MEDIA_ROOT")
	if allowedMediaRoot == "" {
		allowedMediaRoot = filepath.Join(absStore, "uploads")
	}
	allowedMediaRoot = filepath.Clean(allowedMediaRoot)
	if mkErr := os.MkdirAll(allowedMediaRoot, 0o755); mkErr != nil {
		fmt.Fprintf(os.Stderr, "warn: could not create media root %q: %v\n", allowedMediaRoot, mkErr)
	}
	// Operator UX: make the media root obvious on boot so users know where
	// to drop outbound attachments.
	fmt.Fprintf(os.Stderr, "media root: %s (drop outbound files here)\n", allowedMediaRoot)

	st, err := store.Open(storeDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open store: %v\n", err)
		return 1
	}
	defer st.Close()

	c, err := client.New(ctx, client.Config{
		StoreDir:         storeDir,
		Store:            st,
		Logger:           client.NewStderrLogger("Client", "INFO", false),
		AllowedMediaRoot: allowedMediaRoot,
		Redactor:         redactor,
		LabelsEnabled:    labelsEnabled,
		FullHistory:      fullHistory,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "init client: %v\n", err)
		return 1
	}

	stopArchive, err := c.StartMediaArchive(ctx, archiveCfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "media archive: %v\n", err)
		return 1
	}
	defer stopArchive()

	drv := newProductionDriver(c)

	// The daemon owns the pair cache, so build it first, then hand the cache
	// to the MCP server (so pairing_status can surface the live QR), then
	// mount the MCP HTTP handler back onto the daemon.
	d, err := daemon.New(daemon.Config{
		Addr:           addr,
		Driver:         drv,
		AuthToken:      authToken,
		PublicOrigin:   os.Getenv("WHATSAPP_MCP_PUBLIC_ORIGIN"),
		OperatorOrigin: os.Getenv("HUB_OPERATOR_ORIGIN"),
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "daemon.New: %v\n", err)
		return 1
	}

	var mcpServer *mcpsrv.Server
	if readOnly {
		mcpServer = mcpsrv.NewReadOnlyServer(c, d.Cache(), labelsEnabled)
		fmt.Fprintln(os.Stderr, "read-only mode: WhatsApp mutation tools are disabled; /pair remains available to the operator")
	} else {
		mcpServer = mcpsrv.NewServer(c, d.Cache(), labelsEnabled)
	}
	if labelsEnabled {
		fmt.Fprintln(os.Stderr, "WhatsApp Business label sync and tools are enabled")
	}
	// WHATSAPP_MCP_TOOLS: comma-separated allowlist that trims the advertised
	// tool list (fewer tools keep client models focused). Unset = all tools.
	if list := strings.TrimSpace(os.Getenv("WHATSAPP_MCP_TOOLS")); list != "" {
		var names []string
		for _, n := range strings.Split(list, ",") {
			if n = strings.TrimSpace(n); n != "" {
				names = append(names, n)
			}
		}
		if err := mcpServer.RestrictTools(names); err != nil {
			fmt.Fprintf(os.Stderr, "WHATSAPP_MCP_TOOLS: %v\n", err)
			return 2
		}
		fmt.Fprintf(os.Stderr, "tool allowlist active: %d tools\n", len(names))
	}
	if *agentAddr == "" {
		d.SetMCPMount(mcpServer.AttachHTTP)
	} else {
		cfg := hub.Config{OperatorOrigin: os.Getenv("HUB_OPERATOR_ORIGIN"), LegacyURLs: os.Getenv("HUB_LEGACY_URLS") == "true", Unavailable: drv.MCPUnavailable, Origin: os.Getenv("HUB_ORIGIN"), Redirects: os.Getenv("HUB_REDIRECTS"), CallbackHosts: os.Getenv("HUB_CALLBACK_HOSTS"), MessageDays: *msgDays, MediaDays: *mediaDays, ReadOnly: readOnly}
		if cfg.Redirects == "" {
			cfg.Redirects = "https://chatgpt.com/connector_platform_oauth_redirect"
		}
		if cfg.CallbackHosts == "" {
			cfg.CallbackHosts = "connectors.api.openai.com"
		}
		h, err := hub.New(st, c, mcpServer, cfg)
		if err != nil {
			fmt.Fprintln(os.Stderr, "hub:", err)
			return 1
		}
		d.SetPrivate(h.Private)
		ln, err := net.Listen("tcp", *agentAddr)
		if err != nil {
			fmt.Fprintln(os.Stderr, "agent listener:", err)
			return 1
		}
		srv := &http.Server{Handler: h.Public(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 390 * time.Second, IdleTimeout: 90 * time.Second}
		done := make(chan struct{})
		go func() { defer close(done); h.Run(ctx) }()
		go func() {
			if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				fmt.Fprintln(os.Stderr, "agent listener:", err)
				cancel()
			}
		}()
		defer func() {
			cancel()
			drain, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			if srv.Shutdown(drain) != nil {
				_ = srv.Close()
			}
			<-done
		}()
		fmt.Fprintf(os.Stderr, "agents on %s/mcp, operator key in store/admin.key\n", *agentAddr)
	}

	var transferErr <-chan error
	if *transferAddr != "" {
		staging, err := transfer.PrepareUploadStaging(allowedMediaRoot, absStore)
		if err != nil {
			fmt.Fprintf(os.Stderr, "private transfer staging: %v\n", err)
			return 1
		}
		ln, err := net.Listen("tcp", *transferAddr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "private transfer listener: %v\n", err)
			return 1
		}
		done := make(chan error, 1)
		transferErr = done
		handler := transfer.NewBackend(c, transferToken, staging, !readOnly)
		go func() {
			err := runTransferHTTP(ctx, ln, handler)
			if err != nil {
				cancel()
			}
			done <- err
		}()
		fmt.Fprintf(os.Stderr, "private transfer listener on http://%s\n", ln.Addr())
	}

	fmt.Fprintf(os.Stderr, "whatsapp-mcp listening on http://%s (MCP at /mcp, pairing at /pair)\n", addr)
	if !c.IsLoggedIn() {
		fmt.Fprintf(os.Stderr, "unpaired: open http://%s/pair to scan QR\n", addr)
	}
	runErr := d.Run(ctx)
	cancel()
	if transferErr != nil {
		if err := <-transferErr; err != nil {
			fmt.Fprintf(os.Stderr, "private transfer listener: %v\n", err)
			return 1
		}
	}
	if err := runErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(os.Stderr, "daemon: %v\n", err)
		return 1
	}
	return 0
}

// resolveAddr applies the -addr / WHATSAPP_MCP_ADDR / default precedence.
func resolveAddr(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	if env := os.Getenv("WHATSAPP_MCP_ADDR"); env != "" {
		return env
	}
	return "127.0.0.1:8765"
}

// isLoopbackAddr reports whether addr's host resolves to a loopback IP.
// Hostnames (including "localhost") are resolved via DNS; all returned
// addresses must be loopback for the check to pass. Non-loopback binds
// require -allow-remote.
func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	// If it parses directly as an IP, check without DNS.
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	// Resolve hostname and require every address to be loopback.
	addrs, err := net.LookupHost(host)
	if err != nil || len(addrs) == 0 {
		return false
	}
	for _, a := range addrs {
		ip := net.ParseIP(a)
		if ip == nil || !ip.IsLoopback() {
			return false
		}
	}
	return true
}
