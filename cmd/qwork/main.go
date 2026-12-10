// Command qwork — minimal core-loop runner.
//
// v0.3 adds opencode-go (chat/completions + identity headers):
// qwork.toml -> internal/config -> internal/llm factory -> agent loop.
//
// Usage:
//
//	qwork "your prompt"              # single prompt, print final answer
//	echo "hi" | qwork                # stdin prompt
//	qwork -maxsteps 10 "prompt"      # custom turn limit
//	qwork -root /tmp/ws "prompt"     # tool workspace root
//	qwork -config ./qwork.toml "..." # explicit config file
//	qwork -provider ollama -model llama3.1 "..."  # flag overrides config
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/DemonGiggle/qwork/internal/agent"
	"github.com/DemonGiggle/qwork/internal/config"
	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/tools"
)

const version = "v0.3.0-qcode-a0ec122"

func main() {
	var (
		maxSteps  = flag.Int("maxsteps", 0, "max model turns per prompt (0 = from config)")
		root      = flag.String("root", ".", "tool workspace root")
		showVer   = flag.Bool("version", false, "print version")
		cfgPath   = flag.String("config", "", "config file path (default ./qwork.toml)")
		provFlag  = flag.String("provider", "", "provider override: echo/openai/ollama/opencode-go")
		modelFlag = flag.String("model", "", "model override")
	)
	flag.Parse()
	if *showVer {
		fmt.Println("qwork", version)
		return
	}

	cfg, usedPath, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		os.Exit(1)
	}
	// Flags override config.
	provName := cfg.Provider.Name
	if strings.TrimSpace(*provFlag) != "" {
		provName = *provFlag
	}
	model := cfg.Provider.Model
	if strings.TrimSpace(*modelFlag) != "" {
		model = *modelFlag
	}
	steps := cfg.Agent.MaxSteps
	if *maxSteps > 0 {
		steps = *maxSteps
	}

	prompt := strings.Join(flag.Args(), " ")
	if prompt == "" {
		// No args: try stdin (pipe or interactive one-liner).
		if fi, _ := os.Stdin.Stat(); fi != nil && (fi.Mode()&os.ModeCharDevice) == 0 {
			data, _ := io.ReadAll(os.Stdin)
			prompt = strings.TrimSpace(string(data))
		} else {
			fmt.Print("qwork> ")
			sc := bufio.NewScanner(os.Stdin)
			if sc.Scan() {
				prompt = sc.Text()
			}
		}
	}
	if strings.TrimSpace(prompt) == "" {
		fmt.Fprintln(os.Stderr, "usage: qwork [-config FILE] [-provider NAME] [-model NAME] [-maxsteps N] [-root DIR] \"prompt\"")
		os.Exit(2)
	}

	reg, err := tools.New(*root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tools:", err)
		os.Exit(1)
	}

	provider, model, err := llm.NewProvider(provName, model, cfg.Provider.APIKey, cfg.Provider.BaseURL)
	if err != nil {
		fmt.Fprintln(os.Stderr, "provider:", err)
		os.Exit(1)
	}

	if usedPath == "" && *cfgPath == "" && provName == "echo" {
		fmt.Fprintln(os.Stderr, "(no qwork.toml: using echo provider; copy qwork.toml.example to get started)")
	}

	ag := agent.NewWithDefaultSystem(provider, model, reg, nil, steps)
	final, err := ag.Run(context.Background(), prompt)
	if err != nil {
		fmt.Fprintln(os.Stderr, "run:", err)
		os.Exit(1)
	}
	fmt.Println(final)
}
