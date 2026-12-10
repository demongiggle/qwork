// Command qwork — minimal core-loop runner.
//
// v0.1 goal: compile + run. Wires the ported agent loop (internal/agent)
// to the basic tool registry (internal/tools) with an echo provider so no
// API key is needed. A real provider (OpenAI/Anthropic/Ollama) plugs into
// llm.Provider later, same as qcode.
//
// Usage:
//
//	qwork "your prompt"            # single prompt, print final answer
//	echo "hi" | qwork              # stdin prompt
//	qwork -maxsteps 10 "prompt"    # custom turn limit
//	qwork -root /tmp/ws "prompt"  # tool workspace root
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
	"github.com/DemonGiggle/qwork/internal/llm"
	"github.com/DemonGiggle/qwork/internal/tools"
)

const version = "v0.1.0-qcode-a0ec122"

func main() {
	var (
		maxSteps = flag.Int("maxsteps", 32, "max model turns per prompt")
		root     = flag.String("root", ".", "tool workspace root")
		showVer  = flag.Bool("version", false, "print version")
	)
	flag.Parse()
	if *showVer {
		fmt.Println("qwork", version)
		return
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
		fmt.Fprintln(os.Stderr, "usage: qwork [-maxsteps N] [-root DIR] \"prompt\"")
		os.Exit(2)
	}

	reg, err := tools.New(*root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tools:", err)
		os.Exit(1)
	}

	// v0.1: echo provider (no network). Swap for a real llm.Provider next.
	var provider llm.Provider = llm.EchoProvider{}

	ag := agent.NewWithDefaultSystem(provider, "echo", reg, nil, *maxSteps)
	final, err := ag.Run(context.Background(), prompt)
	if err != nil {
		fmt.Fprintln(os.Stderr, "run:", err)
		os.Exit(1)
	}
	fmt.Println(final)
}
