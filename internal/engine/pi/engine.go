package pi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Personed/Persona/internal/computer"
	"github.com/Personed/Persona/internal/engine"
	"github.com/Personed/Persona/internal/localmodels"
	"github.com/Personed/Persona/internal/worker"
)

// RequestTimeout bounds one setup or control command, like the TypeScript handshake.
const RequestTimeout = 30 * time.Second

// ErrBusy reports a Start for a Bot whose Pi already serves another open session.
var ErrBusy = errors.New("pi: bot already has an open session")

// Config describes how Persona runs Pi on the work computer.
type Config struct {
	// Command is the pi program; empty means "pi" from PATH.
	Command string
	// Args are extra flags for every Pi process, such as --extension.
	Args []string
	// Extensions are Pi extension paths, such as pi-tools.mjs, that a session
	// must load. At least one is required: the packaged extension supplies the
	// shared approval callback and product tools.
	Extensions []string
	// SessionDir holds Pi's native session files.
	SessionDir string
	// StateDir holds per-Bot launch files such as the appended system prompt.
	StateDir string
	// Env is the base environment; nil means the current process environment.
	Env []string
	// IdleTimeout closes a Bot's Pi after its last session closes. Zero means
	// IdleTimeout; negative closes it as soon as the last session closes.
	IdleTimeout time.Duration
	// RequestTimeout bounds control commands. Zero means RequestTimeout.
	RequestTimeout time.Duration
	// StopGrace is the wait between shutdown steps. Zero means StopGrace.
	StopGrace time.Duration
	// LocalModels syncs detected local model servers (Ollama, llama.cpp,
	// LM Studio) into AgentDir/models.json before each Pi process starts, so
	// the spawned Pi offers them as providers.
	LocalModels bool
	// AgentDir is Pi's agent directory holding models.json. Empty means
	// $PI_CODING_AGENT_DIR from Env, else ~/.pi/agent.
	AgentDir string
	// localScan replaces local server discovery; nil means the default
	// probes. Tests set it.
	localScan func(context.Context) []localmodels.Server
}

// Engine implements engine.Engine with one Pi process per active Bot.
type Engine struct {
	config Config
	pool   *Pool[*conn]

	loginsMu sync.Mutex
	logins   map[*Login]struct{}
}

var _ engine.Engine = (*Engine)(nil)

type launchKey struct{}

type launch struct {
	options engine.SessionOptions
	key     string
}

// New returns an Engine. Call Close to stop every Pi process.
func New(config Config) *Engine {
	if config.Command == "" {
		config.Command = "pi"
	}
	if config.IdleTimeout == 0 {
		config.IdleTimeout = IdleTimeout
	}
	if config.RequestTimeout == 0 {
		config.RequestTimeout = RequestTimeout
	}
	if config.StopGrace == 0 {
		config.StopGrace = StopGrace
	}
	e := &Engine{config: config}
	e.pool = NewPool(config.IdleTimeout, e.open)
	return e
}

// Live returns how many Bots currently have a Pi process.
func (e *Engine) Live() int { return e.pool.Live() }

// Close stops every Pi process, including pending logins, and waits for them to exit.
func (e *Engine) Close() {
	e.loginsMu.Lock()
	logins := make([]*Login, 0, len(e.logins))
	for l := range e.logins {
		logins = append(logins, l)
	}
	e.loginsMu.Unlock()
	for _, l := range logins {
		l.Cancel()
	}
	e.pool.Close()
}

// Info reports the installed Pi version.
func (e *Engine) Info(ctx context.Context) (engine.Info, error) {
	ctx, cancel := context.WithTimeout(ctx, e.config.RequestTimeout)
	defer cancel()
	path, args := piInvocation(e.config.Command, []string{"--version"})
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = e.config.Env
	out, err := cmd.Output()
	if err != nil {
		return engine.Info{}, fmt.Errorf("pi: --version: %w", err)
	}
	return engine.Info{
		ID:           "pi",
		Name:         "Pi",
		Version:      strings.TrimSpace(string(out)),
		Capabilities: map[string]bool{"approvals": true, "models": true, "recovery": true},
	}, nil
}

// Models lists the models Pi can use with its current credentials. It runs a
// short-lived Pi without a session, so no process remains afterwards.
func (e *Engine) Models(ctx context.Context) ([]engine.Model, error) {
	catalog, err := e.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	models := make([]engine.Model, len(catalog))
	for i, m := range catalog {
		models[i] = engine.Model{Provider: m.Provider, ModelID: m.ID}
	}
	return models, nil
}

// CatalogModel is one entry of Pi's get_available_models.
type CatalogModel struct {
	Provider       string   `json:"provider"`
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Input          []string `json:"input"`
	Reasoning      bool     `json:"reasoning"`
	ContextWindow  int64    `json:"contextWindow"`
	ThinkingLevels []string `json:"thinkingLevels,omitempty"`
	// ThinkingLevelMap is pi-ai's per-level mapping; a null value marks a
	// level the model does not support.
	ThinkingLevelMap map[string]*string `json:"thinkingLevelMap,omitempty"`
}

// Catalog returns Pi's full model definitions from get_available_models.
func (e *Engine) Catalog(ctx context.Context) ([]CatalogModel, error) {
	var result struct {
		Models []CatalogModel `json:"models"`
	}
	err := e.transient(ctx, nil, func(ctx context.Context, c *Client) error {
		data, err := c.Request(ctx, "get_available_models", nil)
		if err != nil {
			return err
		}
		return json.Unmarshal(data, &result)
	})
	return result.Models, err
}

// syncLocalModels merges detected local providers into Pi's models.json before
// a process starts. No servers means no write, so a disabled scanner costs
// nothing.
func (e *Engine) syncLocalModels(ctx context.Context) error {
	if !e.config.LocalModels {
		return nil
	}
	scan := e.config.localScan
	if scan == nil {
		scan = func(ctx context.Context) []localmodels.Server {
			return localmodels.Discover(ctx, localmodels.DefaultEndpoints())
		}
	}
	servers := scan(ctx)
	if len(servers) == 0 {
		return nil
	}
	_, err := localmodels.SyncProviders(filepath.Join(e.agentDir(), "models.json"), servers)
	return err
}

// agentDir mirrors Pi: $PI_CODING_AGENT_DIR (Env wins over the process
// environment) or ~/.pi/agent.
func (e *Engine) agentDir() string {
	if e.config.AgentDir != "" {
		return e.config.AgentDir
	}
	for _, kv := range e.config.Env {
		if dir, ok := strings.CutPrefix(kv, "PI_CODING_AGENT_DIR="); ok && dir != "" {
			return dir
		}
	}
	if dir := os.Getenv("PI_CODING_AGENT_DIR"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".pi", "agent")
	}
	return filepath.Join(home, ".pi", "agent")
}

// extensions returns the Pi flags that load the packaged approval/tool
// extension between native tool search and native MCP, with discovery off, as
// worker.mjs does. Sessions fail closed: none are launched without one
// readable file.
func (e *Engine) extensionPaths() ([]string, error) {
	if len(e.config.Extensions) == 0 {
		return nil, errors.New("pi: approval/tool extension is not configured")
	}
	for _, path := range e.config.Extensions {
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("pi: approval/tool extension %q is not readable: %w", path, err)
		}
		if info.IsDir() {
			return nil, fmt.Errorf("pi: approval/tool extension %q is a directory", path)
		}
	}
	return e.config.Extensions, nil
}

func extensionArgs(paths []string) []string {
	args := make([]string, 0, 2*len(paths)+5)
	args = append(args, "--no-extensions", "--extension", "builtin:tool-search")
	for _, path := range paths {
		args = append(args, "--extension", path)
	}
	return append(args, "--extension", "builtin:mcp")
}

// transient runs one Pi without a session for a short exchange and stops it.
func (e *Engine) transient(ctx context.Context, env []string, run func(context.Context, *Client) error) error {
	ctx, cancel := e.bound(ctx)
	defer cancel()
	if err := e.syncLocalModels(ctx); err != nil {
		return err
	}
	p, err := Start(Command{
		Path: e.config.Command,
		Args: append([]string{"--mode", "rpc", "--no-session"}, e.config.Args...),
		Env:  mergeEnv(e.config.Env, env),
	})
	if err != nil {
		return fmt.Errorf("pi: start: %w", err)
	}
	defer func() { _ = p.Stop(e.config.StopGrace) }()
	client := NewClient(p.Stdout(), p.Stdin())
	go func() {
		for range client.Events() {
		}
	}()
	return run(ctx, client)
}

// bound limits a control command to RequestTimeout, or the caller's earlier deadline.
func (e *Engine) bound(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, e.config.RequestTimeout)
}

// Start opens or resumes a native session. The Bot's Pi process is reused when
// its launch settings match; otherwise it is replaced.
func (e *Engine) Start(ctx context.Context, options engine.SessionOptions) (engine.Session, error) {
	l := &launch{options: options, key: launchKeyOf(options)}
	ctx = context.WithValue(ctx, launchKey{}, l)
	for attempt := 0; ; attempt++ {
		c, release, err := e.pool.Acquire(ctx, options.BotID)
		if err != nil {
			return nil, err
		}
		if c.launch != l.key && attempt == 0 {
			// retire fails when another session owns the process, and blocks
			// later claims, so a replacement never stops a live session.
			retired := c.retire()
			release()
			if !retired {
				return nil, ErrBusy
			}
			e.pool.stopIf(options.BotID, c)
			continue
		}
		s := &session{engine: e, conn: c, botID: options.BotID, release: release, events: make(chan engine.Event), closed: make(chan struct{})}
		if !c.claim(s) {
			release()
			if !c.isRetired() {
				return nil, ErrBusy
			}
			// A stopping session retired this process; wait for it, then start anew.
			e.pool.stopIf(options.BotID, c)
			continue
		}
		if err := s.setup(ctx, options); err != nil {
			s.fail()
			return nil, err
		}
		return s, nil
	}
}

func (e *Engine) open(ctx context.Context, botID int64) (*conn, error) {
	l, ok := ctx.Value(launchKey{}).(*launch)
	if !ok {
		return nil, errors.New("pi: missing launch settings")
	}
	extensions, err := e.extensionPaths()
	if err != nil {
		return nil, err
	}
	env := make([]string, 0, len(l.options.Env)+1)
	for k, v := range l.options.Env {
		env = append(env, k+"="+v)
	}
	// pi-tools.mjs registers the approval hook only after it reads this file,
	// so a session without the gateway would run bash, write and edit unasked.
	if l.options.Env["PERSONA_PI_MCP_URL"] == "" {
		return nil, errors.New("pi: a session needs the Persona MCP gateway (PERSONA_PI_MCP_URL) so the approval extension loads")
	}

	remote := l.options.Target != nil
	if remote {
		if info, err := l.options.Target.Info(ctx); err == nil && info.Kind == computer.Local {
			remote = false
		}
	}

	var p processHandle
	if !remote {
		if err := e.syncLocalModels(ctx); err != nil {
			return nil, err
		}
		args := append([]string{"--mode", "rpc"}, extensionArgs(extensions)...)
		if e.config.SessionDir != "" {
			args = append(args, "--session-dir", e.config.SessionDir)
		}
		if prompt := l.options.SystemPrompt; prompt != "" {
			// A file keeps long instructions off the command line.
			dir := filepath.Join(e.config.StateDir, "bots", strconv.FormatInt(botID, 10))
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, err
			}
			// Pi runs in WorkDir, so it needs an absolute path.
			path, err := filepath.Abs(filepath.Join(dir, "instructions.md"))
			if err != nil {
				return nil, err
			}
			if err := os.WriteFile(path, []byte(prompt), 0o600); err != nil {
				return nil, err
			}
			args = append(args, "--append-system-prompt", path)
		}
		path, err := writeTools(e.config.StateDir, botID, l.options)
		if err != nil {
			return nil, err
		}
		env = append(env, "PERSONA_PI_TOOLS="+path)
		p, err = Start(Command{
			Path:   e.config.Command,
			Args:   append(args, e.config.Args...),
			Dir:    l.options.WorkDir,
			Env:    mergeEnv(e.config.Env, env),
			Stderr: l.options.Stderr,
		})
		if err != nil {
			return nil, fmt.Errorf("pi: start: %w", err)
		}
	} else {
		launcher, ok := l.options.Target.(piLauncher)
		if !ok {
			return nil, errors.New("pi: work computer does not support native process launch")
		}
		opener, ok := l.options.Target.(piGatewayOpener)
		if !ok {
			return nil, errors.New("pi: work computer does not support the product tool gateway")
		}
		if l.options.MCPGateway == nil {
			return nil, errors.New("pi: a remote session needs the Persona MCP gateway relay")
		}
		mount, err := opener.OpenGateway(ctx, l.options.MCPGateway)
		if err != nil {
			return nil, fmt.Errorf("pi: mount product tools on work computer: %w", err)
		}
		closeMount := true
		defer func() {
			if closeMount {
				_ = mount.Close()
			}
		}()
		remoteOptions := l.options
		remoteOptions.Env = map[string]string{}
		for key, value := range l.options.Env {
			remoteOptions.Env[key] = value
		}
		remoteOptions.Env["PERSONA_PI_MCP_URL"] = mount.URL
		remoteExtensions, sessionDir, promptPath, toolsPath, err := prepareRemoteLaunch(ctx, l.options.Target, l.options.WorkDir, remoteOptions, extensions)
		if err != nil {
			return nil, err
		}
		args := append([]string{"--mode", "rpc"}, extensionArgs(remoteExtensions)...)
		args = append(args, "--session-dir", sessionDir)
		if promptPath != "" {
			args = append(args, "--append-system-prompt", promptPath)
		}
		overlay := mergeEnvMap(e.config.Env, remoteOptions.Env)
		overlay["PERSONA_PI_TOOLS"] = toolsPath
		p, err = startRemote(ctx, launcher, worker.LaunchOptions{
			Program:     e.config.Command,
			Args:        append(args, e.config.Args...),
			Dir:         l.options.WorkDir,
			RuntimeHome: remoteRuntimeHome(ctx, l.options.Target, l.options.WorkDir),
			Env:         overlay,
			Gateway:     mount,
			Stderr:      l.options.Stderr,
		})
		if err != nil {
			return nil, fmt.Errorf("pi: start on work computer: %w", err)
		}
		closeMount = false
		go func() {
			<-p.Done()
			_ = mount.Close()
		}()
	}
	c := &conn{proc: p, client: NewClient(p.Stdout(), p.Stdin()), launch: l.key, grace: e.config.StopGrace}
	go c.pump()
	return c, nil
}

// writeTools writes the product tool file pi-tools.mjs reads from
// PERSONA_PI_TOOLS, as worker.mjs does: the Persona MCP gateway URL (from the
// PERSONA_PI_MCP_URL session variable) and the declared tools.
func writeTools(stateDir string, botID int64, o engine.SessionOptions) (string, error) {
	dir := filepath.Join(stateDir, "bots", strconv.FormatInt(botID, 10))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path, err := filepath.Abs(filepath.Join(dir, "persona-tools.json"))
	if err != nil {
		return "", err
	}
	data, err := toolsData(o)
	if err != nil {
		return "", err
	}
	return path, os.WriteFile(path, data, 0o600)
}

func toolsData(o engine.SessionOptions) ([]byte, error) {
	return json.Marshal(map[string]any{
		"tools":               o.Tools,
		"servers":             []any{},
		"sequentialFileTools": true,
	})
}

func launchKeyOf(o engine.SessionOptions) string {
	h := sha256.New()
	env := make([]string, 0, len(o.Env))
	for k, v := range o.Env {
		env = append(env, k+"="+v)
	}
	slices.Sort(env)
	tools, _ := json.Marshal(o.Tools)
	target := "service"
	if o.Target != nil {
		target = fmt.Sprintf("work:%T", o.Target)
	}
	for _, part := range append([]string{o.WorkDir, o.SystemPrompt, string(tools), target}, env...) {
		_, _ = fmt.Fprintf(h, "%d:%s", len(part), part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// mergeEnv overlays KEY=value pairs on base, or on the current environment when base is nil.
func mergeEnv(base, overlay []string) []string {
	if base == nil {
		base = os.Environ()
	}
	if len(overlay) == 0 {
		return base
	}
	out := slices.Clone(base)
	for _, kv := range overlay {
		key, _, _ := strings.Cut(kv, "=")
		out = slices.DeleteFunc(out, func(existing string) bool {
			k, _, _ := strings.Cut(existing, "=")
			return k == key
		})
		out = append(out, kv)
	}
	return out
}

// conn is one Bot's Pi process. At most one session owns it at a time; frames
// that arrive while nobody owns it are dropped.
type conn struct {
	proc   processHandle
	client *Client
	launch string
	grace  time.Duration

	mu          sync.Mutex
	owner       *session
	retired     bool
	sessionFile string
}

func (c *conn) Close() error          { return c.proc.Stop(c.grace) }
func (c *conn) Done() <-chan struct{} { return c.proc.Done() }

func (c *conn) claim(s *session) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.owner != nil || c.retired {
		return false
	}
	c.owner = s
	return true
}

// retireFrom retires the process its owner s is about to stop, before s
// releases it, so no new session claims a process that is being stopped.
func (c *conn) retireFrom(s *session) {
	c.mu.Lock()
	if c.owner == s || c.owner == nil {
		c.retired = true
	}
	c.mu.Unlock()
}

func (c *conn) isRetired() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.retired
}

// retire marks an unowned process for replacement so no session claims it.
func (c *conn) retire() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.owner != nil {
		return false
	}
	c.retired = true
	return true
}

func (c *conn) unclaim(s *session) {
	c.mu.Lock()
	if c.owner == s {
		c.owner = nil
	}
	c.mu.Unlock()
}

func (c *conn) pump() {
	for frame := range c.client.Events() {
		c.mu.Lock()
		s := c.owner
		c.mu.Unlock()
		if s != nil {
			s.deliver(engine.Event{Type: frame.Type, Data: frame.Raw})
		}
	}
	// A broken protocol stream leaves Pi unusable; stop it so the pool replaces it.
	_ = c.proc.Stop(c.grace)
	c.mu.Lock()
	s := c.owner
	c.mu.Unlock()
	if s != nil {
		s.close()
	}
}

type session struct {
	engine  *Engine
	conn    *conn
	botID   int64
	release func()
	id      string

	events    chan engine.Event
	eventsMu  sync.RWMutex
	closeOnce sync.Once
	closed    chan struct{}
}

var _ engine.Session = (*session)(nil)

func (s *session) setup(ctx context.Context, o engine.SessionOptions) error {
	c := s.conn
	c.mu.Lock()
	current := c.sessionFile
	c.mu.Unlock()
	switch {
	case o.SessionID != "" && o.SessionID != current:
		var switched struct {
			Cancelled bool `json:"cancelled"`
		}
		if err := s.call(ctx, "switch_session", map[string]string{"sessionPath": o.SessionID}, &switched); err != nil {
			return err
		}
		if switched.Cancelled {
			return errors.New("pi: session switch cancelled")
		}
	case o.SessionID == "" && current != "":
		if err := s.call(ctx, "new_session", nil, nil); err != nil {
			return err
		}
	}
	if err := s.call(ctx, "set_steering_mode", map[string]string{"mode": "all"}, nil); err != nil {
		return err
	}
	if o.Model.Provider != "" {
		if err := s.SetModel(ctx, o.Model, o.ThinkingLevel); err != nil {
			return err
		}
	} else if o.ThinkingLevel != "" {
		if err := s.call(ctx, "set_thinking_level", map[string]string{"level": o.ThinkingLevel}, nil); err != nil {
			return err
		}
	}
	state, err := s.State(ctx)
	if err != nil {
		return err
	}
	if state.SessionID == "" {
		return errors.New("pi: no session file")
	}
	s.id = state.SessionID
	c.mu.Lock()
	c.sessionFile = s.id
	c.mu.Unlock()
	return nil
}

// fail ends a session whose setup failed and replaces the Pi process, whose
// session state is then unknown.
func (s *session) fail() {
	s.conn.retireFrom(s)
	s.close()
	s.engine.pool.stopIf(s.botID, s.conn)
}

func (s *session) call(ctx context.Context, command string, params, out any) error {
	ctx, cancel := s.engine.bound(ctx)
	defer cancel()
	return s.request(ctx, command, params, out)
}

func (s *session) request(ctx context.Context, command string, params, out any) error {
	select {
	case <-s.closed:
		return fmt.Errorf("pi: %s: session closed", command)
	default:
	}
	data, err := s.conn.client.Request(ctx, command, params)
	if err != nil || out == nil || len(data) == 0 {
		return err
	}
	return json.Unmarshal(data, out)
}

func (s *session) deliver(event engine.Event) {
	s.eventsMu.RLock()
	defer s.eventsMu.RUnlock()
	select {
	case <-s.closed:
		return
	default:
	}
	select {
	case s.events <- event:
	case <-s.closed:
	}
}

func (s *session) ID() string { return s.id }

type promptParams struct {
	Message           string       `json:"message"`
	Images            []imageParam `json:"images,omitempty"`
	StreamingBehavior string       `json:"streamingBehavior,omitempty"`
}

type imageParam struct {
	Type     string `json:"type"`
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}

func images(in []engine.Image) []imageParam {
	out := make([]imageParam, len(in))
	for i, image := range in {
		out[i] = imageParam{Type: "image", Data: image.Data, MimeType: image.MimeType}
	}
	return out
}

// Prompt returns once Pi accepted the input; the turn's outcome arrives as events
// ending in agent_settled. Pi applies streamingBehavior only while a turn runs.
func (s *session) Prompt(ctx context.Context, prompt engine.Prompt) error {
	return s.call(ctx, "prompt", promptParams{Message: prompt.Text, Images: images(prompt.Images), StreamingBehavior: "followUp"}, nil)
}

func (s *session) Steer(ctx context.Context, prompt engine.Prompt) error {
	return s.call(ctx, "steer", promptParams{Message: prompt.Text, Images: images(prompt.Images)}, nil)
}

// Abort clears queued input and asks Pi to stop the turn, so its session file
// records the stop, then ends the session and the Bot's Pi process tree, as the
// shared Stop path requires.
func (s *session) Abort(ctx context.Context) error {
	if s.call(ctx, "clear_queue", nil, nil) == nil {
		_ = s.call(ctx, "abort", nil, nil)
	}
	s.conn.retireFrom(s)
	s.close()
	s.engine.pool.stopIf(s.botID, s.conn)
	return nil
}

// Answer sends an extension_ui_response. value is the response body without
// type and id, such as {"value":"Allow"}, {"confirmed":true} or {"cancelled":true}.
func (s *session) Answer(ctx context.Context, requestID string, value json.RawMessage) error {
	fields := map[string]json.RawMessage{}
	if len(value) > 0 {
		if err := json.Unmarshal(value, &fields); err != nil {
			return fmt.Errorf("pi: answer must be an object: %w", err)
		}
		if fields == nil {
			fields = map[string]json.RawMessage{}
		}
	}
	fields["type"], _ = json.Marshal("extension_ui_response")
	fields["id"], _ = json.Marshal(requestID)
	ctx, cancel := s.engine.bound(ctx)
	defer cancel()
	return s.conn.client.Send(ctx, fields)
}

func (s *session) SetModel(ctx context.Context, model engine.Model, thinkingLevel string) error {
	if err := s.call(ctx, "set_model", model, nil); err != nil {
		return err
	}
	if thinkingLevel == "" {
		return nil
	}
	return s.call(ctx, "set_thinking_level", map[string]string{"level": thinkingLevel}, nil)
}

// Compact waits for the compaction to finish, bounded only by ctx.
func (s *session) Compact(ctx context.Context, instructions string) error {
	var params any
	if instructions != "" {
		params = map[string]string{"customInstructions": instructions}
	}
	return s.request(ctx, "compact", params, nil)
}

func (s *session) State(ctx context.Context) (engine.State, error) {
	var state struct {
		Model *struct {
			Provider string `json:"provider"`
			ID       string `json:"id"`
		} `json:"model"`
		ThinkingLevel       string `json:"thinkingLevel"`
		IsStreaming         bool   `json:"isStreaming"`
		IsCompacting        bool   `json:"isCompacting"`
		SessionFile         string `json:"sessionFile"`
		PendingMessageCount int    `json:"pendingMessageCount"`
	}
	if err := s.call(ctx, "get_state", nil, &state); err != nil {
		return engine.State{}, err
	}
	out := engine.State{
		SessionID:     state.SessionFile,
		ThinkingLevel: state.ThinkingLevel,
		Streaming:     state.IsStreaming,
		Compacting:    state.IsCompacting,
		PendingInputs: state.PendingMessageCount,
	}
	if state.Model != nil {
		out.Model = &engine.Model{Provider: state.Model.Provider, ModelID: state.Model.ID}
	}
	return out, nil
}

func (s *session) Usage(ctx context.Context) (engine.Usage, error) {
	var stats struct {
		Tokens engine.Usage `json:"tokens"`
		Cost   float64      `json:"cost"`
	}
	if err := s.call(ctx, "get_session_stats", nil, &stats); err != nil {
		return engine.Usage{}, err
	}
	stats.Tokens.Cost = stats.Cost
	return stats.Tokens, nil
}

// Messages pages Pi's current context messages from get_messages.
func (s *session) Messages(ctx context.Context, offset, limit int) ([]json.RawMessage, error) {
	var result struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if err := s.call(ctx, "get_messages", nil, &result); err != nil {
		return nil, err
	}
	if offset < 0 || offset >= len(result.Messages) || limit <= 0 {
		return nil, nil
	}
	return result.Messages[offset:min(offset+limit, len(result.Messages))], nil
}

// Events closes when the session closes or its Pi exits.
func (s *session) Events() <-chan engine.Event { return s.events }

// Close detaches the session and releases the Bot's Pi, which exits after the
// idle timeout unless another session starts first.
func (s *session) Close() error {
	s.close()
	return nil
}

func (s *session) close() {
	s.closeOnce.Do(func() {
		s.conn.unclaim(s)
		close(s.closed)
		s.eventsMu.Lock()
		close(s.events)
		s.eventsMu.Unlock()
		s.release()
	})
}
