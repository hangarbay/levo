// Package cli implements the first interactive surface: a text session that
// starts a run, drives agent-loop steps, shows the full review card (no
// truncation), and applies review decisions. Non-interactive mode fails
// closed: review and pause states return without approving anything.
package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/hangarbay/levo/internal/core/agentloop"
	"github.com/hangarbay/levo/internal/core/orchestrator"
	"github.com/hangarbay/levo/internal/core/runcontrol"
	"github.com/hangarbay/levo/internal/domain"
)

// App is the text surface over an agent loop and the session orchestrator.
type App struct {
	In          io.Reader
	Out         io.Writer
	Loop        *agentloop.Runner
	Orch        *orchestrator.Orchestrator
	Ctl         *runcontrol.Controller
	Interactive bool
}

// Run starts cmd and drives it until completion, pause, or cancellation.
func (a *App) Run(ctx context.Context, cmd domain.RunCommand) (domain.RunId, error) {
	if a.Loop == nil || a.Orch == nil || a.Ctl == nil {
		return "", errors.New("cli: loop, orchestrator, and run control are required")
	}
	out := a.Out
	if out == nil {
		out = io.Discard
	}
	in := a.In
	if in == nil {
		in = strings.NewReader("")
	}
	scanner := bufio.NewScanner(in)

	runID, err := a.Orch.Start(ctx, cmd)
	if err != nil {
		fmt.Fprintf(out, "error: %v\n", err)
		return "", err
	}
	fmt.Fprintf(out, "run %s started\n", runID)

	for i := 0; i < 200; i++ {
		state, err := a.Ctl.State(runID)
		if err != nil {
			return runID, err
		}
		switch state {
		case domain.RunStateRunning:
			res, err := a.Loop.RunStep(ctx, runID)
			a.printOutcomes(out, res)
			if err != nil {
				fmt.Fprintf(out, "step error: %v\n", err)
				return runID, err
			}
			if res.Done {
				if err := a.Orch.Complete(ctx, runID); err != nil {
					fmt.Fprintf(out, "complete error: %v\n", err)
					return runID, err
				}
				fmt.Fprintln(out, "completed")
				return runID, nil
			}
			if res.Paused && res.Note != "" {
				fmt.Fprintf(out, "paused: %s\n", res.Note)
			}

		case domain.RunStateAwaitingReview:
			action, ok := a.Loop.PendingReview(runID)
			if !ok {
				fmt.Fprintln(out, "paused: awaiting review")
				return runID, nil
			}
			printReview(out, action)
			if !a.Interactive {
				fmt.Fprintln(out, "paused: review required (non-interactive run fails closed)")
				return runID, nil
			}
			switch a.prompt(scanner, out, "decision [approve/renew/deny/handoff/stop]: ") {
			case "approve":
				res, err := a.Loop.Review(ctx, runID, domain.ReviewDecision{Kind: domain.ReviewApprove})
				a.printOutcomes(out, res)
				if err != nil {
					fmt.Fprintf(out, "review error: %v\n", err)
				}
			case "renew":
				res, err := a.Loop.Review(ctx, runID, domain.ReviewDecision{Kind: domain.ReviewRenew})
				a.printOutcomes(out, res)
				if err != nil {
					fmt.Fprintf(out, "renew error: %v\n", err)
				} else {
					fmt.Fprintln(out, "re-presented: review the current content again")
				}
			case "deny":
				res, err := a.Loop.Review(ctx, runID, domain.ReviewDecision{Kind: domain.ReviewDeny})
				a.printOutcomes(out, res)
				if err != nil {
					fmt.Fprintf(out, "deny error: %v\n", err)
				}
			case "handoff":
				if err := a.Loop.Handoff(ctx, runID, "user handoff"); err != nil {
					fmt.Fprintf(out, "handoff error: %v\n", err)
				} else {
					fmt.Fprintln(out, "handed off: the step is yours; the agent is paused")
				}
			case "stop":
				return runID, a.cancel(ctx, out, runID)
			default:
				fmt.Fprintln(out, "unknown choice")
			}

		case domain.RunStateNeedsReview:
			fmt.Fprintln(out, "paused: needs review")
			if !a.Interactive {
				fmt.Fprintln(out, "paused: non-interactive run stops here (nothing was approved)")
				return runID, nil
			}
			switch a.prompt(scanner, out, "resume/stop: ") {
			case "resume":
				if err := a.Orch.Resume(ctx, domain.RunCommand{Kind: domain.CommandResume, RunID: &runID}); err != nil {
					fmt.Fprintf(out, "resume error: %v\n", err)
				}
			case "stop":
				return runID, a.cancel(ctx, out, runID)
			default:
				fmt.Fprintln(out, "unknown choice")
			}

		case domain.RunStateBudgetPaused:
			limit, _ := a.Ctl.ExceededLimit(runID)
			fmt.Fprintf(out, "paused: budget hit (%s); resuming requires extending that limit\n", limit)
			if !a.Interactive {
				fmt.Fprintln(out, "paused: non-interactive run stops here (no automatic resume)")
				return runID, nil
			}
			answer := a.prompt(scanner, out, "new limit value or 'stop': ")
			if answer == "stop" || answer == "" {
				return runID, a.cancel(ctx, out, runID)
			}
			adj, err := adjustmentFor(limit, answer)
			if err != nil {
				fmt.Fprintf(out, "invalid value: %v\n", err)
				continue
			}
			if err := a.Orch.Resume(ctx, domain.RunCommand{Kind: domain.CommandResume, RunID: &runID, Adjustment: adj}); err != nil {
				fmt.Fprintf(out, "resume error: %v\n", err)
			}

		case domain.RunStateEnded:
			fmt.Fprintln(out, "completed")
			return runID, nil
		case domain.RunStateCancelled:
			fmt.Fprintln(out, "cancelled")
			return runID, nil
		}
	}
	return runID, errors.New("cli: step limit reached without a terminal state")
}

func (a *App) cancel(ctx context.Context, out io.Writer, runID domain.RunId) error {
	if err := a.Orch.Cancel(ctx, domain.RunCommand{Kind: domain.CommandCancel, RunID: &runID}); err != nil {
		fmt.Fprintf(out, "cancel error: %v\n", err)
		return err
	}
	fmt.Fprintln(out, "cancelled")
	return nil
}

func (a *App) printOutcomes(out io.Writer, res agentloop.StepResult) {
	for _, o := range res.Outcomes {
		fmt.Fprintf(out, "  step: %s\n", o)
	}
}

// printReview prints the complete review card: target, every argument, and the
// full proposed content with no truncation.
func printReview(out io.Writer, action domain.Action) {
	fmt.Fprintln(out, "=== review required ===")
	fmt.Fprintf(out, "action: %s (%s) on %s\n", action.Kind, action.Class, action.Target.App)
	if action.Target.WindowTitle != nil {
		fmt.Fprintf(out, "window: %s\n", *action.Target.WindowTitle)
	}
	if action.Target.ElementID != nil {
		fmt.Fprintf(out, "element: %s\n", *action.Target.ElementID)
	}
	if action.Target.DisplayID != nil {
		fmt.Fprintf(out, "display: %s\n", *action.Target.DisplayID)
	}
	fmt.Fprintln(out, "arguments:")
	if len(action.Arguments) == 0 {
		fmt.Fprintln(out, "  (none)")
	}
	for _, kv := range agentloop.SortedArgs(action) {
		fmt.Fprintf(out, "  %s\n", kv)
	}
	fmt.Fprintln(out, "content:")
	if action.ProposedContent == nil {
		fmt.Fprintln(out, "  (none)")
	} else {
		fmt.Fprintln(out, *action.ProposedContent)
	}
}

func (a *App) prompt(scanner *bufio.Scanner, out io.Writer, label string) string {
	fmt.Fprint(out, label)
	if !scanner.Scan() {
		return "stop" // EOF is a stop, never an approval
	}
	return strings.ToLower(strings.TrimSpace(scanner.Text()))
}

func adjustmentFor(limit, value string) (*domain.BudgetAdjustment, error) {
	n, err := parseInt(value)
	if err != nil || n <= 0 {
		return nil, errors.New("expected a positive integer")
	}
	adj := &domain.BudgetAdjustment{}
	switch limit {
	case runcontrol.LimitMaxSteps:
		adj.Steps = &n
	case runcontrol.LimitMaxRetries:
		adj.MaxRetries = &n
	case runcontrol.LimitCostMilli:
		v := int64(n)
		adj.CostMilli = &v
	case runcontrol.LimitWallClockSeconds:
		v := int64(n)
		adj.WallClockSeconds = &v
	default:
		return nil, fmt.Errorf("limit %q cannot be adjusted", limit)
	}
	return adj, nil
}

func parseInt(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("empty")
	}
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, errors.New("not a number")
		}
		n = n*10 + int(r-'0')
		if n > 1<<30 {
			return 0, errors.New("too large")
		}
	}
	return n, nil
}
