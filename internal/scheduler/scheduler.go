// Package scheduler runs a planned pipeline graph through an Executor.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/forgelinehq/forgeline/internal/executor"
	"github.com/forgelinehq/forgeline/internal/pipeline"
	"github.com/forgelinehq/forgeline/internal/redact"
	"github.com/forgelinehq/forgeline/internal/secrets"
)

// Status is the outcome of one step.
type Status string

const (
	StatusSucceeded Status = "succeeded"
	StatusCached    Status = "cached"   // not run: an earlier success with the same cache key exists
	StatusFailed    Status = "failed"   // exited non-zero, timed out, or could not run
	StatusSkipped   Status = "skipped"  // a step it needs did not succeed
	StatusCanceled  Status = "canceled" // the context ended before or while it ran
)

// ok reports whether the step counts as a success for its dependents.
func (s Status) ok() bool { return s == StatusSucceeded || s == StatusCached }

// StepResult is what happened to one step.
type StepResult struct {
	ID       string
	Status   Status
	ExitCode int
	// Err explains a failed or canceled step; for a skipped step it names the blocking step.
	Err      error
	Duration time.Duration
}

// Report is the full outcome of a run, in layer order then declaration order.
type Report struct {
	Steps []StepResult
}

// OK reports whether every step succeeded.
func (r *Report) OK() bool {
	for _, s := range r.Steps {
		if !s.Status.ok() {
			return false
		}
	}
	return true
}

// Options configures a run.
type Options struct {
	// Parallelism bounds how many steps run at once. Zero or less means 1.
	Parallelism int
	// Workspace is the host directory mounted into every step.
	Workspace string
	// Logs returns the writer for a step's output. Nil discards output. Each step gets its
	// own writer, but steps run concurrently, so a shared underlying writer must be safe
	// for concurrent use.
	Logs func(stepID string) io.Writer
	// Secrets are the values steps may request through permissions.secrets, by name. A step
	// receives only the ones it lists. Every value here is masked in every step's output,
	// including the ones that step did not request.
	Secrets map[string]string
	// SecretsDenied, if not empty, refuses every step that requests a secret and says why.
	// The run still executes steps that request none. Use it for runs that must not hold
	// secrets, such as ones started by untrusted input.
	SecretsDenied string
	// Workflow runs a workflow step: it starts a GitHub Actions workflow and, unless the step is
	// detached, waits for it. It returns nil when the step succeeded. Nil means this runner cannot
	// do it (the command line, for one), and such steps fail with a message saying so.
	Workflow func(ctx context.Context, s *pipeline.Step, logs io.Writer) error
	// WorkflowDenied, if not empty, refuses every workflow step and says why, like SecretsDenied.
	WorkflowDenied string
	// Build runs a build step (design note 043): it builds an image from the workspace and, where the caller allows
	// it, pushes it. Nil means this runner cannot build, and such steps fail with a message saying so.
	Build func(ctx context.Context, s *pipeline.Step, logs io.Writer) error
	// Eval runs an eval step (design note 050): it runs an agent's suite and returns an error unless every case
	// passes. Only a Forgeline server can; nil means this runner cannot.
	Eval func(ctx context.Context, s *pipeline.Step, logs io.Writer) error
	// EvalDenied, if not empty, refuses every eval step and says why, like WorkflowDenied.
	EvalDenied string
	// OnSecretsGranted, if set, is called for every step that is given secrets, after they are checked and before its container
	// starts: the secret names (never the values) and the network the step has (design note 005, T13).
	OnSecretsGranted func(stepID string, names []string, network string)
	// CapabilityMode is executor.CapsStrict or executor.CapsRelaxed (the default for empty). Every step container drops all
	// Linux capabilities and gets back the mode's baseline plus what the step lists in permissions.capabilities.
	CapabilityMode string
	// OnCapabilitiesGranted, if set, is called for every step that lists capabilities, with the ones it listed that the mode
	// did not already give, before its container starts.
	OnCapabilitiesGranted func(stepID string, names []string)
	// Limits are what every step container gets unless the step's resources say otherwise. Zero is no limit.
	Limits executor.Limits
	// LimitsAreMaximum stops a step raising a limit above Limits. Set it for a run of code nobody has reviewed.
	LimitsAreMaximum bool
	// OnLimitsRaised, if set, is called for a step that gets more than Limits, before its container starts.
	OnLimitsRaised func(stepID string, got executor.Limits)
	// OnSecretsRefused, if set, is called for a step that asked for secrets and did not get them, with the reason.
	OnSecretsRefused func(stepID string, names []string, why string)
	// OnStepStart, if set, is called just before a step is handed to the executor.
	OnStepStart func(stepID string)
	// OnStepDone, if set, is called once for every step with its final result, including
	// skipped and canceled steps. Both callbacks run on scheduler goroutines, possibly
	// concurrently, so they must be safe for concurrent use.
	OnStepDone func(StepResult)
}

// Run executes the graph layer by layer. When a step fails, every step that needs it,
// directly or indirectly, is skipped; unrelated steps still run to completion. Cancelling
// ctx stops running steps and marks everything not yet started as canceled.
func Run(ctx context.Context, g *pipeline.Graph, ex executor.Executor, opts Options) *Report {
	limit := opts.Parallelism
	if limit < 1 {
		limit = 1
	}
	sem := make(chan struct{}, limit)
	status := make(map[string]Status)
	report := &Report{}

	for _, layer := range g.Layers {
		results := make([]StepResult, len(layer))
		var wg sync.WaitGroup

		for i, step := range layer {
			finish := func(r StepResult) {
				results[i] = r
				if opts.OnStepDone != nil {
					opts.OnStepDone(r)
				}
			}
			if blocker := blockedBy(step, status); blocker != "" {
				finish(StepResult{ID: step.ID, Status: StatusSkipped,
					Err: fmt.Errorf("needs %q, which did not succeed", blocker)})
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					finish(StepResult{ID: step.ID, Status: StatusCanceled, Err: ctx.Err()})
					return
				}
				finish(runStep(ctx, step, ex, opts))
			}()
		}
		wg.Wait()

		for _, r := range results {
			status[r.ID] = r.Status
			report.Steps = append(report.Steps, r)
		}
	}
	return report
}

// blockedBy returns the first needed step that did not succeed, or "".
func blockedBy(s *pipeline.Step, status map[string]Status) string {
	for _, need := range s.Needs {
		if !status[need].ok() {
			return need
		}
	}
	return ""
}

func runStep(ctx context.Context, s *pipeline.Step, ex executor.Executor, opts Options) StepResult {
	if err := ctx.Err(); err != nil {
		return StepResult{ID: s.ID, Status: StatusCanceled, Err: err}
	}
	if s.Workflow != nil {
		return runWorkflowStep(ctx, s, opts)
	}
	if s.Build != nil {
		if opts.Build == nil {
			return StepResult{ID: s.ID, Status: StatusFailed, Err: errors.New("build steps need a runner with Docker, and this one cannot build")}
		}
		return runServerStep(ctx, s, opts, opts.Build)
	}
	if s.Eval != nil {
		switch {
		case opts.EvalDenied != "":
			return StepResult{ID: s.ID, Status: StatusFailed, Err: fmt.Errorf("eval step refused: %s", opts.EvalDenied)}
		case opts.Eval == nil:
			return StepResult{ID: s.ID, Status: StatusFailed, Err: errors.New("eval steps run only on a Forgeline server with its agents and a model, not here")}
		}
		return runServerStep(ctx, s, opts, opts.Eval)
	}
	run, err := toStepRun(s, opts.Workspace, opts.CapabilityMode)
	if err != nil {
		return StepResult{ID: s.ID, Status: StatusFailed, Err: err}
	}
	if opts.OnCapabilitiesGranted != nil {
		if extra := extraCapabilities(s, opts.CapabilityMode); len(extra) > 0 {
			opts.OnCapabilitiesGranted(s.ID, extra)
		}
	}
	limits, raised, held := limitsFor(s, opts.Limits, opts.LimitsAreMaximum)
	run.Limits = limits
	if len(held) > 0 && opts.Logs != nil {
		fmt.Fprintf(opts.Logs(s.ID), "forgeline: this run is untrusted, so %s stays at the default\n", strings.Join(held, " and "))
	}
	if raised && opts.OnLimitsRaised != nil {
		opts.OnLimitsRaised(s.ID, limits)
	}
	if run.Secrets, err = grantSecrets(s, opts); err != nil {
		if opts.OnSecretsRefused != nil && len(s.Permissions.Secrets) > 0 {
			opts.OnSecretsRefused(s.ID, s.Permissions.Secrets, err.Error())
		}
		return StepResult{ID: s.ID, Status: StatusFailed, Err: err}
	}
	if opts.OnSecretsGranted != nil && len(run.Secrets) > 0 {
		names := make([]string, 0, len(run.Secrets))
		for n := range run.Secrets {
			names = append(names, n)
		}
		sort.Strings(names)
		opts.OnSecretsGranted(s.ID, names, s.Permissions.Network)
	}
	var logs io.Writer = io.Discard
	if opts.Logs != nil {
		logs = opts.Logs(s.ID)
	}
	if len(opts.Secrets) > 0 {
		masked := redact.New(logs, secrets.Values(opts.Secrets))
		logs = masked
		defer masked.Close() // releases output held back in case it was the start of a value
	}

	if opts.OnStepStart != nil {
		opts.OnStepStart(s.ID)
	}
	start := time.Now()
	res, err := ex.Run(ctx, run, logs)
	out := StepResult{ID: s.ID, ExitCode: res.ExitCode, Duration: time.Since(start)}
	switch {
	case ctx.Err() != nil && err != nil:
		out.Status, out.Err = StatusCanceled, ctx.Err()
	case err != nil:
		out.Status, out.Err = StatusFailed, err
	case res.ExitCode != 0:
		out.Status, out.Err = StatusFailed, fmt.Errorf("exited with code %d", res.ExitCode)
	case res.Cached:
		out.Status = StatusCached
	default:
		out.Status = StatusSucceeded
	}
	return out
}

// runWorkflowStep runs a step that starts a GitHub workflow. The work happens in opts.Workflow, on
// the server; no container is involved, so none of the executor's rules apply, and the step needs
// the server's own approval (WorkflowDenied) instead.
func runWorkflowStep(ctx context.Context, s *pipeline.Step, opts Options) StepResult {
	fail := func(err error) StepResult { return StepResult{ID: s.ID, Status: StatusFailed, Err: err} }
	switch {
	case opts.WorkflowDenied != "":
		return fail(fmt.Errorf("workflow step refused: %s", opts.WorkflowDenied))
	case opts.Workflow == nil:
		return fail(errors.New("workflow steps run only on a Forgeline server that is connected to GitHub, not here"))
	}
	return runServerStep(ctx, s, opts, opts.Workflow)
}

// runServerStep runs a step whose work is a function of the runner (a workflow, a build or an eval), not a container the
// pipeline chose, with the step's timeout, its log and the masking of secret values.
func runServerStep(ctx context.Context, s *pipeline.Step, opts Options, work func(context.Context, *pipeline.Step, io.Writer) error) StepResult {
	fail := func(err error) StepResult { return StepResult{ID: s.ID, Status: StatusFailed, Err: err} }
	if s.Timeout != "" {
		d, err := time.ParseDuration(s.Timeout)
		if err != nil {
			return fail(fmt.Errorf("timeout: %w", err))
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}
	var logs io.Writer = io.Discard
	if opts.Logs != nil {
		logs = opts.Logs(s.ID)
	}
	if len(opts.Secrets) > 0 {
		masked := redact.New(logs, secrets.Values(opts.Secrets))
		logs = masked
		defer masked.Close()
	}
	if opts.OnStepStart != nil {
		opts.OnStepStart(s.ID)
	}
	start := time.Now()
	err := work(ctx, s, logs)
	out := StepResult{ID: s.ID, Duration: time.Since(start)}
	switch {
	case err == nil:
		out.Status = StatusSucceeded
	case ctx.Err() != nil && errors.Is(err, ctx.Err()):
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			out.Status, out.Err = StatusFailed, fmt.Errorf("step timed out after %s", s.Timeout)
		} else {
			out.Status, out.Err = StatusCanceled, ctx.Err()
		}
	default:
		out.Status, out.Err = StatusFailed, err
	}
	return out
}

// grantSecrets returns the secrets the step asked for, or an error that names what is wrong.
// Errors name secrets, never values.
func grantSecrets(s *pipeline.Step, opts Options) (map[string]string, error) {
	names := s.Permissions.Secrets
	if len(names) == 0 {
		return nil, nil
	}
	if opts.SecretsDenied != "" {
		return nil, fmt.Errorf("step requests secrets (%s) but %s", strings.Join(names, ", "), opts.SecretsDenied)
	}
	granted := make(map[string]string, len(names))
	for _, n := range names {
		v, ok := opts.Secrets[n]
		if !ok {
			return nil, fmt.Errorf("secret %q is not configured; set %s%s in the environment of the process that runs steps", n, secrets.Prefix, n)
		}
		granted[n] = v
	}
	return granted, nil
}

// capabilitiesFor is what a step's container keeps: the mode's baseline and what the step lists.
func capabilitiesFor(s *pipeline.Step, mode string) []string {
	var caps []string
	if mode != executor.CapsStrict {
		caps = append(caps, executor.RelaxedCapabilities...)
	}
	for _, c := range s.Permissions.Capabilities {
		if !slices.Contains(caps, c) {
			caps = append(caps, c)
		}
	}
	return caps
}

// extraCapabilities are the ones a step lists that its mode does not already give.
func extraCapabilities(s *pipeline.Step, mode string) []string {
	base := capabilitiesFor(&pipeline.Step{}, mode)
	var extra []string
	for _, c := range s.Permissions.Capabilities {
		if !slices.Contains(base, c) {
			extra = append(extra, c)
		}
	}
	return extra
}

// limitsFor applies a step's resources over the defaults. raised says the step got more than a default; held names the
// limits it asked to raise and could not.
func limitsFor(s *pipeline.Step, def executor.Limits, maximum bool) (out executor.Limits, raised bool, held []string) {
	out = def
	r := s.Resources
	if r == nil {
		return out, false, nil
	}
	mem := 0
	if r.Memory != "" {
		mem, _ = pipeline.ParseMemory(r.Memory) // validated with the pipeline; a bad value leaves the default
	}
	set := func(name string, want, def int, to *int) {
		switch {
		case want <= 0:
		case def > 0 && want > def && maximum:
			held = append(held, name)
		default:
			*to = want
			raised = raised || (def > 0 && want > def)
		}
	}
	set("memory", mem, def.MemoryMB, &out.MemoryMB)
	set("cpus", r.CPUs, def.CPUs, &out.CPUs)
	set("pids", r.PIDs, def.PIDs, &out.PIDs)
	return out, raised, held
}

func toStepRun(s *pipeline.Step, workspace, capMode string) (executor.StepRun, error) {
	run := executor.StepRun{
		ID: s.ID, Image: s.Image, Script: s.Run, Command: s.Command,
		Env: s.Env, WorkDir: s.WorkDir, Workspace: workspace, Inputs: s.Inputs,
		Network: s.Permissions.Network, Capabilities: capabilitiesFor(s, capMode),
	}
	if s.Agent != nil {
		run.Command = s.Agent.Argv()
	}
	if s.Timeout != "" {
		d, err := time.ParseDuration(s.Timeout)
		if err != nil {
			return run, fmt.Errorf("timeout: %w", err)
		}
		run.Timeout = d
	}
	return run, nil
}

// Err returns nil when every step succeeded, else an error wrapping ErrFailed that lists the
// steps that did not succeed.
func (r *Report) Err() error {
	var bad []string
	for _, s := range r.Steps {
		if !s.Status.ok() {
			bad = append(bad, fmt.Sprintf("%s (%s)", s.ID, s.Status))
		}
	}
	if len(bad) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrFailed, strings.Join(bad, ", "))
}

// ErrFailed is wrapped by Report.Err.
var ErrFailed = errors.New("pipeline did not succeed")
