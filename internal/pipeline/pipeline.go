// Package pipeline defines the Forgeline pipeline model: the typed description of
// what to run, in what order, and in which containers.
//
// The Go types in this file are the source of truth. The JSON Schema in
// schema/pipeline.v1alpha1.schema.json is generated from them (see schema.go), and the
// YAML form compiles to the same types.
package pipeline

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// VersionV1Alpha1 is the only spec version so far. It is alpha: fields can change.
const VersionV1Alpha1 = "v1alpha1"

// Pipeline is a named set of steps. Order comes from each step's Needs, which together
// form a directed acyclic graph. There are no fixed stages.
type Pipeline struct {
	Version string `json:"version" doc:"Spec version. Must be v1alpha1." enum:"v1alpha1"`
	Name    string `json:"name" doc:"Pipeline name: lowercase letters, digits and hyphens." pattern:"^[a-z][a-z0-9-]{0,62}$"`
	Steps   []Step `json:"steps" doc:"The steps to run. At least one is required." minItems:"1"`
}

// Step is one unit of work that runs in a container.
//
// Exactly one of Run, Command or Agent must be set.
type Step struct {
	ID       string            `json:"id" doc:"Unique step identifier: lowercase letters, digits and hyphens." pattern:"^[a-z][a-z0-9-]{0,62}$"`
	Image    string            `json:"image" doc:"Container image the step runs in." minLength:"1"`
	Run      string            `json:"run,omitempty" doc:"Shell script to run. Set this or command, not both." minLength:"1"`
	Command  []string          `json:"command,omitempty" doc:"Command and arguments, run without a shell. Set this or run, not both." minItems:"1"`
	Agent    *Agent            `json:"agent,omitempty" doc:"Run a coding agent with a prompt instead of a script. The image must contain the agent's command line. Set this or run or command."`
	Workflow *Workflow         `json:"workflow,omitempty" doc:"Start a GitHub Actions workflow and wait for it, instead of running a container. Only the Forgeline server can do this (it holds the GitHub credentials); the step has no image, script, environment or permissions. Set this or run or command or agent."`
	Build    *Build            `json:"build,omitempty" doc:"Build a container image from the workspace with BuildKit, and optionally push it, instead of running a container (design note 043). The step has no image, script, environment or permissions. Set this or run or command or agent or workflow."`
	Eval     *Eval             `json:"eval,omitempty" doc:"Run an agent's eval suite and fail unless every case passes, instead of running a container (design note 050). Only the Forgeline server can do this (it holds the agents and the model); the step has no image, script, environment or permissions. Set this or run or command or agent or workflow or build."`
	Needs    []string          `json:"needs,omitempty" doc:"IDs of steps that must succeed before this one starts." itemPattern:"^[a-z][a-z0-9-]{0,62}$"`
	Env      map[string]string `json:"env,omitempty" doc:"Environment variables for the step. Names must be valid identifiers."`
	WorkDir  string            `json:"workdir,omitempty" doc:"Absolute working directory inside the container." pattern:"^/"`
	Timeout  string            `json:"timeout,omitempty" doc:"Maximum run time as a duration such as 30s or 10m. Must be positive."`
	// Permissions limits what the step may do. Network and secrets are enforced so far; the rest of
	// the reserved set (untrusted input) is described in docs/design/005-threat-model.md.
	Permissions Permissions `json:"permissions,omitempty" doc:"What the step is allowed to do. See docs/design/005-threat-model.md."`
	Resources   *Resources  `json:"resources,omitempty" doc:"Memory, CPU and process limits for the step's container, in place of the server's defaults. A pull-request run cannot raise a limit above the default."`
	Inputs      []string    `json:"inputs,omitempty" doc:"Workspace-relative file globs that make up the step's cache key. A step without inputs is never cached."`
}

// Permissions is what a step is allowed to do beyond running in its container.
type Permissions struct {
	Network string `json:"network,omitempty" doc:"Outbound network access: none cuts the step off from every network, egress allows it. Empty means egress for now." enum:"none,egress"`
	// Secrets names the secrets the step receives, as environment variables of the same name.
	// Values come from the server's configuration, never from the pipeline file.
	Secrets []string `json:"secrets,omitempty" doc:"Names of the secrets this step receives as environment variables. Values come from the server or the local environment (FORGELINE_SECRET_<NAME>), never from the pipeline file. A step gets only what it lists." itemPattern:"^[A-Za-z_][A-Za-z0-9_]*$"`
	// Capabilities are Linux capabilities the step gets back. Every step starts with all of them dropped.
	Capabilities []string `json:"capabilities,omitempty" doc:"Linux capabilities this step needs, such as CHOWN or NET_RAW. Every step runs with all capabilities dropped, plus the server's baseline (the setting under Settings, Security). List one here only when a step fails with 'Operation not permitted'. Docker's default set only; each grant is in the audit log." itemPattern:"^[A-Z_]+$"`
}

// Resources are the limits of a step's container. An unset field takes the default of whoever runs the pipeline.
type Resources struct {
	Memory string `json:"memory,omitempty" doc:"Most memory the step may use, such as 512m or 8g. A step that passes it is killed (exit code 137)." pattern:"^[1-9][0-9]{0,6}[mg]$"`
	CPUs   int    `json:"cpus,omitempty" doc:"Most CPUs the step may use. No more than the machine has." minimum:"1" maximum:"1024"`
	PIDs   int    `json:"pids,omitempty" doc:"Most processes and threads the step may have at once." minimum:"16" maximum:"4194304"`
}

var memoryRE = regexp.MustCompile(`^([1-9][0-9]{0,6})([mg])$`)

// MinMemoryMB is the smallest memory limit Docker accepts.
const MinMemoryMB = 6

// ParseMemory turns a size such as 512m or 8g into mebibytes.
func ParseMemory(s string) (int, error) {
	m := memoryRE.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("must be a whole number of megabytes or gigabytes such as 512m or 8g, got %q", s)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, err
	}
	if m[2] == "g" {
		n *= 1024
	}
	if n < MinMemoryMB {
		return 0, fmt.Errorf("must be at least %dm, got %q", MinMemoryMB, s)
	}
	return n, nil
}

// GrantableCapabilities are the capabilities a step may ask for: Docker's default set. Nothing else (SYS_ADMIN, NET_ADMIN
// and the rest) can be granted from a pipeline file.
var GrantableCapabilities = []string{"AUDIT_WRITE", "CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "KILL", "MKNOD", "NET_BIND_SERVICE", "NET_RAW", "SETFCAP", "SETGID", "SETPCAP", "SETUID", "SYS_CHROOT"}

// Network values.
const (
	NetworkNone   = "none"
	NetworkEgress = "egress"
)

// Build builds a container image from a directory of the workspace (design note 043). The Forgeline server, or
// forgeline run on a laptop, runs BuildKit through the host's Docker; the Dockerfile's RUN lines get no secrets, no
// host mounts and no entitlements. Pushing is allowed only by a push rule on the server, for runs GitHub started for a
// push to an allowed branch; a laptop never pushes.
type Build struct {
	Context    string            `json:"context,omitempty" doc:"Directory to build, relative to the workspace. Empty means the workspace itself."`
	Dockerfile string            `json:"dockerfile,omitempty" doc:"Dockerfile path relative to the context. Empty means Dockerfile."`
	Platform   string            `json:"platform,omitempty" doc:"Target platform such as linux/amd64 or linux/arm64. Empty means the builder's own." pattern:"^linux/(amd64|arm64|arm/v7)$"`
	Args       map[string]string `json:"args,omitempty" doc:"Build arguments (--build-arg), at most 25, each value at most 1000 bytes. Never put secrets here: they end up in the image's history."`
	Network    string            `json:"network,omitempty" doc:"Network for the Dockerfile's RUN lines: egress (the default) or none." enum:"none,egress"`
	Push       string            `json:"push,omitempty" doc:"Repository to push to, such as 123456789012.dkr.ecr.ap-south-1.amazonaws.com/web. The server pushes only when a push rule allows this repository for the run's source repository and branch."`
	Tags       []string          `json:"tags,omitempty" doc:"Tags to push. Empty means the first 12 characters of the commit. At most 5." maxItems:"5" itemPattern:"^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$"`
}

// Eval runs a suite of cases for one agent (design note 050) as a step, so a change to an agent can be tested in the
// same pipeline that ships it. The suite lives in the console (Agents › Evals). The run is as safe as one started
// there: nothing it does changes anything. Runs started by GitHub cannot use it, because it spends model tokens.
type Eval struct {
	Suite   string `json:"suite" doc:"The suite's id, as shown in Agents › Evals, such as triage-regression." pattern:"^[a-z0-9]+(-[a-z0-9]+)*$"`
	Version int    `json:"version,omitempty" doc:"The agent version to test. Empty means its current version." minimum:"1"`
	Model   string `json:"model,omitempty" doc:"Test on this model instead of the version's own, as provider/model, to compare models on the same cases."`
}

// Workflow describes a GitHub Actions workflow started by a step (design note 011, slice 2). The
// Forgeline server starts it with its own GitHub credentials, which never enter a container, and
// only for repositories and branches on its GitHub allow list. Runs started by GitHub cannot use it.
type Workflow struct {
	Repo     string            `json:"repo" doc:"Repository as owner/name. It must be on the server's GitHub allow list." pattern:"^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$"`
	Workflow string            `json:"workflow" doc:"The workflow's file name such as ci.yml, or its number. The file needs on: workflow_dispatch."`
	Ref      string            `json:"ref" doc:"Branch to run it on. It must be a branch the allow list permits for the repository."`
	Inputs   map[string]string `json:"inputs,omitempty" doc:"Workflow inputs, at most 25, each value at most 1000 bytes."`
	Detach   bool              `json:"detach,omitempty" doc:"Do not wait: the step succeeds as soon as GitHub accepts the request. By default the step waits and fails if the workflow does not succeed."`
}

// Agent describes a coding agent run as a step. The agent's own command line runs inside the
// step's container; Forgeline never reads or refreshes the vendor's login. The step must list the
// credential in permissions.secrets (see AgentCredentials).
type Agent struct {
	Provider string `json:"provider" doc:"Which agent to run. Only claude-code so far." enum:"claude-code"`
	Prompt   string `json:"prompt" doc:"What to ask the agent. It is passed as a single argument, never through a shell." minLength:"1"`
	Model    string `json:"model,omitempty" doc:"Model name to pass to the agent. Empty uses the agent's default."`
	MaxTurns int    `json:"maxTurns,omitempty" doc:"Most turns the agent may take. Empty means 10." minimum:"1" maximum:"100"`
	// Tools is deliberately read-only by default: editing files or running commands must be asked for.
	Tools []string `json:"tools,omitempty" doc:"Tools the agent may use, for example Read, Grep, Edit, Bash(go test:*). Empty means read-only: Read, Grep, Glob. A tool not listed is refused, because the agent cannot ask for approval in a pipeline."`
}

// Agent providers.
const ProviderClaudeCode = "claude-code"

// Defaults for agent steps.
const (
	defaultAgentMaxTurns = 10
)

// DefaultAgentTools is what an agent may use when the pipeline lists none.
var DefaultAgentTools = []string{"Read", "Grep", "Glob"}

// AgentCredentials lists the secret names that can authenticate each provider. A step must request
// at least one of them.
var AgentCredentials = map[string][]string{
	ProviderClaudeCode: {"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"},
}

// Argv is the command line that runs the agent. The prompt is one argument after "--", so a prompt
// that starts with "-" or holds shell characters cannot change the command.
func (a *Agent) Argv() []string {
	turns := a.MaxTurns
	if turns == 0 {
		turns = defaultAgentMaxTurns
	}
	tools := a.Tools
	if len(tools) == 0 {
		tools = DefaultAgentTools
	}
	argv := []string{"claude", "-p", "--output-format", "text",
		"--max-turns", strconv.Itoa(turns),
		"--allowedTools=" + strings.Join(tools, ",")}
	if a.Model != "" {
		argv = append(argv, "--model", a.Model)
	}
	return append(argv, "--", a.Prompt)
}
