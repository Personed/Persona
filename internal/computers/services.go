package computers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"time"

	"github.com/Personed/Persona/internal/agent"
	"github.com/Personed/Persona/internal/computer"
	"github.com/Personed/Persona/internal/mcpserver"
	"github.com/Personed/Persona/internal/rpc"
	"github.com/Personed/Persona/internal/worker"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// services.ts: one work-process service per bound computer. Browser work runs
// per Bot; the desktop is shared (bot 0).
type serviceKey struct {
	service string
	botID   int64
}

func keyFor(recordID string) serviceKey {
	return serviceKey{service: "computer:" + recordID}
}

// control is the shared control state of one service (Control in services.ts):
// who owns input, which viewer lease is outstanding, and the revision every
// settle cycle bumps.
type control struct {
	owner     bool // input belongs to the Bot (false while a viewer holds it)
	lease     int64
	releasing bool
	revision  int
}

// serviceWorker is the worker.Client surface the services layer needs. The
// concrete client is worker.Client; tests substitute a fake.
type serviceWorker interface {
	ComputerRequest(ctx context.Context, input worker.ComputerInput) (worker.ComputerResult, error)
	ComputerCatalog(ctx context.Context, dir, service string) ([]*mcp.Tool, error)
	Close() error
}

// errUnavailable reports a missing binding or disabled service.
func errUnavailable(message string) error {
	return rpc.NewError("SERVICE_UNAVAILABLE", message)
}

// services coordinates workers and control leases for computer services.
type services struct {
	c *Catalog

	mu       sync.Mutex
	workers  map[serviceKey]*serviceWorker
	records  map[serviceKey]string // key -> record id
	controls map[string]*control
	isolated map[int64]bool // Bots whose browser does not share the desktop (services.ts isolatedBrowsers)
	leased   int64          // next viewer lease
}

func newServices(c *Catalog) *services {
	return &services{
		c:        c,
		workers:  map[serviceKey]*serviceWorker{},
		records:  map[serviceKey]string{},
		controls: map[string]*control{},
		isolated: map[int64]bool{},
		leased:   1,
	}
}

// binding resolves the Bot's bound computer record and target.
func (s *services) binding(ctx context.Context, botID int64, service string) (*Record, *Target, error) {
	binding, err := s.c.Binding(ctx, botID)
	if err != nil {
		return nil, nil, err
	}
	if binding.ComputerID == nil {
		return nil, nil, errUnavailable("computer not bound")
	}
	if !binding.Services[service] {
		return nil, nil, errUnavailable(service + " service is not enabled")
	}
	record, err := s.c.recordOf(ctx, *binding.ComputerID)
	if err != nil {
		return nil, nil, err
	}
	// The same gates as catalog.ts workspace: a revoked or mid-operation
	// computer must not serve its retained binding.
	if !record.Authorized {
		return nil, nil, errUnavailable("这台电脑的授权已撤销。")
	}
	if s.c.isChanging(record.ID) {
		return nil, nil, rpc.NewError("CONFLICT", "工作电脑正在操作中。")
	}
	if record.Scope != nil {
		if err := s.c.ensureReady(ctx, record.ID); err != nil {
			return nil, nil, err
		}
	}
	return record, s.c.target(*record), nil
}

func kindFor(record *Record) computer.Kind {
	switch record.Config.Kind {
	case "process":
		return computer.Local
	case "controller":
		return computer.Remote
	default:
		return computer.Sandbox
	}
}

// workerFor opens (or reuses) the worker process for the Bot's computer.
func (s *services) workerFor(ctx context.Context, botID int64, service string) (serviceWorker, string, error) {
	record, target, err := s.binding(ctx, botID, service)
	if err != nil {
		return nil, "", err
	}
	key := keyFor(record.ID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if w := s.workers[key]; w != nil {
		alive := true
		if client, ok := (*w).(*worker.Client); ok {
			alive = !client.Lost()
		}
		if alive && s.records[key] == record.ID {
			if err := target.ensureWorkDir(botID); err != nil {
				return nil, "", err
			}
			return *w, target.workDir(botID), nil
		}
		_ = (*w).Close()
		delete(s.workers, key)
		delete(s.records, key)
	}
	transport, workDir, err := target.transport(botID)
	if err != nil {
		return nil, "", err
	}
	client, err := worker.Dial(ctx, transport, worker.Options{ID: record.ID, Name: record.Name, Kind: kindFor(record), WorkDir: workDir})
	if err != nil {
		return nil, "", err
	}
	var w serviceWorker = client
	s.workers[key] = &w
	s.records[key] = record.ID
	return w, workDir, nil
}

// controlOf returns the service control state, creating it owned by the Bot.
func (s *services) controlOf(service string, botID int64) *control {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.control(service, botID)
}

// control resolves the lane as services.ts control(): an isolated browser owns
// its lane per Bot, and every other service shares the desktop lane.
func (s *services) control(service string, botID int64) *control {
	key := "desktop"
	if service == "browser" && s.isolated[botID] {
		key = fmt.Sprintf("browser:%d", botID)
	}
	ctl := s.controls[key]
	if ctl == nil {
		ctl = &control{owner: true}
		s.controls[key] = ctl
	}
	return ctl
}

// setIsolated records whether the Bot's browser shares the desktop, as the
// prepare result's sharedDesktop does in services.ts.
func (s *services) setIsolated(botID int64, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if on {
		s.isolated[botID] = true
	} else {
		delete(s.isolated, botID)
	}
}

// closeService asks the shared worker to end one Bot's service driver. Unlike
// closeRecord it leaves the workspace and the Bot's running task attached.
func (s *services) closeService(ctx context.Context, recordID string, botID int64, service string) {
	record, err := s.c.recordOf(ctx, recordID)
	if err != nil {
		return
	}
	key := keyFor(recordID)
	s.mu.Lock()
	cached := s.workers[key]
	s.mu.Unlock()
	if cached == nil {
		return
	}
	dir := s.c.target(*record).workDir(botID)
	close := func(closeCtx context.Context) error {
		_, err := (*cached).ComputerRequest(closeCtx, worker.ComputerInput{Action: "close", Service: service, Dir: dir})
		return err
	}
	closeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = close(closeCtx)
	cancel()
	if workerErrorCode(err) != "COMPUTER_BUSY" {
		return
	}
	// A browser action can hold its lane for almost two minutes. Disabling the
	// service is already committed, so retire the driver as soon as that action
	// settles instead of leaving it open indefinitely.
	go func() {
		retryCtx, cancel := context.WithTimeout(context.Background(), 135*time.Second)
		defer cancel()
		for {
			select {
			case <-retryCtx.Done():
				return
			case <-time.After(200 * time.Millisecond):
			}
			if err := close(retryCtx); workerErrorCode(err) != "COMPUTER_BUSY" {
				return
			}
		}
	}()
}

func workerErrorCode(err error) string {
	var wire *worker.Error
	if errors.As(err, &wire) {
		return wire.Code
	}
	return ""
}

// closeRecord ends every worker for the record (disable/close, services.ts
// close: control by the caller's computer is destroyed).
func (s *services) closeRecord(recordID string) {
	s.mu.Lock()
	var dead []serviceWorker
	for key, w := range s.workers {
		if s.records[key] == recordID {
			dead = append(dead, *w)
			delete(s.workers, key)
			delete(s.records, key)
		}
	}
	s.mu.Unlock()
	for _, w := range dead {
		_ = w.Close()
	}
}

// close ends everything (service shutdown).
func (s *services) close() {
	s.mu.Lock()
	var dead []serviceWorker
	for key, w := range s.workers {
		dead = append(dead, *w)
		delete(s.workers, key)
	}
	s.mu.Unlock()
	for _, w := range dead {
		_ = w.Close()
	}
}

// viewerLease reports the outstanding viewer lease on the service's lane, as
// services.ts control.lease: Bot calls are rejected while a viewer holds it.
func (s *services) viewerLease(service string, botID int64) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := "desktop"
	if service == "browser" && s.isolated[botID] {
		key = fmt.Sprintf("browser:%d", botID)
	}
	if ctl := s.controls[key]; ctl != nil {
		return ctl.lease
	}
	return 0
}

// nextLease issues a viewer lease ID (services.ts takeover's lease argument).
func (s *services) nextLease() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	lease := s.leased
	s.leased++
	return lease
}

// takeover claims a viewer lease for the service before the service settles
// (services.ts takeover): the reservation is visible to a closing viewer, one
// viewer holds a lane at a time, and a failed settle gives it back.
func (s *services) takeover(ctx context.Context, service string, botID int64, lease int64) error {
	s.mu.Lock()
	ctl := s.control(service, botID)
	if ctl.lease != 0 {
		s.mu.Unlock()
		return rpc.NewError("CONFLICT", "用户正在接管这台电脑。")
	}
	ctl.lease = lease
	ctl.owner = false
	s.mu.Unlock()
	w, dir, err := s.workerFor(ctx, botID, service)
	if err == nil {
		// The worker settles dispatched work before control changes.
		_, err = w.ComputerRequest(ctx, worker.ComputerInput{Action: "settle", Service: service, Dir: dir})
	}
	if err != nil {
		s.mu.Lock()
		if ctl.lease == lease {
			ctl.lease = 0
		}
		s.mu.Unlock()
		return err
	}
	return nil
}

// Workspace dials the worker of the Bot's bound work computer and returns it
// with the work directory, as catalog.ts workspace: the file Target behind
// attach_file and skill packages. Unlike services, workspace needs no enabled
// flag; it fails while the computer is being changed.
func (c *Catalog) Workspace(ctx context.Context, botID int64) (computer.Target, string, error) {
	binding, err := c.Binding(ctx, botID)
	if err != nil {
		return nil, "", err
	}
	if binding.ComputerID == nil {
		return nil, "", rpc.NewError("BAD_REQUEST", "请先为 Bot 分配工作电脑。")
	}
	record, err := c.recordOf(ctx, *binding.ComputerID)
	if err != nil {
		return nil, "", err
	}
	if !record.Authorized {
		return nil, "", rpc.NewError("BAD_REQUEST", "这台电脑的授权已撤销。")
	}
	if record.Scope != nil {
		if err := c.ensureReady(ctx, record.ID); err != nil {
			return nil, "", err
		}
	}
	if c.isChanging(record.ID) {
		return nil, "", rpc.NewError("CONFLICT", "工作电脑正在操作中。")
	}
	target := c.target(*record)
	key := keyFor(record.ID)
	s := c.svcs
	s.mu.Lock()
	defer s.mu.Unlock()
	if w := s.workers[key]; w != nil {
		if s.records[key] != record.ID {
			_ = (*w).Close()
			delete(s.workers, key)
			delete(s.records, key)
		} else if client, ok := (*w).(*worker.Client); ok {
			if !client.Lost() {
				if err := target.ensureWorkDir(botID); err != nil {
					return nil, "", err
				}
				return &workspaceTarget{catalog: c, botID: botID, client: client, dir: target.workDir(botID)}, target.workDir(botID), nil
			}
			_ = client.Close()
			delete(s.workers, key)
			delete(s.records, key)
		}
	}
	transport, workDir, err := target.transport(botID)
	if err != nil {
		return nil, "", err
	}
	client, err := worker.Dial(ctx, transport, worker.Options{ID: record.ID, Name: record.Name, Kind: kindFor(record), WorkDir: workDir})
	if err != nil {
		return nil, "", err
	}
	var w serviceWorker = client
	s.workers[key] = &w
	s.records[key] = record.ID
	return &workspaceTarget{catalog: c, botID: botID, client: client, dir: workDir}, workDir, nil
}

// release returns control to the Bot (services.ts release).
func (s *services) release(service string, botID int64, lease int64) {
	ctl := s.controlOf(service, botID)
	if ctl.lease != lease || ctl.releasing {
		return
	}
	ctl.releasing = true
	go func() {
		// A small grace lets the last viewer input reach the worker before
		// the Bot regains input (services.ts releases after "back" lands).
		ctl.owner = true
		ctl.releasing = false
		ctl.lease = 0
		ctl.revision++
	}()
}

// workspaceTarget binds the shared worker client to one Bot workspace. The
// worker process is intentionally shared by the computer; service observations
// are not, because their browser profile and evidence belong to the Bot's dir.
type workspaceTarget struct {
	catalog *Catalog
	botID   int64
	client  *worker.Client
	dir     string
}

func (t *workspaceTarget) Info(ctx context.Context) (computer.Info, error) {
	return t.client.Info(ctx)
}

func (t *workspaceTarget) Start(ctx context.Context, command computer.Command) (computer.Process, error) {
	return t.client.Start(ctx, command)
}

func (t *workspaceTarget) Stat(ctx context.Context, path string) (computer.FileInfo, error) {
	return t.client.Stat(ctx, path)
}

func (t *workspaceTarget) ReadFile(ctx context.Context, path string) (io.ReadCloser, error) {
	return t.client.ReadFile(ctx, path)
}

func (t *workspaceTarget) WriteFile(ctx context.Context, path string, data io.Reader) error {
	return t.client.WriteFile(ctx, path, data)
}

// Launch and OpenGateway preserve the worker client's native-Pi capabilities
// through the workspace wrapper; remote engine inspection and the task MCP
// relay both type-assert these interfaces.
func (t *workspaceTarget) Launch(ctx context.Context, options worker.LaunchOptions) (computer.Process, error) {
	return t.client.Launch(ctx, options)
}

func (t *workspaceTarget) OpenGateway(ctx context.Context, gateway *mcpserver.Gateway) (*worker.Gateway, error) {
	return t.client.OpenGateway(ctx, gateway)
}

func (t *workspaceTarget) serviceEnabled(ctx context.Context, service string) error {
	// Read only the bindings document here. Binding() also inspects the live
	// container, which is far too expensive for adaptive evidence capture.
	doc, _, err := agent.Snapshot(ctx, t.catalog.h, ComputersDoc, 0)
	if err != nil {
		return err
	}
	binding, ok := doc.Bindings[strconv.FormatInt(t.botID, 10)]
	if !ok || binding.ComputerID == nil {
		return errUnavailable("computer not bound")
	}
	if !binding.Services[service] {
		return errUnavailable(service + " service is not enabled")
	}
	return nil
}

func (t *workspaceTarget) Execute(ctx context.Context, action computer.Action) (computer.Observation, error) {
	if action.Service == "desktop" || action.Service == "browser" {
		if err := t.serviceEnabled(ctx, action.Service); err != nil {
			return computer.Observation{}, err
		}
	}
	return t.client.ExecuteInDir(ctx, t.dir, action)
}

func (t *workspaceTarget) Observe(ctx context.Context, service string) (computer.Observation, error) {
	if err := t.serviceEnabled(ctx, service); err != nil {
		return computer.Observation{}, err
	}
	return t.client.ObserveInDir(ctx, t.dir, service)
}

// Close does not end the shared computer worker: the catalog owns that worker
// and other Bots may still be using it. closeRecord is the lifecycle boundary.
func (t *workspaceTarget) Close() error { return nil }
