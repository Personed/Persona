package pi

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/Personed/Persona/internal/computer"
	"github.com/Personed/Persona/internal/mcpserver"
	"github.com/Personed/Persona/internal/worker"
)

// processHandle is the Pi process surface the engine needs. Process is the
// service-computer implementation; remoteProcess runs Pi through a work
// computer worker.
type processHandle interface {
	Stdin() io.Writer
	Stdout() io.Reader
	Stderr() string
	Done() <-chan struct{}
	Err() error
	Stop(time.Duration) error
}

type piLauncher interface {
	Launch(context.Context, worker.LaunchOptions) (computer.Process, error)
}

type piGatewayOpener interface {
	OpenGateway(context.Context, *mcpserver.Gateway) (*worker.Gateway, error)
}

type remoteProcess struct {
	proc         computer.Process
	stdin        *io.PipeWriter
	stdout       *io.PipeReader
	stdoutWriter *io.PipeWriter
	stderr       tail

	done     chan struct{}
	err      error
	stopOnce sync.Once
	stopErr  error
}

// startRemote runs Pi through the worker protocol. io.Pipe pairs preserve the
// same stdin/stdout RPC surface as a local process while the worker forwards
// bytes and closes the remote stdin when the PipeWriter closes.
func startRemote(ctx context.Context, launcher piLauncher, options worker.LaunchOptions) (*remoteProcess, error) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	p := &remoteProcess{proc: nil, stdin: inW, stdout: outR, stdoutWriter: outW, done: make(chan struct{})}
	stderr := io.Writer(&p.stderr)
	if options.Stderr != nil {
		stderr = io.MultiWriter(&p.stderr, options.Stderr)
	}
	options.Stdin, options.Stdout, options.Stderr = inR, outW, stderr
	proc, err := launcher.Launch(ctx, options)
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		return nil, err
	}
	p.proc = proc
	go func() {
		code, err := proc.Wait()
		if err == nil && code != 0 {
			err = fmt.Errorf("pi: remote process exited with status %d", code)
		}
		_ = outW.Close()
		p.err = err
		close(p.done)
	}()
	return p, nil
}

func (p *remoteProcess) Stdin() io.Writer      { return p.stdin }
func (p *remoteProcess) Stdout() io.Reader     { return p.stdout }
func (p *remoteProcess) Stderr() string        { return p.stderr.String() }
func (p *remoteProcess) Done() <-chan struct{} { return p.done }

func (p *remoteProcess) Err() error {
	<-p.done
	return p.err
}

func (p *remoteProcess) Stop(grace time.Duration) error {
	p.stopOnce.Do(func() { p.stopErr = p.stop(grace) })
	return p.stopErr
}

func (p *remoteProcess) stop(grace time.Duration) error {
	_ = p.stdin.Close()
	if !p.wait(grace) {
		if err := p.proc.Kill(); err != nil {
			return err
		}
		<-p.done
	}
	_ = p.stdout.Close()
	return nil
}

func (p *remoteProcess) wait(timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-p.done:
		return true
	case <-timer.C:
		return false
	}
}
