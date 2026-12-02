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
		if base == "pi-tools.mjs" || base == "pi-auth.mjs" {
			packaged := pathpkg.Join("/opt/persona", base)
			if info, statErr := target.Stat(ctx, packaged); statErr == nil && !info.Dir {
				extensionPaths = append(extensionPaths, packaged)
				continue
			}
		}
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
	out := envMap(base)
	for key, value := range overlay {
		out[key] = value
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
