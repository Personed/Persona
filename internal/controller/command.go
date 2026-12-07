package controller

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Runner runs one host command (Kiri's Docker API client, sudo, or SSH) and returns
// its trimmed stdout.
type Runner func(ctx context.Context, args []string) (string, error)

// ErrCommand reports a failed control command. Output is not included because it
// can name host paths and keys.
var ErrCommand = errors.New("controller: computer control request did not complete; check Kiri, SSH host keys and permissions")

const commandTimeout = 30 * time.Second

// ExecRunner runs commands on this machine with a 30 s timeout and 1 MiB of output.
func ExecRunner(ctx context.Context, args []string) (string, error) {
	if len(args) == 0 {
		return "", ErrCommand
	}
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	args = containerEngineArguments(args)
	command := exec.CommandContext(ctx, program(args[0]), args[1:]...)
	var stdout limitedBuffer
	command.Stdout = &stdout
	if err := command.Run(); err != nil || stdout.overflow {
		return "", ErrCommand
	}
	return strings.TrimSpace(stdout.String()), nil
}

func containerEngineArguments(args []string) []string {
	if len(args) == 0 || args[0] != "docker" || os.Getenv("PERSONA_CONTAINER_ENGINE_CLIENT") == "docker" {
		return args
	}
	command := append([]string(nil), args...)
	command[0] = "kiri"
	return command
}

// UsesKiri reports whether this configuration reaches the Kiri Docker-compatible runtime.
func UsesKiri(config DockerConfig) bool {
	return usesKiri(config)
}

func usesKiri(config DockerConfig) bool {
	return config.SSH != nil ||
		os.Getenv("PERSONA_CONTAINER_ENGINE") == "kiri" ||
		os.Getenv("PERSONA_CONTAINER_ENGINE_CLIENT") != "docker"
}

// limitedBuffer only implements io.Writer, so io.Copy cannot bypass the limit
// through bytes.Buffer.ReadFrom.
type limitedBuffer struct {
	buf      bytes.Buffer
	overflow bool
}

const outputLimit = 1 << 20

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > outputLimit {
		b.overflow = true
		return 0, errors.New("output limit")
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) String() string { return b.buf.String() }

// program finds the Kiri CLI on Windows, where its directory may not be on PATH
// for services.
func program(name string) string {
	if runtime.GOOS != "windows" || name != "kiri" {
		return name
	}
	if path, err := exec.LookPath(name); err == nil {
		return path
	}
	dirs := make([]string, 0, 2)
	if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
		dirs = append(dirs, filepath.Join(localAppData, "Kiri", "bin"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, ".kiri", "bin"))
	}
	for _, dir := range dirs {
		if candidate := filepath.Join(dir, "kiri.exe"); fileExists(candidate) {
			return candidate
		}
	}
	return name
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// HostCommand uses Kiri on a remote host and wraps the command in SSH when needed.
func (c DockerConfig) HostCommand(args ...string) ([]string, error) {
	if c.SSH == nil {
		return args, nil
	}
	if len(args) > 0 && args[0] == "docker" {
		args[0] = "kiri"
	}
	ssh, err := sshArguments(*c.SSH)
	if err != nil {
		return nil, err
	}
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = quoteArgument(arg)
	}
	return append(append([]string{"ssh"}, ssh...), strings.Join(quoted, " ")), nil
}

func quoteArgument(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// sshArguments matches pi-env's sshArguments: no prompts, no forwarding, no shared
// connections, and strict host keys from the configured file under a fixed alias.
func sshArguments(target SSH) ([]string, error) {
	for name, value := range map[string]string{"host": target.Host, "host key alias": target.HostKeyAlias, "user": target.User} {
		if name == "user" && value == "" {
			continue
		}
		if value == "" || strings.HasPrefix(value, "-") || strings.ContainsFunc(value, invalidSSHRune) {
			return nil, fmt.Errorf("controller: invalid ssh %s", name)
		}
	}
	if target.Port < 0 || target.Port > 65535 {
		return nil, errors.New("controller: invalid ssh port")
	}
	knownHosts, err := configPath(target.KnownHostsFile)
	if err != nil {
		return nil, err
	}
	var args []string
	if target.ConfigFile != "" {
		args = append(args, "-F", target.ConfigFile)
	}
	args = append(args, "-T", "-a", "-x")
	for _, option := range []string{
		"BatchMode=yes", "ClearAllForwardings=yes", "ForwardAgent=no", "ForwardX11=no",
		"ControlMaster=no", "ControlPath=none", "RemoteCommand=none", "PermitLocalCommand=no",
		"SendEnv=-*", "ConnectTimeout=15", "ServerAliveInterval=15", "StrictHostKeyChecking=yes",
		"UserKnownHostsFile=" + knownHosts, "GlobalKnownHostsFile=none", "HashKnownHosts=no",
		"HostKeyAlias=" + target.HostKeyAlias,
	} {
		args = append(args, "-o", option)
	}
	if target.User != "" {
		args = append(args, "-l", target.User)
	}
	if target.Port != 0 {
		args = append(args, "-p", strconv.Itoa(target.Port))
	}
	if target.IdentityFile != "" {
		identity, err := configPath(target.IdentityFile)
		if err != nil {
			return nil, err
		}
		args = append(args, "-o", "IdentityFile="+identity, "-o", "IdentitiesOnly=yes")
	}
	return append(args, "--", target.Host), nil
}

func invalidSSHRune(r rune) bool { return r <= 0x20 || r == 0x7f }

// configPath quotes a path for an ssh option that expands % tokens.
func configPath(path string) (string, error) {
	if path == "" || strings.ContainsFunc(path, func(r rune) bool { return r == '"' || r < 0x20 || r == 0x7f }) {
		return "", errors.New("controller: invalid ssh path")
	}
	return `"` + strings.ReplaceAll(path, "%", "%%") + `"`, nil
}
