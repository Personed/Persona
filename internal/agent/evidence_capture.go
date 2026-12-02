package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Personed/Persona/internal/computer"
	"github.com/Personed/Persona/internal/evidence"
	"github.com/Personed/Persona/internal/rpc"
)

const (
	captureActiveInterval = 900 * time.Millisecond
	captureMaxInterval    = 5 * time.Second
	captureFrameLimit     = 600
)

type evidenceCapture struct {
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

// startEvidenceCapture independently observes the work computer while the
// task runs. Capture is adaptive: visual changes keep the rate near one frame
// per second, while unchanged screens exponentially back off. Exact duplicate
// frames are not written again; Rust's visual comparison compresses near
// duplicates when the video is rendered.
func startEvidenceCapture(target computer.Target, recorder *evidence.Recording, capabilities map[string]bool) *evidenceCapture {
	if target == nil || recorder == nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	capture := &evidenceCapture{cancel: cancel, done: make(chan struct{})}
	go capture.run(ctx, target, recorder, capabilities)
	return capture
}

func (c *evidenceCapture) close() {
	c.once.Do(func() {
		c.cancel()
		<-c.done
	})
}

func observeScreen(ctx context.Context, target computer.Target, capabilities map[string]bool) (string, computer.Observation, error) {
	var last error
	services := []string{}
	// desktopService is only the user's enablement; desktop is the prepared
	// capability. An enabled service without a driver must not hide the browser
	// fallback behind repeated startup failures.
	if capabilities == nil || (capabilities["desktopService"] && capabilities["desktop"]) {
		services = append(services, "desktop")
	}
	if capabilities == nil || capabilities["browserService"] {
		services = append(services, "browser")
	}
	for _, service := range services {
		probe, cancel := context.WithTimeout(ctx, 4*time.Second)
		var observation computer.Observation
		var err error
		if service == "browser" {
			observation, err = target.Execute(probe, computer.Action{Service: service, Name: "agent_browser_screenshot"})
		} else {
			observation, err = target.Observe(probe, service)
		}
		cancel()
		if err == nil && observation.Screenshot != nil && len(observation.Screenshot.Data) != 0 {
			return service, observation, nil
		}
		if err != nil {
			last = err
		}
	}
	if last == nil {
		last = fmt.Errorf("capture is not enabled for an authorized desktop or browser service")
	}
	return "", computer.Observation{}, last
}

func captureServiceUnavailable(err error) bool {
	var rpcErr *rpc.Error
	return errors.As(err, &rpcErr) && rpcErr.Code == "SERVICE_UNAVAILABLE"
}

func (c *evidenceCapture) run(ctx context.Context, target computer.Target, recorder *evidence.Recording, capabilities map[string]bool) {
	defer close(c.done)
	interval := captureActiveInterval
	failures := 0
	lastHash := ""
	frames := 0
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		service, observation, err := observeScreen(ctx, target, capabilities)
		if err != nil {
			if captureServiceUnavailable(err) {
				_ = recorder.Event("screen_capture", map[string]any{"status": "disabled", "error": err.Error()})
				return
			}
			failures++
			if failures == 3 {
				_ = recorder.Event("screen_capture", map[string]any{"status": "waiting", "error": err.Error()})
			}
			// A browser normally does not exist yet when the task starts: the
			// model opens it after the first model round. Keep probing at the
			// bounded idle rate instead of disabling evidence for the whole run.
			if failures >= 60 {
				_ = recorder.Event("screen_capture", map[string]any{"status": "unavailable", "error": err.Error(), "failures": failures})
				return
			}
			if interval < captureMaxInterval {
				interval *= 2
				if interval > captureMaxInterval {
					interval = captureMaxInterval
				}
			}
		} else {
			failures = 0
			shot := observation.Screenshot
			hashBytes := sha256.Sum256(shot.Data)
			hash := hex.EncodeToString(hashBytes[:])
			if hash != lastHash {
				lastHash = hash
				frames++
				source, _ := json.Marshal(map[string]any{"capture": "periodic", "service": service, "sequence": frames, "width": shot.Width, "height": shot.Height, "scale": shot.Scale})
				name := fmt.Sprintf("capture-%04d.%s", frames, evidenceExtension(shot.MimeType))
				if err := recorder.Artifact(evidence.ArtifactMeta{Kind: "screenshot", Name: name, MimeType: shot.MimeType, Source: source}, shot.Data); err == nil {
					_ = recorder.Event("screen_capture", map[string]any{"status": "captured", "service": service, "sequence": frames, "artifact": hash, "bytes": len(shot.Data)})
				}
				interval = captureActiveInterval
			} else if interval < captureMaxInterval {
				interval *= 2
				if interval > captureMaxInterval {
					interval = captureMaxInterval
				}
			}
			if frames >= captureFrameLimit {
				_ = recorder.Event("screen_capture", map[string]any{"status": "stopped", "reason": "frame limit", "frames": frames})
				return
			}
		}
		timer.Reset(interval)
	}
}

func evidenceExtension(mime string) string {
	switch mime {
	case "image/jpeg":
		return "jpg"
	case "image/webp":
		return "webp"
	case "image/gif":
		return "gif"
	default:
		return "png"
	}
}
