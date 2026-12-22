package pi

import (
	"bytes"
	"context"
	"fmt"
	"os"
	pathpkg "path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Personed/Persona/internal/computer"
	"github.com/Personed/Persona/internal/engine"
)

// prepareRemoteLaunch stages Pi's small launch inputs in the work computer.
// Pi's extension, prompt, tool manifest, and session directory must be remote
// paths; service-computer paths are not visible inside a Kiri container.
func prepareRemoteLaunch(ctx context.Context, target computer.Target, workDir string, options engine.SessionOptions, extensions []string) (extensionPaths []string, sessionDir, promptPath, toolsPath string, err error) {
	root := pathpkg.Join(remoteHome(ctx, target, workDir), ".persona", "pi", "bots", strconv.FormatInt(options.BotID, 10))
	sessionDir = pathpkg.Join(root, "sessions")
	if err := target.WriteFile(ctx, pathpkg.Join(sessionDir, ".keep"), bytes.NewReader(nil)); err != nil {
		return nil, "", "", "", fmt.Errorf("pi: prepare remote session directory: %w", err)
	}
	for index, local := range extensions {
		base := filepath.Base(local)
		data, readErr := os.ReadFile(local)
		if readErr != nil {
			return nil, "", "", "", readErr
		}
		name := fmt.Sprintf("%d-%s", index, base)
		remote := pathpkg.Join(root, "extensions", name)
		if err := target.WriteFile(ctx, remote, bytes.NewReader(data)); err != nil {
			return nil, "", "", "", fmt.Errorf("pi: copy extension to work computer: %w", err)
		}
		extensionPaths = append(extensionPaths, remote)
	}
	if len(extensionPaths) != 0 {
		if err := linkRemoteDependencies(ctx, target, root); err != nil {
			return nil, "", "", "", err
		}
	}
	if options.SystemPrompt != "" {
		instructions := pathpkg.Join(root, "instructions.md")
		if err := target.WriteFile(ctx, instructions, bytes.NewReader([]byte(options.SystemPrompt))); err != nil {
			return nil, "", "", "", fmt.Errorf("pi: copy instructions to work computer: %w", err)
		}
		promptPath = instructions
	}
	toolsPath = pathpkg.Join(root, "persona-tools.json")
	data, err := toolsData(options)
	if err != nil {
		return nil, "", "", "", err
	}
	if err := target.WriteFile(ctx, toolsPath, bytes.NewReader(data)); err != nil {
		return nil, "", "", "", fmt.Errorf("pi: copy tool manifest to work computer: %w", err)
	}
	return extensionPaths, sessionDir, promptPath, toolsPath, nil
}

func envMap(pairs []string) map[string]string {
	out := map[string]string{}
	for _, pair := range pairs {
		key, value, ok := strings.Cut(pair, "=")
		if ok {
			out[key] = value
		}
	}
	return out
}

func mergeEnvMap(base []string, overlay map[string]string) map[string]string {
	if base == nil {
		base = forwardedRemoteEnv()
	}
	out := envMap(base)
	for key, value := range overlay {
		out[key] = value
	}
	return out
}

// forwardedRemoteEnv copies only service variables the operator explicitly
// authorizes for isolated work computers. Model credentials often live in the
// service environment, but the remote computer is a separate trust boundary.
func forwardedRemoteEnv() []string {
	names := strings.Split(os.Getenv("PERSONA_PI_FORWARD_ENV"), ",")
	if len(names) == 0 {
		return nil
	}
	environment := envMap(os.Environ())
	out := []string{}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if value, ok := environment[name]; ok {
			out = append(out, name+"="+value)
		}
	}
	return out
}

func remoteHome(ctx context.Context, target computer.Target, fallback string) string {
	if info, err := target.Info(ctx); err == nil && info.Home != "" {
		return info.Home
	}
	return fallback
}

func remoteRuntimeHome(ctx context.Context, target computer.Target, fallback string) string {
	return pathpkg.Join(remoteHome(ctx, target, fallback), ".persona", "engines")
}

// linkRemoteDependencies lets a copied extension resolve the runtime packages
// already installed in the workspace image. The configured extension bytes are
// still authoritative; /opt/persona only supplies their dependencies.
func linkRemoteDependencies(ctx context.Context, target computer.Target, root string) error {
	if info, err := target.Stat(ctx, "/opt/persona/node_modules"); err != nil || !info.Dir {
		return nil
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	process, err := target.Start(probe, computer.Command{
		Path: "ln",
		Args: []string{"-sfn", "/opt/persona/node_modules", pathpkg.Join(root, "node_modules")},
		Dir:  root,
	})
	if err != nil {
		return fmt.Errorf("pi: link work-computer extension dependencies: %w", err)
	}
	code, err := process.Wait()
	if err == nil && code != 0 {
		err = fmt.Errorf("ln exited %d", code)
	}
	if err != nil {
		return fmt.Errorf("pi: link work-computer extension dependencies: %w", err)
	}
	return nil
}
