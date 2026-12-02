package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/Personed/Persona/internal/computer"
	"github.com/Personed/Persona/internal/evidence"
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
func startEvidenceCapture(target computer.Target, recorder *evidence.Recording) *evidenceCapture {
	if target == nil || recorder == nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	capture := &evidenceCapture{cancel: cancel, done: make(chan struct{})}
	go capture.run(ctx, target, recorder)
	return capture
}

func (c *evidenceCapture) close() {
	c.once.Do(func() {
		c.cancel()
		<-c.done
	})
}

func observeScreen(ctx context.Context, target computer.Target) (string, computer.Observation, error) {
	var last error
	for _, service := range []string{"desktop", "browser"} {
		probe, cancel := context.WithTimeout(ctx, 4*time.Second)
		observation, err := target.Observe(probe, service)
		cancel()
		if err == nil && observation.Screenshot != nil && len(observation.Screenshot.Data) != 0 {
			return service, observation, nil
		}
		if err != nil {
			last = err
		}
	}
	if last == nil {
		last = fmt.Errorf("no desktop or browser screenshot")
	}
	return "", computer.Observation{}, last
}

func (c *evidenceCapture) run(ctx context.Context, target computer.Target, recorder *evidence.Recording) {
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
		service, observation, err := observeScreen(ctx, target)
		if err != nil {
			failures++
			if failures == 3 {
				_ = recorder.Event("screen_capture", map[string]any{"status": "unavailable", "error": err.Error()})
				return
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
