package pi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Personed/Persona/internal/computer"
	"github.com/Personed/Persona/internal/engine"
	"github.com/Personed/Persona/internal/worker"
)

func remoteWorkComputer(ctx context.Context, target computer.Target) bool {
	if target == nil {
		return false
	}
	info, err := target.Info(ctx)
	return err != nil || info.Kind != computer.Local
}

func (e *Engine) remoteLauncher(target computer.Target) (piLauncher, error) {
	launcher, ok := target.(piLauncher)
	if !ok {
		return nil, fmt.Errorf("pi: work computer does not support native process launch")
	}
	return launcher, nil
}

// InfoOnTarget inspects Pi on the Bot's work computer. Local process computers
// use the service-computer compatibility path; isolated computers answer from
// inside the work computer.
func (e *Engine) InfoOnTarget(ctx context.Context, target computer.Target, workDir string) (engine.Info, error) {
	if !remoteWorkComputer(ctx, target) {
		return e.Info(ctx)
	}
	launcher, err := e.remoteLauncher(target)
	if err != nil {
		return engine.Info{}, err
	}
	ctx, cancel := e.bound(ctx)
	defer cancel()
	var stdout, stderr bytes.Buffer
	process, err := launcher.Launch(ctx, worker.LaunchOptions{
		Program:     e.config.Command,
		Args:        []string{"--version"},
		Dir:         workDir,
		RuntimeHome: remoteRuntimeHome(ctx, target, workDir),
		Env:         mergeEnvMap(e.config.Env, nil),
		Stdout:      &stdout,
		Stderr:      &stderr,
	})
	if err != nil {
		return engine.Info{}, fmt.Errorf("pi: --version on work computer: %w", err)
	}
	code, err := process.Wait()
	if err == nil && code != 0 {
		err = fmt.Errorf("pi --version exited %d: %s", code, strings.TrimSpace(stderr.String()))
	}
	if err != nil {
		return engine.Info{}, fmt.Errorf("pi: --version on work computer: %w", err)
	}
	return engine.Info{
		ID:           "pi",
		Name:         "Pi",
		Version:      strings.TrimSpace(stdout.String()),
		Capabilities: map[string]bool{"approvals": true, "models": true, "recovery": true},
	}, nil
}

// CatalogOnTarget reads Pi's model catalog inside the Bot's work computer, so
// account credentials and provider availability match the conversation engine.
func (e *Engine) CatalogOnTarget(ctx context.Context, target computer.Target, workDir string) ([]CatalogModel, error) {
	if !remoteWorkComputer(ctx, target) {
		return e.Catalog(ctx)
	}
	launcher, err := e.remoteLauncher(target)
	if err != nil {
		return nil, err
	}
	ctx, cancel := e.bound(ctx)
	defer cancel()
	p, err := startRemote(ctx, launcher, worker.LaunchOptions{
		Program:     e.config.Command,
		Args:        append([]string{"--mode", "rpc", "--no-session"}, e.config.Args...),
		Dir:         workDir,
		RuntimeHome: remoteRuntimeHome(ctx, target, workDir),
		Env:         mergeEnvMap(e.config.Env, nil),
	})
	if err != nil {
		return nil, fmt.Errorf("pi: start catalog probe on work computer: %w", err)
	}
	defer func() { _ = p.Stop(e.config.StopGrace) }()
	client := NewClient(p.Stdout(), p.Stdin())
	go func() {
		for range client.Events() {
		}
	}()
	var result struct {
		Models []CatalogModel `json:"models"`
	}
	data, err := client.Request(ctx, "get_available_models", nil)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	return result.Models, nil
}
