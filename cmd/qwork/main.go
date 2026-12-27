// Command qwork — local client-server AI workbench.
//
// Runtime and maintenance modes:
//
//	qwork "your prompt"              # CLI one-shot: prompt -> agent.Run -> print answer
//	qwork update                      # install a newer official release
//	qwork serve                       # server: localhost HTTP + embedded web UI + sessions API
//	qwork                             # no prompt on a terminal: same as serve (web is the product)
//
// Portable per docs/constitution.md: workdir = cwd (or -root),
// config only ./qwork.toml (or -config), agent files in workspace/, tmp/, and tools/, sessions in .qwork/.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/DemonGiggle/qwork/internal/agent"
	"github.com/DemonGiggle/qwork/internal/chatgptoauth"
	"github.com/DemonGiggle/qwork/internal/config"
	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/migration"
	"github.com/DemonGiggle/qwork/internal/qlog"
	"github.com/DemonGiggle/qwork/internal/server"
	"github.com/DemonGiggle/qwork/internal/tools"
	"github.com/DemonGiggle/qwork/internal/update"
	"github.com/DemonGiggle/qwork/internal/vault"
)

var version = "dev"

func main() {
	version = strings.TrimPrefix(version, "qwork-release:")
	if len(os.Args) > 1 && os.Args[1] == "update" {
		if len(os.Args) != 2 {
			fmt.Fprintln(os.Stderr, "usage: qwork update")
			os.Exit(2)
		}
		if err := update.Run(context.Background(), version, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "update:", err)
			os.Exit(1)
		}
		return
	}

	if dispatched, code, err := update.Dispatch(version, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "launch installed qwork:", err)
		os.Exit(1)
	} else if dispatched {
		os.Exit(code)
	}

	if len(os.Args) > 1 && os.Args[1] == "migrate-keys" {
		if len(os.Args) > 3 {
			fmt.Fprintln(os.Stderr, "usage: qwork migrate-keys [config-path]")
			os.Exit(2)
		}
		path := "qwork.toml"
		if len(os.Args) == 3 {
			path = os.Args[2]
		}
		count, err := config.MigrateKeys(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, "migrate-keys:", err)
			os.Exit(1)
		}
		fmt.Printf("Configuration checked. Created %d private key file(s) beside it. Keep them out of source control and shared folders.\n", count)
		return
	}
	if err := portableStartup(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	if len(os.Args) == 3 && os.Args[1] == "logout" && os.Args[2] == "chatgpt" {
		defer openWorkspace(".").Close()
		if err := chatgptoauth.Logout(context.Background(), ""); err != nil {
			fmt.Fprintln(os.Stderr, "logout:", err)
			os.Exit(1)
		}
		fmt.Println("Signed out of ChatGPT in QWork.")
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "login" && os.Args[2] == "chatgpt" {
		defer openWorkspace(".").Close()
		if err := server.ChatGPTLogin(context.Background(), "", os.Stdin, os.Stdout, http.DefaultClient); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	// `qwork serve ...` subcommand in any position (`qwork serve`,
	// `qwork -config x.toml serve`, ...): strip it before flag parsing.
	// `-serve` flag works too.
	serveArg := false
	filtered := []string{os.Args[0]}
	for _, a := range os.Args[1:] {
		if a == "serve" && !serveArg {
			serveArg = true
			continue
		}
		filtered = append(filtered, a)
	}
	os.Args = filtered

	var (
		approveTools = flag.Bool("approve-tools", false, "ask on the terminal before each gated tool call (CLI only)")
		maxSteps     = flag.Int("maxsteps", 0, "max model turns per prompt (0 = from config)")
		root         = flag.String("root", ".", "parent of workspace/, tmp/, tools/, and .qwork/sessions/ (default: launch directory)")
		showVer      = flag.Bool("version", false, "print version")
		cfgPath      = flag.String("config", "", "config file path (default ./qwork.toml). Convert legacy keys with qwork migrate-keys [config-path]")
		provFlag     = flag.String("provider", "", "provider ID or backend: echo/chatgpt/openai/ollama/opencode-go")
		modelFlag    = flag.String("model", "", "model override")
		serveFlag    = flag.Bool("serve", false, "start localhost web server (same as `qwork serve`)")
		listenFlg    = flag.String("listen", "", "listen addr override (default from [server] listen, e.g. 127.0.0.1:7788)")
		thinkFlag    = flag.String("thinking-level", "", "thinking level override: off/minimal/low/medium/high/xhigh (default from [provider] thinking_level)")
	)
	flag.Parse()
	if *showVer {
		fmt.Println("qwork", version)
		return
	}

	if strings.TrimSpace(*root) == "" {
		*root = "."
	}

	cfg, usedPath, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		os.Exit(1)
	}
	// Flags override config.
	if strings.TrimSpace(*provFlag) != "" {
		cfg.SelectProvider(*provFlag)
	}
	provName := cfg.Provider.Name
	model := cfg.Provider.Model
	if strings.TrimSpace(*modelFlag) != "" {
		model = *modelFlag
	}
	steps := cfg.Agent.MaxSteps
	if *maxSteps > 0 {
		steps = *maxSteps
	}
	listen := cfg.Server.Listen
	if strings.TrimSpace(*listenFlg) != "" {
		listen = strings.TrimSpace(*listenFlg)
	}
	thinkingLevel := cfg.Provider.ThinkingLevel
	if strings.TrimSpace(*thinkFlag) != "" {
		thinkingLevel = strings.TrimSpace(*thinkFlag)
	}
	cfg.Provider.Name = provName
	cfg.Provider.Model = model
	cfg.Agent.MaxSteps = steps
	cfg.Server.Listen = listen
	cfg.Provider.ThinkingLevel = thinkingLevel

	rest := strings.Join(flag.Args(), " ")
	serveMode := serveArg || *serveFlag
	if !serveMode && strings.TrimSpace(rest) == "" {
		// No prompt: pipe => CLI one-shot from stdin; terminal => server (web is the product).
		if fi, _ := os.Stdin.Stat(); fi != nil && (fi.Mode()&os.ModeCharDevice) == 0 {
			// piped stdin: fall through to CLI below.
		} else {
			serveMode = true
		}
	}

	if serveMode {
		if *approveTools {
			fmt.Fprintln(os.Stderr, "-approve-tools is only available in one-shot CLI mode")
			os.Exit(2)
		}
		lease := openWorkspace(*root)
		defer lease.Close()
		if cfg.Path == "" {
			cfg.Path = "qwork.toml"
		}
		runServe(cfg, *root, usedPath)
		return
	}

	// ---- CLI one-shot mode ----
	if cfg.Provider.KeyError != nil {
		fmt.Fprintln(os.Stderr, "provider:", cfg.Provider.KeyError)
		os.Exit(1)
	}
	prompt := rest
	if prompt == "" {
		if fi, _ := os.Stdin.Stat(); fi != nil && (fi.Mode()&os.ModeCharDevice) == 0 {
			data, _ := io.ReadAll(io.LimitReader(os.Stdin, 4<<20))
			prompt = strings.TrimSpace(string(data))
		}
	}
	if strings.TrimSpace(prompt) == "" {
		fmt.Fprintln(os.Stderr, "usage: qwork [-config FILE] [-provider NAME] [-model NAME] [-maxsteps N] [-root DIR] \"prompt\"")
		fmt.Fprintln(os.Stderr, "   or: qwork serve [-listen 127.0.0.1:7788] [-root DIR]   # localhost web UI")
		os.Exit(2)
	}

	lease := openWorkspace(*root)
	defer lease.Close()
	reg, err := tools.New(*root)
	if err == nil {
		err = reg.CheckPrivatePaths(cfg)
	}
	if err == nil {
		reg.CheckDocument = func(path string) error { return cfg.CheckPrivatePaths(path) }
		reg, err = reg.ForCLI()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "tools:", err)
		os.Exit(1)
	}

	provider, model, err := llm.NewProviderWithThinking(cfg.Provider.Backend(), model, cfg.Provider.APIKey, cfg.Provider.BaseURL, cfg.Provider.ThinkingLevel)
	if err != nil {
		fmt.Fprintln(os.Stderr, "provider:", err)
		os.Exit(1)
	}

	if closer, ok := provider.(io.Closer); ok {
		defer closer.Close()
	}
	if usedPath == "" && *cfgPath == "" && provName == "echo" {
		fmt.Fprintln(os.Stderr, "(no qwork.toml: using echo provider; copy qwork.toml.example to get started)")
	}

	versions, err := vault.New(*root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "vault:", err)
		os.Exit(1)
	}
	cleanup, err := reg.PinTools(versions)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tools:", err)
		os.Exit(1)
	}
	reg.ConfigureImages(cfg.ImageGen)
	ag := agent.NewWithDefaultSystem(provider, model, reg, os.Stdout, steps)
	ag.SetSensitiveValues(cfg.ProviderSecrets())
	if *approveTools {
		fi, err := os.Stdin.Stat()
		if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
			cleanup()
			fmt.Fprintln(os.Stderr, "-approve-tools requires terminal stdin")
			os.Exit(2)
		}
		ag.SetToolApprover(terminalApprover(os.Stdin, os.Stderr))
	}
	final, err := ag.Run(context.Background(), prompt)
	cleanup()
	if err != nil {
		fmt.Fprintln(os.Stderr, "run:", err)
		os.Exit(1)
	}
	if final == "" {
		fmt.Println()
	}
}

func openWorkspace(root string) io.Closer {
	lease, err := migration.Open(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "workspace:", err)
		os.Exit(1)
	}
	return lease
}

func runServe(cfg config.Config, workRoot, usedConfigPath string) {
	log := qlog.Default()
	srv, err := server.NewWithLogger(cfg, workRoot, version, log)
	if err != nil {
		fmt.Fprintln(os.Stderr, "server:", err)
		os.Exit(1)
	}
	addr := cfg.Server.Listen
	if strings.TrimSpace(addr) == "" {
		addr = "127.0.0.1:7788"
	}
	activeProvider, activeModel, think := srv.ActiveSelection()
	if think == "" {
		think = "default"
	}
	cfgSrc := usedConfigPath
	if cfgSrc == "" {
		cfgSrc = "(defaults; no qwork.toml)"
	}
	log.Serverf("boot version=%s config=%s workdir=%s sessions=%s/.qwork/sessions provider=%s model=%s thinking=%s maxsteps=%d",
		version, cfgSrc, workRoot, workRoot, activeProvider, activeModel, think, cfg.Agent.MaxSteps)
	fmt.Fprintf(os.Stderr, "qwork %s serving on http://%s  (workdir=%s provider=%s model=%s thinking=%s)\n",
		version, addr, workRoot, activeProvider, activeModel, think)
	fmt.Fprintf(os.Stderr, "open http://%s in your browser (localhost only)\n", addr)
	log.Serverf("listening on http://%s (localhost only)", addr)
	if server.AutoOpenBrowser() {
		// Pop the web UI (covers run.bat / run.sh serve and bare
		// terminal launch). Best effort: never blocks or stops serve.
		// QWORK_NO_BROWSER=1 disables it (headless / CI / remote).
		go server.OpenBrowserWhenReady(addr, 0)
		fmt.Fprintln(os.Stderr, "(opened browser; QWORK_NO_BROWSER=1 to disable)")
	}
	listener, err := net.Listen("tcp", addr)
	if err == nil {
		ctx, cancel := context.WithCancel(context.Background())
		go srv.RunAutomaticUpdates(ctx)
		err = http.Serve(listener, srv.Handler())
		cancel()
	}
	if err != nil {
		log.Serverf("stopped err=%v", err)
		fmt.Fprintln(os.Stderr, "serve:", err)
		os.Exit(1)
	}
}
