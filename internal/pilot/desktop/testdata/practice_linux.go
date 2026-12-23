// Launched by smoke.sh --practice MODEL:TAG with fixed bwrap arguments.
// Only this process can reach Ollama. The private desktop gets a pipe,
// never a network interface, model credentials or a generic model API.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/pilot/desktop"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "Use bash smoke.sh --practice MODEL:TAG")
		os.Exit(2)
	}
	if err := practice(os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "Practice stopped:", err)
		os.Exit(1)
	}
}

func practice(model string, args []string) error {
	planner, err := desktop.NewLocalDraftModel(model)
	if err != nil {
		return err
	}
	parent, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	// Direct child so cancellation closes the entire private namespace.
	cmd := exec.CommandContext(ctx, "bwrap", args...)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	fmt.Println("Ollama ·", model, "· 127.0.0.1 · disposable GTK windows · simulated approvals")
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		cancel()
		in.Close()
		if cmd.ProcessState == nil {
			cmd.Wait()
		}
	}()
	// One complete task and one interrupted before Preview. Never pass
	// strings supplied by the fixture to the model, or vice versa.
	expected := []string{"empty", "filled", "empty", "filled"}
	scanner := bufio.NewScanner(out)
	turn := 0
	for scanner.Scan() {
		line := scanner.Text()
		if line == "REJECTED" {
			return errors.New("the proposed action did not match the current draft state")
		}
		state, ok := strings.CutPrefix(line, "PLAN ")
		if !ok {
			fmt.Println(line)
			continue
		}
		if turn >= len(expected) || state != expected[turn] {
			return errors.New("unexpected observation")
		}
		start := time.Now()
		action, err := planner.Suggest(ctx, state == "filled")
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		turn++
		fmt.Printf("  %d  %s → %s  (%s)\n", turn, state, action, time.Since(start).Round(time.Millisecond))
		if _, err := fmt.Fprintln(in, action); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if turn != len(expected) {
		return errors.New("missing model turns")
	}
	return nil
}
