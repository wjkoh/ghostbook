package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/wjkoh/ghostbook/internal/engine"
	"github.com/wjkoh/ghostbook/internal/renderer"
	"github.com/wjkoh/ghostbook/internal/server"
	"github.com/wjkoh/ghostbook/internal/store"
)

// version can be overridden at build time via -ldflags "-X main.version=v0.1.2".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		log.Fatalf("ghostbook: %v", err)
	}
}

func validateLoopbackListenAddr(rawAddr string) error {
	host, _, err := net.SplitHostPort(strings.TrimSpace(rawAddr))
	if err != nil {
		return fmt.Errorf("invalid pprof listen address %q: %w", rawAddr, err)
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return fmt.Errorf("pprof-addr %q must bind an explicit loopback interface (e.g. 127.0.0.1:6060)", rawAddr)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("pprof-addr %q must bind a loopback IP (127.0.0.1 or ::1), got host %q", rawAddr, host)
	}
	return nil
}

func redactRemoteURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if u, err := url.Parse(trimmed); err == nil && u.Scheme != "" {
		return u.Redacted()
	}
	// Fail closed on malformed URLs or SCP-style strings containing embedded credentials.
	if atIdx := strings.LastIndexByte(trimmed, '@'); atIdx >= 0 {
		if schemeIdx := strings.Index(trimmed, "://"); schemeIdx >= 0 && schemeIdx+3 <= atIdx {
			return trimmed[:schemeIdx+3] + "xxxxx@" + trimmed[atIdx+1:]
		}
		if colonIdx := strings.IndexByte(trimmed[:atIdx], ':'); colonIdx >= 0 {
			return trimmed[:colonIdx+1] + "xxxxx@" + trimmed[atIdx+1:]
		}
	}
	return trimmed
}

func splitCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if out == nil {
		out = os.Stdout
	}
	if len(args) > 0 {
		switch args[0] {
		case "version", "-version", "--version":
			_, _ = fmt.Fprintf(out, "ghostbook %s (schema v%d)\n", version, store.CurrentSchemaVersion)
			return nil
		case "authors":
			return runAuthorsCommand(ctx, args[1:], out)
		case "demo":
			return runDemoCommand(ctx, args[1:], out)
		case "lint":
			return runLintCommand(ctx, args[1:], out)
		}
	}

	fs := flag.NewFlagSet("ghostbook", flag.ContinueOnError)
	fs.SetOutput(out)
	var (
		addr                         = fs.String("addr", firstNonEmpty(os.Getenv("GHOSTBOOK_ADDR"), ":8090"), "HTTP listen address")
		pprofAddr                    = fs.String("pprof-addr", "", "Optional loopback-only pprof HTTP listen address (e.g. 127.0.0.1:6060)")
		dataDir                      = fs.String("data-dir", firstNonEmpty(os.Getenv("GHOSTBOOK_DATA_DIR"), "./data"), "Directory for Git repo and SQLite WAL database")
		baseURL                      = fs.String("base-url", firstNonEmpty(os.Getenv("GHOSTBOOK_BASE_URL"), "http://127.0.0.1:8090"), "Public base URL for the book, RSS feed, and OpenAPI spec")
		bookTitle                    = fs.String("book-title", "", "Book display title (defaults to GHOSTBOOK_TITLE or \"GhostBook\")")
		bookKicker                   = fs.String("book-kicker", "", "Sidebar kicker subtitle (defaults to GHOSTBOOK_KICKER or \"Living Book\")")
		mcpName                      = fs.String("mcp-name", "", "MCP server identifier (defaults to GHOSTBOOK_MCP_NAME or \"ghostbook\")")
		hidePoweredBy                = fs.Bool("hide-powered-by", parseEnvBool("GHOSTBOOK_HIDE_POWERED_BY"), "Hide the 'Powered by GhostBook' link in the reader sidebar footer")
		authorsFile                  = fs.String("authors-file", "", "Optional path to JSON file defining co-authors (defaults to GHOSTBOOK_AUTHORS_FILE)")
		allowedHosts                 = fs.String("allowed-hosts", "", "Comma-separated list of allowed HTTP Host headers (defaults to GHOSTBOOK_ALLOWED_HOSTS)")
		urlPrefixStrip               = fs.String("url-prefix-strip", "", "Optional reverse-proxy URL path prefix to strip before routing (defaults to GHOSTBOOK_URL_PREFIX_STRIP)")
		extraLLMsFile                = fs.String("extra-llms-file", "", "Optional Markdown file appended to /llms.txt (defaults to GHOSTBOOK_EXTRA_LLMS_FILE)")
		customCSSFile                = fs.String("custom-css-file", "", "Optional additive CSS override file served after studio.css (defaults to GHOSTBOOK_CUSTOM_CSS_FILE)")
		bannedWords                  = fs.String("banned-words", "", "Optional comma-separated editorial lint banned words (defaults to GHOSTBOOK_BANNED_WORDS)")
		remoteURL                    = fs.String("remote-url", "", "Optional Git remote URL for periodic go-git sync (defaults to GHOSTBOOK_REMOTE_URL or GITHUB_REMOTE_URL)")
		syncInterval                 = fs.Duration("sync-interval", parseEnvDuration("GHOSTBOOK_SYNC_INTERVAL", 60*time.Second), "Periodic Git remote sync interval")
		sendInvites                  = fs.Bool("send-invites", parseEnvBool("GHOSTBOOK_SEND_INVITES"), "Send pending co-author secret-key invite emails via Resend on startup")
		resendAPIKey                 = fs.String("resend-api-key", "", "Resend API key for co-author invites and operational alerts (defaults to RESEND_API_KEY)")
		resendEndpoint               = fs.String("resend-endpoint", "", "Optional Resend API endpoint override (defaults to RESEND_ENDPOINT)")
		mailFrom                     = fs.String("mail-from", "", "From header for outgoing Resend emails (defaults to GHOSTBOOK_MAIL_FROM)")
		mailReplyTo                  = fs.String("mail-reply-to", "", "Reply-To header for outgoing Resend emails (defaults to GHOSTBOOK_MAIL_REPLY_TO)")
		alertRecipients              = fs.String("alert-recipients", "", "Comma-separated recipient addresses for operational alert emails (defaults to GHOSTBOOK_ALERT_RECIPIENTS)")
		geminiAPIKey                 = fs.String("gemini-api-key", "", "Gemini API key for front-page editorial timeline synthesis (defaults to GEMINI_API_KEY)")
		geminiModel                  = fs.String("gemini-model", "", "Gemini model ID for editorial timeline synthesis (defaults to GEMINI_MODEL)")
		geminiEndpoint               = fs.String("gemini-endpoint", "", "Optional Gemini or Vertex AI API endpoint override (defaults to GEMINI_ENDPOINT)")
		vertexProject                = fs.String("vertex-project", "", "Optional GCP project ID for Vertex AI editorial timeline synthesis (defaults to VERTEX_PROJECT)")
		vertexLocation               = fs.String("vertex-location", "", "Optional GCP location for Vertex AI (defaults to VERTEX_LOCATION)")
		vertexCredsFile              = fs.String("vertex-credentials-file", "", "Path to GCP Service Account JSON key for Vertex AI (defaults to VERTEX_CREDENTIALS_FILE or GOOGLE_APPLICATION_CREDENTIALS)")
		briefingDebounce             = fs.Duration("briefing-debounce", parseEnvDuration("GHOSTBOOK_BRIEFING_DEBOUNCE", engine.DefaultBriefingDebounce), "Quiet-period debounce duration before synthesizing front-page editorial timeline")
		authMode                     = fs.String("auth-mode", firstNonEmpty(os.Getenv("GHOSTBOOK_AUTH_MODE"), server.AuthModeOpen), "Authentication mode: open (default) or google-sso")
		googleClientID               = fs.String("google-client-id", os.Getenv("GHOSTBOOK_GOOGLE_CLIENT_ID"), "Google OIDC OAuth client ID (required for --auth-mode=google-sso)")
		googleClientSecret           = fs.String("google-client-secret", os.Getenv("GHOSTBOOK_GOOGLE_CLIENT_SECRET"), "Google OIDC OAuth client secret (required for --auth-mode=google-sso)")
		googleAllowedDomains         = fs.String("google-allowed-domains", os.Getenv("GHOSTBOOK_GOOGLE_ALLOWED_DOMAINS"), "Comma-separated allowed Google Workspace domains for google-sso mode")
		googleAllowConfiguredAuthors = fs.Bool("google-allow-configured-authors", parseEnvBoolDefault("GHOSTBOOK_GOOGLE_ALLOW_CONFIGURED_AUTHORS", true), "Allow Google-verified emails matching active co-authors in SQLite (google-sso mode)")
		sessionSecretFlag            = fs.String("session-secret", os.Getenv("GHOSTBOOK_SESSION_SECRET"), "Optional secret for signing web sessions and OIDC state (auto-persisted in data-dir if unset)")
		allowBearerTokens            = fs.Bool("allow-bearer-tokens", parseEnvBoolDefault("GHOSTBOOK_ALLOW_BEARER_TOKENS", true), "Allow static Authorization: Bearer co-author tokens alongside OAuth 2.1 in google-sso mode")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("parse flags: %w", err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q (available subcommands: demo, authors, lint, version)", fs.Arg(0))
	}

	effectivePprofAddr := firstNonEmpty(*pprofAddr, os.Getenv("GHOSTBOOK_PPROF_ADDR"))
	if effectivePprofAddr != "" {
		if err := validateLoopbackListenAddr(effectivePprofAddr); err != nil {
			return err
		}
	}
	effectiveTitle := firstNonEmpty(*bookTitle, os.Getenv("GHOSTBOOK_TITLE"), "GhostBook")
	effectiveKicker := firstNonEmpty(*bookKicker, os.Getenv("GHOSTBOOK_KICKER"), "Living Book")
	effectiveMCPName := firstNonEmpty(*mcpName, os.Getenv("GHOSTBOOK_MCP_NAME"), "ghostbook")
	effectiveAuthorsFile := firstNonEmpty(*authorsFile, os.Getenv("GHOSTBOOK_AUTHORS_FILE"))
	effectiveAllowedHosts := splitCSV(firstNonEmpty(*allowedHosts, os.Getenv("GHOSTBOOK_ALLOWED_HOSTS")))
	effectivePrefixStrip := firstNonEmpty(*urlPrefixStrip, os.Getenv("GHOSTBOOK_URL_PREFIX_STRIP"))
	effectiveExtraLLMsFile := firstNonEmpty(*extraLLMsFile, os.Getenv("GHOSTBOOK_EXTRA_LLMS_FILE"))
	effectiveCustomCSSFile := firstNonEmpty(*customCSSFile, os.Getenv("GHOSTBOOK_CUSTOM_CSS_FILE"))
	effectiveBannedWords := splitCSV(firstNonEmpty(*bannedWords, os.Getenv("GHOSTBOOK_BANNED_WORDS")))
	effectiveRemoteURL := firstNonEmpty(*remoteURL, firstNonEmptyEnv("GHOSTBOOK_REMOTE_URL", "GITHUB_REMOTE_URL"))
	effectiveResendKey := firstNonEmpty(*resendAPIKey, os.Getenv("RESEND_API_KEY"))
	effectiveResendEndpoint := firstNonEmpty(*resendEndpoint, os.Getenv("RESEND_ENDPOINT"))
	effectiveMailFrom := firstNonEmpty(*mailFrom, os.Getenv("GHOSTBOOK_MAIL_FROM"))
	effectiveMailReplyTo := firstNonEmpty(*mailReplyTo, os.Getenv("GHOSTBOOK_MAIL_REPLY_TO"))
	effectiveAlertRecipients := splitCSV(firstNonEmpty(*alertRecipients, os.Getenv("GHOSTBOOK_ALERT_RECIPIENTS")))
	effectiveGeminiKey := firstNonEmpty(*geminiAPIKey, os.Getenv("GEMINI_API_KEY"))
	effectiveGeminiModel := firstNonEmpty(*geminiModel, os.Getenv("GEMINI_MODEL"))
	effectiveGeminiEndpoint := firstNonEmpty(*geminiEndpoint, os.Getenv("GEMINI_ENDPOINT"))
	effectiveVertexProject := firstNonEmpty(*vertexProject, os.Getenv("VERTEX_PROJECT"))
	effectiveVertexLocation := firstNonEmpty(*vertexLocation, os.Getenv("VERTEX_LOCATION"))
	effectiveVertexCreds := firstNonEmpty(*vertexCredsFile, firstNonEmptyEnv("VERTEX_CREDENTIALS_FILE", "GOOGLE_APPLICATION_CREDENTIALS"))

	if len(effectiveAlertRecipients) > 0 && (effectiveResendKey == "" || effectiveMailFrom == "") {
		log.Printf("warning: alert-recipients configured but operational alerts disabled (both --resend-api-key and --mail-from are required)")
	}

	var extraLLMsMD string
	if effectiveExtraLLMsFile != "" {
		raw, err := os.ReadFile(effectiveExtraLLMsFile)
		if err != nil {
			return fmt.Errorf("read extra-llms-file %s: %w", effectiveExtraLLMsFile, err)
		}
		extraLLMsMD = strings.TrimSpace(string(raw))
	}

	var customCSSBytes []byte
	var customCSSURL string
	if effectiveCustomCSSFile != "" {
		raw, err := os.ReadFile(effectiveCustomCSSFile)
		if err != nil {
			return fmt.Errorf("read custom-css-file %s: %w", effectiveCustomCSSFile, err)
		}
		if len(raw) > 256*1024 {
			return fmt.Errorf("custom-css-file %s exceeds 256 KiB limit (%d bytes)", effectiveCustomCSSFile, len(raw))
		}
		customCSSBytes = raw
		customCSSURL = renderer.CustomCSSVersionedURL(customCSSBytes)
	}

	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		return fmt.Errorf("mkdir data-dir: %w", err)
	}

	authCfg := server.AuthConfig{
		Mode:                         strings.TrimSpace(*authMode),
		GoogleClientID:               strings.TrimSpace(*googleClientID),
		GoogleClientSecret:           strings.TrimSpace(*googleClientSecret),
		GoogleAllowedDomains:         splitCSV(*googleAllowedDomains),
		GoogleAllowConfiguredAuthors: *googleAllowConfiguredAuthors,
		AllowBearerTokens:            *allowBearerTokens,
		AllowURLEmbeddedTokens:       !strings.EqualFold(strings.TrimSpace(*authMode), server.AuthModeGoogleSSO),
	}
	if err := authCfg.Validate(*baseURL); err != nil {
		return err
	}
	if authCfg.IsGoogleSSO() {
		sec, err := loadOrCreateSessionSecret(*dataDir, strings.TrimSpace(*sessionSecretFlag))
		if err != nil {
			return fmt.Errorf("load session secret: %w", err)
		}
		authCfg.SessionSecret = sec
	}

	mailCfg := store.MailConfig{
		BookTitle:  effectiveTitle,
		From:       effectiveMailFrom,
		ReplyTo:    effectiveMailReplyTo,
		Recipients: effectiveAlertRecipients,
	}

	dbPath := filepath.Join(*dataDir, "book_studio.db")
	repoDir := filepath.Join(*dataDir, "repo")
	alerter := store.NewAlertNotifier(effectiveResendKey, effectiveResendEndpoint, *baseURL, 0, mailCfg)
	defer alerter.Wait()

	st, err := store.Open(dbPath)
	if err != nil {
		alerter.NotifyError(ctx, "startup_sqlite_error", err.Error(), "Failed to open SQLite store at "+dbPath)
		return fmt.Errorf("open sqlite store: %w", err)
	}
	defer func() { _ = st.Close() }()
	_ = os.Chmod(dbPath, 0o600)

	if effectiveAuthorsFile != "" {
		authorsCfg, err := store.LoadAuthorsFile(effectiveAuthorsFile)
		if err != nil {
			return fmt.Errorf("load authors-file %s: %w", effectiveAuthorsFile, err)
		}
		if err := st.SyncConfiguredAuthors(ctx, authorsCfg); err != nil {
			return fmt.Errorf("sync authors-file %s: %w", effectiveAuthorsFile, err)
		}
		log.Printf("synced %d co-author(s) from %s", len(authorsCfg), effectiveAuthorsFile)
	}
	if existingAuthors, err := st.ListAuthors(ctx); err == nil && len(existingAuthors) == 0 {
		log.Printf("no active co-authors configured yet; add one with: ghostbook authors add --data-dir %s --id alice --name \"Alice Chen\" --email alice@example.com", *dataDir)
	}

	if *sendInvites {
		if effectiveResendKey == "" || effectiveMailFrom == "" {
			log.Printf("warning: --send-invites enabled but skipped because --resend-api-key or --mail-from is empty")
		} else {
			sentCount, err := st.SendPendingAuthorInvites(ctx, *baseURL, effectiveResendKey, effectiveResendEndpoint, mailCfg)
			if err != nil {
				log.Printf("warning: send pending author invites failed (sent=%d): %v", sentCount, err)
				alerter.NotifyError(ctx, "startup_invite_error", err.Error(), "Failed to send pending author invites")
			} else if sentCount > 0 {
				log.Printf("dispatched %d co-author invite email(s) via Resend", sentCount)
			}
		}
	}

	eng, err := engine.NewBookEngineWithConfig(repoDir, st, *baseURL, engine.EngineConfig{
		BookTitle:         effectiveTitle,
		BookKicker:        effectiveKicker,
		MCPName:           effectiveMCPName,
		HidePoweredBy:     *hidePoweredBy,
		ExtraLLMsMarkdown: extraLLMsMD,
		BannedWords:       effectiveBannedWords,
		CustomCSSURL:      customCSSURL,
	}, effectiveRemoteURL)
	if err != nil {
		alerter.NotifyError(ctx, "startup_engine_error", err.Error(), "Failed to initialize BookEngine at "+repoDir)
		return fmt.Errorf("init book engine: %w", err)
	}
	eng.SetAlertNotifier(alerter)
	briefSynth := engine.NewBriefSynthesizerWithConfig(engine.BriefSynthesizerConfig{
		APIKey:                effectiveGeminiKey,
		Model:                 effectiveGeminiModel,
		Endpoint:              effectiveGeminiEndpoint,
		VertexProject:         effectiveVertexProject,
		VertexLocation:        effectiveVertexLocation,
		VertexCredentialsFile: effectiveVertexCreds,
	})
	eng.SetBriefSynthesizer(briefSynth)

	runCtx, cancelRun := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() {
		cancelRun()
		wg.Wait()
	}()

	if briefSynth.Enabled() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			eng.StartBriefingSynthesizer(runCtx, *briefingDebounce)
		}()
	}

	if effectiveRemoteURL != "" {
		safeRemote := redactRemoteURL(effectiveRemoteURL)
		if err := eng.ConfigureRemote(effectiveRemoteURL); err != nil {
			log.Printf("warning: configure git remote (%s) failed: %v", safeRemote, err)
		} else {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := eng.SyncWithRemote(runCtx); err != nil && runCtx.Err() == nil {
					log.Printf("warning: initial git remote sync (%s) failed: %v", safeRemote, err)
				} else if err == nil {
					log.Printf("synced initial book repository with remote %s", safeRemote)
				}
				eng.StartPeriodicGitHubSync(runCtx, *syncInterval)
			}()
		}
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", *addr, err)
	}

	var pprofLn net.Listener
	var pprofSrv *http.Server
	if effectivePprofAddr != "" {
		pprofLn, err = net.Listen("tcp", effectivePprofAddr)
		if err != nil {
			_ = ln.Close()
			return fmt.Errorf("listen pprof %s: %w", effectivePprofAddr, err)
		}
		pprofSrv = &http.Server{
			Handler:           server.NewPprofHandler(),
			BaseContext:       func(net.Listener) context.Context { return runCtx },
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       60 * time.Second,
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			log.Printf("GhostBook loopback pprof listening on %s", pprofLn.Addr().String())
			if pErr := pprofSrv.Serve(pprofLn); pErr != nil && !errors.Is(pErr, http.ErrServerClosed) {
				log.Printf("warning: pprof server stopped with error: %v", pErr)
			}
		}()
	}

	telemetry := server.NewRequestTelemetry()
	wg.Add(1)
	go func() {
		defer wg.Done()
		server.StartRuntimeHeartbeat(runCtx, eng, version, telemetry, 30*time.Minute)
	}()

	handler := server.NewHTTPHandler(eng, server.HTTPHandlerOptions{
		AllowedHosts:   effectiveAllowedHosts,
		URLPrefixStrip: effectivePrefixStrip,
		Version:        version,
		Telemetry:      telemetry,
		CustomCSS:      customCSSBytes,
		Auth:           authCfg,
	})
	httpSrv := &http.Server{
		Handler:           handler,
		BaseContext:       func(net.Listener) context.Context { return runCtx },
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-runCtx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var shutWG sync.WaitGroup
		if pprofSrv != nil {
			shutWG.Add(1)
			go func() {
				defer shutWG.Done()
				if err := pprofSrv.Shutdown(shutCtx); err != nil {
					_ = pprofSrv.Close()
				}
			}()
		}
		shutWG.Add(1)
		go func() {
			defer shutWG.Done()
			if err := httpSrv.Shutdown(shutCtx); err != nil {
				_ = httpSrv.Close()
			}
		}()
		shutWG.Wait()
	}()

	if snap := eng.CurrentSnapshot(); snap != nil {
		slog.Info("ghostbook_started",
			"version", version,
			"addr", ln.Addr().String(),
			"head_rev", fmt.Sprintf("r%d", snap.HeadRevisionNumber),
			"head_sha", snap.HeadCommitSHA,
			"chapters", len(snap.Chapters),
			"language", snap.DisplayLanguage(),
		)
	}
	log.Printf("%s (GhostBook %s) listening on %s (base=%s, data=%s)", effectiveTitle, version, ln.Addr().String(), *baseURL, *dataDir)
	serveErr := httpSrv.Serve(ln)
	cancelRun()
	<-shutdownDone
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return fmt.Errorf("http server error: %w", serveErr)
	}
	return nil
}

func runAuthorsCommand(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: ghostbook authors <list|add|revoke|rotate-key> [flags]")
	}
	sub := args[0]
	switch sub {
	case "list":
		fs := flag.NewFlagSet("ghostbook authors list", flag.ContinueOnError)
		fs.SetOutput(out)
		dataDir := fs.String("data-dir", firstNonEmpty(os.Getenv("GHOSTBOOK_DATA_DIR"), "./data"), "Directory containing book_studio.db")
		baseURL := fs.String("base-url", firstNonEmpty(os.Getenv("GHOSTBOOK_BASE_URL"), "http://127.0.0.1:8090"), "Public base URL for personalized URLs")
		if err := fs.Parse(args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return fmt.Errorf("parse flags: %w", err)
		}
		if fs.NArg() > 0 {
			return fmt.Errorf("unexpected argument %q for authors list", fs.Arg(0))
		}
		dbPath := filepath.Join(*dataDir, "book_studio.db")
		if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
			_, _ = fmt.Fprintln(out, "No co-authors configured.")
			return nil
		}
		st, err := store.Open(dbPath)
		if err != nil {
			return fmt.Errorf("open sqlite store: %w", err)
		}
		defer func() { _ = st.Close() }()

		authors, err := st.ListAuthors(ctx)
		if err != nil {
			return fmt.Errorf("list authors: %w", err)
		}
		if len(authors) == 0 {
			_, _ = fmt.Fprintln(out, "No co-authors configured.")
			return nil
		}
		base := strings.TrimRight(strings.TrimSpace(*baseURL), "/")
		for _, a := range authors {
			_, _ = fmt.Fprintf(out, "%s\t%s\t%s\n  Guide: %s/u/%s/guide\n  MCP:   %s/u/%s/mcp\n",
				a.ID, a.DisplayName, a.GitEmail, base, a.AuthIdentifier(), base, a.AuthIdentifier())
		}
		return nil

	case "add":
		fs := flag.NewFlagSet("ghostbook authors add", flag.ContinueOnError)
		fs.SetOutput(out)
		dataDir := fs.String("data-dir", firstNonEmpty(os.Getenv("GHOSTBOOK_DATA_DIR"), "./data"), "Directory containing book_studio.db")
		baseURL := fs.String("base-url", firstNonEmpty(os.Getenv("GHOSTBOOK_BASE_URL"), "http://127.0.0.1:8090"), "Public base URL for personalized URLs")
		id := fs.String("id", "", "Short lowercase author ID (e.g. alice)")
		name := fs.String("name", "", "Author full display name (e.g. \"Alice Chen\")")
		email := fs.String("email", "", "Author Git commit email (e.g. alice@example.com)")
		badge := fs.String("badge", "", "Optional role badge shown on setup guide (defaults to \"Co-Author\" for new authors; preserved on update if omitted)")
		aliases := fs.String("aliases", "", "Optional comma-separated login aliases")
		if err := fs.Parse(args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return fmt.Errorf("parse flags: %w", err)
		}
		if fs.NArg() > 0 {
			return fmt.Errorf("unexpected argument %q for authors add", fs.Arg(0))
		}
		if strings.TrimSpace(*id) == "" || strings.TrimSpace(*name) == "" || strings.TrimSpace(*email) == "" {
			return fmt.Errorf("--id, --name, and --email are required")
		}
		if err := os.MkdirAll(*dataDir, 0o700); err != nil {
			return fmt.Errorf("mkdir data-dir: %w", err)
		}
		dbPath := filepath.Join(*dataDir, "book_studio.db")
		st, err := store.Open(dbPath)
		if err != nil {
			return fmt.Errorf("open sqlite store: %w", err)
		}
		defer func() { _ = st.Close() }()
		_ = os.Chmod(dbPath, 0o600)

		author, err := st.UpsertAuthor(ctx, store.AuthorConfig{
			ID:          *id,
			DisplayName: *name,
			Email:       *email,
			Badge:       *badge,
			Aliases:     splitCSV(*aliases),
		})
		if err != nil {
			return fmt.Errorf("upsert author: %w", err)
		}
		base := strings.TrimRight(strings.TrimSpace(*baseURL), "/")
		_, _ = fmt.Fprintf(out, "Saved author %s (%s <%s>)\nGuide: %s/u/%s/guide\nMCP:   %s/u/%s/mcp\n",
			author.ID, author.DisplayName, author.GitEmail, base, author.AuthIdentifier(), base, author.AuthIdentifier())
		return nil

	case "revoke":
		fs := flag.NewFlagSet("ghostbook authors revoke", flag.ContinueOnError)
		fs.SetOutput(out)
		dataDir := fs.String("data-dir", firstNonEmpty(os.Getenv("GHOSTBOOK_DATA_DIR"), "./data"), "Directory containing book_studio.db")
		id := fs.String("id", "", "Author ID or email to revoke")
		if err := fs.Parse(args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return fmt.Errorf("parse flags: %w", err)
		}
		if fs.NArg() > 0 {
			return fmt.Errorf("unexpected argument %q for authors revoke", fs.Arg(0))
		}
		if strings.TrimSpace(*id) == "" {
			return fmt.Errorf("--id is required")
		}
		dbPath := filepath.Join(*dataDir, "book_studio.db")
		if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("database not found at %s (check --data-dir)", dbPath)
		}
		st, err := store.Open(dbPath)
		if err != nil {
			return fmt.Errorf("open sqlite store: %w", err)
		}
		defer func() { _ = st.Close() }()
		if err := st.RevokeAuthor(ctx, *id); err != nil {
			return fmt.Errorf("revoke author: %w", err)
		}
		_, _ = fmt.Fprintf(out, "Revoked author %s (all tokens invalidated)\n", strings.TrimSpace(*id))
		return nil

	case "rotate-key":
		fs := flag.NewFlagSet("ghostbook authors rotate-key", flag.ContinueOnError)
		fs.SetOutput(out)
		dataDir := fs.String("data-dir", firstNonEmpty(os.Getenv("GHOSTBOOK_DATA_DIR"), "./data"), "Directory containing book_studio.db")
		baseURL := fs.String("base-url", firstNonEmpty(os.Getenv("GHOSTBOOK_BASE_URL"), "http://127.0.0.1:8090"), "Public base URL for personalized URLs")
		id := fs.String("id", "", "Author ID or email whose secret key to rotate")
		if err := fs.Parse(args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return fmt.Errorf("parse flags: %w", err)
		}
		if fs.NArg() > 0 {
			return fmt.Errorf("unexpected argument %q for authors rotate-key", fs.Arg(0))
		}
		if strings.TrimSpace(*id) == "" {
			return fmt.Errorf("--id is required")
		}
		dbPath := filepath.Join(*dataDir, "book_studio.db")
		if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("database not found at %s (check --data-dir)", dbPath)
		}
		st, err := store.Open(dbPath)
		if err != nil {
			return fmt.Errorf("open sqlite store: %w", err)
		}
		defer func() { _ = st.Close() }()
		author, err := st.RotateAuthorSecretKey(ctx, *id)
		if err != nil {
			return fmt.Errorf("rotate author key: %w", err)
		}
		base := strings.TrimRight(strings.TrimSpace(*baseURL), "/")
		_, _ = fmt.Fprintf(out, "Rotated secret key for %s (%s <%s>)\nGuide: %s/u/%s/guide\nMCP:   %s/u/%s/mcp\n",
			author.ID, author.DisplayName, author.GitEmail, base, author.AuthIdentifier(), base, author.AuthIdentifier())
		return nil

	default:
		return fmt.Errorf("unknown authors subcommand %q (expected list, add, revoke, or rotate-key)", sub)
	}
}

func runDemoCommand(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ghostbook demo", flag.ContinueOnError)
	fs.SetOutput(out)
	var (
		addr    = fs.String("addr", firstNonEmpty(os.Getenv("GHOSTBOOK_ADDR"), "127.0.0.1:8090"), "Local HTTP listen address for the interactive demo")
		baseURL = fs.String("base-url", "", "Optional canonical base URL (defaults to http://<bound-addr>)")
		dataDir = fs.String("data-dir", "", "Optional persistent directory for demo data (defaults to a temporary directory cleaned up on exit)")
		reset   = fs.Bool("reset", false, "Reset and re-seed --data-dir before starting the demo server")
		large   = fs.Bool("large", false, "Seed a deterministic large synthetic graph (135 entities, 200+ relations, 52 chapters) for large-graph QA")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("parse flags: %w", err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q for demo", fs.Arg(0))
	}

	effectiveDataDir := strings.TrimSpace(*dataDir)
	ephemeral := false
	if effectiveDataDir == "" {
		tmpDir, err := os.MkdirTemp("", "ghostbook-demo-*")
		if err != nil {
			return fmt.Errorf("create temp demo dir: %w", err)
		}
		effectiveDataDir = tmpDir
		ephemeral = true
		defer func() { _ = os.RemoveAll(tmpDir) }()
	} else if *reset {
		for _, artifact := range []string{"repo", "book_studio.db", "book_studio.db-wal", "book_studio.db-shm"} {
			if err := os.RemoveAll(filepath.Join(effectiveDataDir, artifact)); err != nil {
				return fmt.Errorf("reset demo artifact %s in %s: %w", artifact, effectiveDataDir, err)
			}
		}
	}

	if err := os.MkdirAll(effectiveDataDir, 0o700); err != nil {
		return fmt.Errorf("mkdir demo data-dir: %w", err)
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", *addr, err)
	}
	boundAddr := ln.Addr().String()
	effectiveBaseURL := strings.TrimRight(strings.TrimSpace(*baseURL), "/")
	if effectiveBaseURL == "" {
		host, port, splitErr := net.SplitHostPort(boundAddr)
		if splitErr == nil && (host == "" || host == "0.0.0.0" || host == "::") {
			effectiveBaseURL = "http://127.0.0.1:" + port
		} else {
			effectiveBaseURL = "http://" + boundAddr
		}
	}

	dbPath := filepath.Join(effectiveDataDir, "book_studio.db")
	repoDir := filepath.Join(effectiveDataDir, "repo")
	st, err := store.Open(dbPath)
	if err != nil {
		_ = ln.Close()
		return fmt.Errorf("open demo sqlite store: %w", err)
	}
	defer func() { _ = st.Close() }()
	_ = os.Chmod(dbPath, 0o600)

	eng, err := engine.NewBookEngineWithConfig(repoDir, st, effectiveBaseURL, engine.EngineConfig{
		BookTitle:         "Atlas Systems Handbook",
		BookKicker:        "Interactive Demo",
		MCPName:           "ghostbook-demo",
		InitialCommitTime: time.Now().UTC().Truncate(time.Second).Add(-120 * time.Hour),
	})
	if err != nil {
		_ = ln.Close()
		return fmt.Errorf("init demo book engine: %w", err)
	}

	var demoRes *engine.DemoSeedResult
	if *large {
		demoRes, err = engine.SeedLargeDemoBook(ctx, eng)
	} else {
		demoRes, err = engine.SeedDemoBook(ctx, eng)
	}
	if err != nil {
		_ = ln.Close()
		return fmt.Errorf("seed demo book: %w", err)
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	handler := server.NewHTTPHandler(eng, server.HTTPHandlerOptions{Version: version})
	httpSrv := &http.Server{
		Handler:           handler,
		BaseContext:       func(net.Listener) context.Context { return runCtx },
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-runCtx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutCtx); err != nil {
			_ = httpSrv.Close()
		}
	}()

	storageMode := effectiveDataDir
	if ephemeral {
		storageMode = effectiveDataDir + " (ephemeral, cleaned up on exit)"
	}
	_, _ = fmt.Fprintf(out, "\nGhostBook Interactive Demo (%s) listening on %s\n", version, boundAddr)
	_, _ = fmt.Fprintf(out, "Book:    Atlas Systems Handbook (r%d · %s)\n", demoRes.HeadRevision, demoRes.HeadSHA)
	_, _ = fmt.Fprintf(out, "Data:    %s\n\n", storageMode)
	_, _ = fmt.Fprintf(out, "Explore in your browser:\n")
	_, _ = fmt.Fprintf(out, "  Timeline:        %s/\n", effectiveBaseURL)
	_, _ = fmt.Fprintf(out, "  Action Board:    %s/board\n", effectiveBaseURL)
	_, _ = fmt.Fprintf(out, "  Graph Explorer:  %s/graph\n", effectiveBaseURL)
	_, _ = fmt.Fprintf(out, "  Chapter 1:       %s/chapters/01-system-architecture\n", effectiveBaseURL)
	_, _ = fmt.Fprintf(out, "  History & Blame: %s/chapters/01-system-architecture/history\n", effectiveBaseURL)
	_, _ = fmt.Fprintf(out, "  Style & Config:  %s/STYLE_GUIDE\n", effectiveBaseURL)
	_, _ = fmt.Fprintf(out, "  Git Commit Log:  %s/changelog\n", effectiveBaseURL)
	_, _ = fmt.Fprintf(out, "  Agent Activity:  %s/activity\n", effectiveBaseURL)
	_, _ = fmt.Fprintf(out, "  Print Edition:   %s/print\n", effectiveBaseURL)
	_, _ = fmt.Fprintf(out, "  API Reference:   %s/api-docs\n", effectiveBaseURL)
	_, _ = fmt.Fprintf(out, "  Raw AI Index:    %s/llms.txt\n", effectiveBaseURL)
	if len(demoRes.Authors) > 0 {
		primary := demoRes.Authors[0]
		_, _ = fmt.Fprintf(out, "\nTry live AI authoring right away (%s):\n", primary.DisplayName)
		_, _ = fmt.Fprintf(out, "  Setup Guide:     %s/u/%s/guide\n", effectiveBaseURL, primary.AuthIdentifier())
		_, _ = fmt.Fprintf(out, "  Local MCP URL:   %s/u/%s/mcp\n", effectiveBaseURL, primary.AuthIdentifier())
	}
	if ephemeral {
		_, _ = fmt.Fprintf(out, "  Offline Lint:    ghostbook lint --data-dir ./demo-data (when started with --data-dir)\n")
	} else {
		_, _ = fmt.Fprintf(out, "  Offline Lint:    ghostbook lint --data-dir %s\n", effectiveDataDir)
	}
	_, _ = fmt.Fprintf(out, "\nPress Ctrl+C to stop.\n")

	serveErr := httpSrv.Serve(ln)
	cancelRun()
	<-shutdownDone
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return fmt.Errorf("demo http server error: %w", serveErr)
	}
	return nil
}

func runLintCommand(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ghostbook lint", flag.ContinueOnError)
	fs.SetOutput(out)
	var (
		dataDir     = fs.String("data-dir", firstNonEmpty(os.Getenv("GHOSTBOOK_DATA_DIR"), "./data"), "Directory for Git repo and SQLite WAL database")
		asJSON      = fs.Bool("json", false, "Emit machine-readable JSON output")
		strict      = fs.Bool("strict", false, "Exit non-zero if any health findings exist")
		maxFindings = fs.Int("max-findings", 0, "Maximum number of findings to return (default 100, max 500)")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	if *maxFindings < 0 || *maxFindings > 500 {
		return fmt.Errorf("invalid --max-findings %d: must be between 0 and 500", *maxFindings)
	}

	absDataDir, err := filepath.Abs(strings.TrimSpace(*dataDir))
	if err != nil {
		return fmt.Errorf("resolve data-dir: %w", err)
	}
	if _, err := os.Stat(absDataDir); err != nil {
		return fmt.Errorf("data-dir %q not accessible: %w", absDataDir, err)
	}
	dbPath := filepath.Join(absDataDir, "book_studio.db")
	dbInfo, err := os.Stat(dbPath)
	if err != nil || dbInfo.IsDir() {
		return fmt.Errorf("data-dir %q is not initialized (missing book_studio.db)", absDataDir)
	}
	repoGitPath := filepath.Join(absDataDir, "repo", ".git")
	if _, err := os.Stat(repoGitPath); err != nil {
		return fmt.Errorf("data-dir %q is not initialized (missing repo/.git)", absDataDir)
	}

	st, err := store.Open(dbPath)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer func() { _ = st.Close() }()

	eng, err := engine.NewBookEngineWithConfig(
		filepath.Join(absDataDir, "repo"),
		st,
		"http://127.0.0.1:8090",
		engine.EngineConfig{},
	)
	if err != nil {
		return fmt.Errorf("initialize book engine: %w", err)
	}

	res, err := eng.AuditBookHealth(ctx, &engine.AuditBookHealthInput{
		MaxFindings: int32(*maxFindings),
	})
	if err != nil {
		return fmt.Errorf("audit book health: %w", err)
	}

	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(res); err != nil {
			return fmt.Errorf("encode lint json: %w", err)
		}
	} else {
		_, _ = fmt.Fprintf(out, "GhostBook Health Audit (%d chapters, %d entities)\n", res.ChaptersScanned, res.EntitiesScanned)
		_, _ = fmt.Fprintf(out, "  broken_chapter_links:  %d\n", res.Counts.BrokenChapterLinks)
		_, _ = fmt.Fprintf(out, "  orphan_entities:       %d\n", res.Counts.OrphanEntities)
		_, _ = fmt.Fprintf(out, "  stale_primary_chapter: %d\n", res.Counts.StalePrimaryChapter)
		_, _ = fmt.Fprintf(out, "  noisy_aliases:         %d\n", res.Counts.NoisyAliases)
		_, _ = fmt.Fprintf(out, "  overdue_callouts:      %d\n", res.Counts.OverdueCallouts)
		_, _ = fmt.Fprintf(out, "  total_findings:        %d\n", res.Counts.TotalFindings)
		for _, f := range res.Findings {
			_, _ = fmt.Fprintf(out, "[%s] %s (%s): %s\n", strings.ToUpper(f.Severity), f.Category, f.SlugOrEntityID, f.Message)
		}
		if res.Truncated {
			_, _ = fmt.Fprintf(out, "... findings truncated (showing %d of %d)\n", len(res.Findings), res.Counts.TotalFindings)
		}
	}

	if *strict && res.Counts.TotalFindings > 0 {
		return fmt.Errorf("lint failed in strict mode: %d finding(s)", res.Counts.TotalFindings)
	}
	return nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func firstNonEmptyEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func parseEnvBool(envKey string) bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv(envKey)))
	return v == "1" || v == "true" || v == "yes"
}

func parseEnvBoolDefault(envKey string, defaultVal bool) bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv(envKey)))
	if v == "" {
		return defaultVal
	}
	return v == "1" || v == "true" || v == "yes"
}

func loadOrCreateSessionSecret(dataDir, provided string) ([]byte, error) {
	if provided != "" {
		return []byte(provided), nil
	}
	secretPath := filepath.Join(dataDir, "session.secret")
	if raw, err := os.ReadFile(secretPath); err == nil {
		trimmed := strings.TrimSpace(string(raw))
		if decoded, err := hex.DecodeString(trimmed); err == nil && len(decoded) >= 32 {
			return decoded, nil
		}
		if len(trimmed) >= 32 {
			return []byte(trimmed), nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	if err := os.WriteFile(secretPath, []byte(hex.EncodeToString(buf)+"\n"), 0o600); err != nil {
		return nil, err
	}
	return buf, nil
}

func parseEnvDuration(envKey string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(envKey))
	if raw == "" {
		return fallback
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	return fallback
}
