package evidence

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Personed/Persona/internal/tools"
)

type registry struct {
	base    tools.Registry
	service *Service
}

// WrapRegistry records product and native computer tool evidence while preserving
// the wrapped registry's approval and error behavior.
func WrapRegistry(base tools.Registry, service *Service) tools.Registry {
	if service == nil {
		return base
	}
	return &registry{base: base, service: service}
}

func (r *registry) Register(tool tools.Tool) error { return r.base.Register(tool) }
func (r *registry) List(ctx context.Context, botID int64) ([]tools.Definition, error) {
	return r.base.List(ctx, botID)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func extension(mime string) string {
	switch strings.ToLower(mime) {
	case "image/png":
		return "png"
	case "image/jpeg":
		return "jpg"
	case "image/webp":
		return "webp"
	case "image/gif":
		return "gif"
	default:
		return "bin"
	}
}

func safeName(value string) string {
	var out strings.Builder
	for _, r := range value {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			out.WriteRune(r)
		} else {
			out.WriteByte('-')
		}
		if out.Len() >= 80 {
			break
		}
	}
	if out.Len() == 0 {
		return "artifact"
	}
	return out.String()
}

func (r *registry) recordResult(rec *Recording, call tools.Call, result tools.Result, err error, elapsed time.Duration) {
	if rec == nil {
		return
	}
	status := "succeeded"
	message := ""
	if err != nil {
		status = "failed"
		message = err.Error()
	} else if result.IsError {
		status = "tool-error"
	}
	artifactIDs := []string{}
	trace := result
	trace.Content = append([]tools.Content(nil), result.Content...)
	for index, content := range result.Content {
		if content.Type != "image" || content.Data == "" {
			continue
		}
		bytes, decodeErr := base64.StdEncoding.DecodeString(content.Data)
		if decodeErr != nil {
			continue
		}
		name := fmt.Sprintf("%s-%d.%s", safeName(call.Name), index+1, extension(content.MimeType))
		source, _ := json.Marshal(map[string]any{"tool": call.Name, "taskId": call.TaskID, "botId": call.BotID})
		if writeErr := rec.Artifact(ArtifactMeta{Kind: "screenshot", Name: name, MimeType: content.MimeType, CallID: call.CallID, Source: source}, bytes); writeErr == nil {
			artifactIDs = append(artifactIDs, sha256Hex(bytes))
			trace.Content[index].Data = "evidence-artifact:" + sha256Hex(bytes)
		}
	}
	if encoded, marshalErr := json.Marshal(map[string]any{
		"call":   map[string]any{"botId": call.BotID, "taskId": call.TaskID, "callId": call.CallID, "name": call.Name, "input": json.RawMessage(call.Input)},
		"result": trace, "error": message,
	}); marshalErr == nil {
		_ = rec.Artifact(ArtifactMeta{Kind: "trace", Name: safeName(call.Name) + "-result.json", MimeType: "application/json", CallID: call.CallID}, encoded)
	}
	_ = rec.Event("tool_call_end", map[string]any{
		"callId": call.CallID, "name": call.Name, "status": status, "error": message,
		"elapsedMs": elapsed.Milliseconds(), "artifacts": artifactIDs,
	})
}

func (r *registry) Call(ctx context.Context, call tools.Call, approve tools.Approver) (tools.Result, error) {
	rec := r.service.Active(call.BotID, call.TaskID)
	if rec != nil {
		_ = rec.Event("tool_call_start", map[string]any{"callId": call.CallID, "name": call.Name, "inputBytes": len(call.Input)})
	}
	started := time.Now()
	result, err := r.base.Call(ctx, call, approve)
	r.recordResult(rec, call, result, err, time.Since(started))
	return result, err
}
