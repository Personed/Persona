// Package evidence orchestrates the Rust execution evidence recorder.
package evidence

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrUnavailable reports that no Rust recorder binary is installed. Evidence is
// optional while deployments migrate; set PERSONA_EVIDENCE_REQUIRED=1 to fail closed.
var ErrUnavailable = errors.New("evidence recorder binary is not installed")

// RuntimeInfo identifies the environment that executed or supported one task.
type RuntimeInfo struct {
	Kind         string          `json:"kind"`
	ContainerID  string          `json:"containerId,omitempty"`
	ImageDigest  string          `json:"imageDigest,omitempty"`
	Workspace    string          `json:"workspace,omitempty"`
	GitCommit    string          `json:"gitCommit,omitempty"`
	GitBranch    string          `json:"gitBranch,omitempty"`
	GitDirty     *bool           `json:"gitDirty,omitempty"`
	Network      string          `json:"network,omitempty"`
	OS           string          `json:"os,omitempty"`
	Arch         string          `json:"arch,omitempty"`
	Limits       map[string]any  `json:"limits,omitempty"`
	Capabilities map[string]bool `json:"capabilities,omitempty"`
	WorkComputer *RuntimeInfo    `json:"workComputer,omitempty"`
}

// ExecutionMeta binds one recording to its Bot, task, execution and runtime.
type ExecutionMeta struct {
	ExecutionID string      `json:"executionId"`
	TaskID      int64       `json:"taskId"`
	BotID       int64       `json:"botId"`
	Runtime     RuntimeInfo `json:"runtime"`
	Limitations []string    `json:"limitations,omitempty"`
}

// ArtifactMeta describes one binary evidence artifact.
type ArtifactMeta struct {
	Kind     string          `json:"kind"`
	Name     string          `json:"name"`
	MimeType string          `json:"mimeType,omitempty"`
	CallID   string          `json:"callId,omitempty"`
	Source   json.RawMessage `json:"source,omitempty"`
}

// Service starts and tracks evidence recorders for active tasks.
type Service struct {
	Root     string
	Program  string
	Required bool

	mu     sync.Mutex
	active map[string]*Recording
}

// NewService creates an evidence service rooted at root. program overrides recorder discovery.
func NewService(root, program string) *Service {
	return &Service{Root: root, Program: program, Required: os.Getenv("PERSONA_EVIDENCE_REQUIRED") == "1", active: map[string]*Recording{}}
}

// DiscoverProgram finds the persona-evidence binary beside the service, on PATH, or in a development build tree.
func DiscoverProgram() string {
	if configured := os.Getenv("PERSONA_EVIDENCE_BIN"); configured != "" {
		return configured
	}
	name := "persona-evidence"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if executable, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(executable), name)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate
		}
	}
	if path, err := exec.LookPath(name); err == nil {
		return path
	}
	if wd, err := os.Getwd(); err == nil {
		for dir := wd; ; dir = filepath.Dir(dir) {
			for _, profile := range []string{"debug", "release"} {
				candidate := filepath.Join(dir, "crates", "persona-evidence", "target", profile, name)
				if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
					return candidate
				}
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
		}
	}
	return ""
}

func key(botID, taskID int64) string {
	return strconv.FormatInt(botID, 10) + ":" + strconv.FormatInt(taskID, 10)
}

func newExecutionID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(b[:])
}

// Start launches one short-lived recorder. It returns nil when the binary is absent
// and evidence is not required; an installed but failing recorder is an error.
func (s *Service) Start(ctx context.Context, meta ExecutionMeta) (*Recording, error) {
	program := s.Program
	if program == "" {
		program = DiscoverProgram()
	}
	if program == "" {
		if s.Required {
			return nil, ErrUnavailable
		}
		return nil, nil
	}
	if meta.ExecutionID == "" {
		meta.ExecutionID = newExecutionID()
	}
	if meta.Runtime.OS == "" {
		meta.Runtime.OS = runtime.GOOS
	}
	if meta.Runtime.Arch == "" {
		meta.Runtime.Arch = runtime.GOARCH
	}
	dir := filepath.Join(s.Root, "bots", strconv.FormatInt(meta.BotID, 10), "tasks", strconv.FormatInt(meta.TaskID, 10), meta.ExecutionID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	cmd := exec.Command(program, "record", "--dir", dir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	r := &Recording{service: s, cmd: cmd, stdin: stdin, reader: bufio.NewReader(stdout), dir: dir, meta: meta}
	frame := map[string]any{"v": 1, "type": "start", "execution": meta, "bytes": 0}
	if err := r.write(frame, nil); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}
	ready := make(chan error, 1)
	go func() {
		line, err := r.reader.ReadString('\n')
		if err == nil && !strings.Contains(line, `"type":"ready"`) {
			err = fmt.Errorf("evidence recorder did not become ready: %s", strings.TrimSpace(line))
		}
		ready <- err
	}()
	select {
	case err := <-ready:
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return nil, err
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, errors.New("evidence recorder startup timed out")
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, ctx.Err()
	}
	s.mu.Lock()
	s.active[key(meta.BotID, meta.TaskID)] = r
	s.mu.Unlock()
	return r, nil
}

// Active returns the task's running recorder, if one exists.
func (s *Service) Active(botID, taskID int64) *Recording {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active[key(botID, taskID)]
}

func (s *Service) forget(r *Recording) {
	s.mu.Lock()
	if s.active[key(r.meta.BotID, r.meta.TaskID)] == r {
		delete(s.active, key(r.meta.BotID, r.meta.TaskID))
	}
	s.mu.Unlock()
}

// Recording is one live evidence recorder process.
type Recording struct {
	service *Service
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	reader  *bufio.Reader
	dir     string
	meta    ExecutionMeta

	writeMu sync.Mutex
	mu      sync.Mutex
	finish  bool
}

func (r *Recording) write(frame any, payload []byte) error {
	head, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	if _, err := r.stdin.Write(append(head, '\n')); err != nil {
		return err
	}
	if len(payload) > 0 {
		_, err = r.stdin.Write(payload)
	}
	return err
}

func timeUnixMs() int64 { return time.Now().UnixMilli() }

const maxInlineEventBytes = 768 * 1024

// Event appends one ordered JSON event, storing oversized event data as a trace artifact first.
func (r *Recording) Event(kind string, data any) error {
	if r == nil {
		return nil
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if len(raw) > maxInlineEventBytes {
		hash := sha256Hex(raw)
		if err := r.Artifact(ArtifactMeta{Kind: "trace", Name: safeName(kind) + "-event.json", MimeType: "application/json"}, raw); err != nil {
			return err
		}
		raw, err = json.Marshal(map[string]any{"evidenceArtifact": hash, "bytes": len(raw)})
		if err != nil {
			return err
		}
	}
	var value json.RawMessage = raw
	return r.write(map[string]any{"v": 1, "type": "event", "eventType": kind, "timeUnixMs": timeUnixMs(), "data": value, "bytes": 0}, nil)
}

// Stream appends stdout or stderr bytes to the recording.
func (r *Recording) Stream(stream string, data []byte) error {
	if r == nil || len(data) == 0 {
		return nil
	}
	return r.write(map[string]any{"v": 1, "type": "stream", "stream": stream, "timeUnixMs": timeUnixMs(), "bytes": len(data)}, data)
}

// Artifact streams one binary artifact into content-addressed evidence storage.
func (r *Recording) Artifact(meta ArtifactMeta, data []byte) error {
	if r == nil || len(data) == 0 {
		return nil
	}
	return r.write(map[string]any{"v": 1, "type": "artifact", "artifact": meta, "timeUnixMs": timeUnixMs(), "bytes": len(data)}, data)
}

// Finish finalizes the recording and waits for the Rust manifest write.
func (r *Recording) Finish(status string, exitCode *int, failure string) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.finish {
		r.mu.Unlock()
		return nil
	}
	r.finish = true
	r.mu.Unlock()
	defer r.service.forget(r)
	frame := map[string]any{"v": 1, "type": "finish", "status": status, "timeUnixMs": timeUnixMs(), "bytes": 0}
	if exitCode != nil {
		frame["exitCode"] = *exitCode
	}
	if failure != "" {
		frame["error"] = failure
	}
	writeErr := r.write(frame, nil)
	_ = r.stdin.Close()
	if writeErr != nil {
		_ = r.cmd.Process.Kill()
		_ = r.cmd.Wait()
		return writeErr
	}
	done := make(chan error, 1)
	go func() {
		_, readErr := r.reader.ReadString('\n')
		done <- errors.Join(readErr, r.cmd.Wait())
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		_ = r.cmd.Process.Kill()
		_ = r.cmd.Wait()
		return errors.New("evidence recorder finalization timed out")
	}
}

// StreamWriter adapts a recorder stream to io.Writer for process diagnostics.
type StreamWriter struct {
	Recording *Recording
	Stream    string
}

func (w StreamWriter) Write(data []byte) (int, error) {
	if err := w.Recording.Stream(w.Stream, data); err != nil {
		return 0, err
	}
	return len(data), nil
}

// Dir returns the execution evidence directory.
func (r *Recording) Dir() string {
	if r == nil {
		return ""
	}
	return r.dir
}
