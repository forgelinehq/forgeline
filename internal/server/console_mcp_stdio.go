package server

import (
	"context"
	"os"
	"os/exec"

	"github.com/forgelinehq/forgeline/internal/mcp"
	"github.com/forgelinehq/forgeline/internal/plugin"
)

// Stdio MCP servers (design note 060): a command run as written, kept running between calls.

// stdioRunner is what the server needs from the pool of running stdio servers; tests replace it.
type stdioRunner interface {
	Tools(ctx context.Context, s plugin.StdioSpec) ([]mcp.Tool, error)
	Call(ctx context.Context, s plugin.StdioSpec, tool string, args map[string]any) (string, error)
	Stop(id string)
	Remove(ctx context.Context, id string)
	Close()
}

type stdioSession struct {
	pool stdioRunner
	spec plugin.StdioSpec
}

func (l stdioSession) Tools(ctx context.Context) ([]mcp.Tool, error) {
	return l.pool.Tools(ctx, l.spec)
}
func (l stdioSession) Call(ctx context.Context, name string, args map[string]any) (string, error) {
	return l.pool.Call(ctx, l.spec, name, args)
}
func (l stdioSession) Protocol() string { return "stdio" }

// stdioPool is the one pool for the server's life.
func (s *Server) stdioPool() stdioRunner {
	if s.stdio != nil {
		return s.stdio
	}
	s.stdioOnce.Do(func() {
		s.realStdio = &plugin.Pool{R: s.pluginRunner().(*plugin.Runner)}
	})
	return s.realStdio
}

// stopStdio ends a stdio server's process (and, when it is deleted, its cache volume).
func (s *Server) stopStdio(ctx context.Context, id string, remove bool) {
	if s.stdio == nil && s.realStdio == nil {
		return
	}
	if remove {
		s.stdioPool().Remove(ctx, id)
		return
	}
	s.stdioPool().Stop(id)
}

// hostRunnerAllowed is the person's switch for running MCP servers directly on this machine. It is off unless the
// server is started with it on, so no one with only the console can turn it on.
func hostRunnerAllowed() bool { return os.Getenv("FORGELINE_MCP_HOST_RUNNER") == "1" }

// hostSandbox is bubblewrap's path, when it is installed.
func hostSandbox() string {
	p, err := exec.LookPath("bwrap")
	if err != nil {
		return ""
	}
	return p
}

// stdioSpecFor builds the spec for a stored server.
func stdioSpecFor(srv MCPServer, env map[string]string, dir, bwrap string) (plugin.StdioSpec, error) {
	args, err := plugin.ParseCommand(srv.Command)
	if err != nil {
		return plugin.StdioSpec{}, err
	}
	run := srv.Runner
	if run == "" {
		run = plugin.RunContainer
	}
	return plugin.StdioSpec{ID: srv.ID, Runner: run, Args: args, Env: env, Network: srv.Network, Hosts: srv.Hosts,
		AllowScripts: srv.AllowScripts, Dir: dir, Bwrap: bwrap}, nil
}
