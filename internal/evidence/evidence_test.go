package evidence

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	pngencoding "image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Personed/Persona/internal/tools"
)

func TestRecordingEndToEnd(t *testing.T) {
	if DiscoverProgram() == "" {
		t.Skip("persona-evidence binary is not built")
	}
	root := t.TempDir()
	service := NewService(root, "")
	service.Required = true
	recording, err := service.Start(context.Background(), ExecutionMeta{
		TaskID: 7, BotID: 3,
		Runtime: RuntimeInfo{Kind: "kiri", ContainerID: "container", ImageDigest: "sha256:image", Workspace: "/home/persona/bots/3"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if recording == nil {
		t.Fatal("required recorder did not start")
	}
	if err := recording.Stream("stdout", []byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	if err := recording.Event("engine_raw", json.RawMessage(`{"type":"agent_start"}`)); err != nil {
		t.Fatal(err)
	}
	if err := recording.Event("engine_raw", map[string]any{"type": "large", "data": strings.Repeat("x", 900*1024)}); err != nil {
		t.Fatal(err)
	}
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")
	if err != nil {
		t.Fatal(err)
	}
	if err := recording.Artifact(ArtifactMeta{Kind: "screenshot", Name: "screen.png", MimeType: "image/png", CallID: "call"}, png); err != nil {
		t.Fatal(err)
	}
	if service.Active(3, 7) != recording {
		t.Fatal("recording is not active for its task")
	}
	if err := recording.Finish("complete", nil, ""); err != nil {
		t.Fatal(err)
	}
	if service.Active(3, 7) != nil {
		t.Fatal("finished recording stayed active")
	}
	manifestPath := filepath.Join(recording.Dir(), "manifest.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Schema    string `json:"schema"`
		Status    string `json:"status"`
		Artifacts []struct {
			Kind string `json:"kind"`
			Path string `json:"path"`
		} `json:"artifacts"`
		Streams map[string]struct {
			Bytes  int    `json:"bytes"`
			SHA256 string `json:"sha256"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Schema != "persona-evidence/v1" || manifest.Status != "complete" {
		t.Fatalf("unexpected manifest: %s", raw)
	}
	if manifest.Streams["stdout"].Bytes != 6 || len(manifest.Streams["stdout"].SHA256) != 64 {
		t.Fatalf("stdout was not hashed: %+v", manifest.Streams)
	}
	if len(manifest.Artifacts) != 4 {
		t.Fatalf("screenshot, thumbnail, video or large-event artifact missing: %+v", manifest.Artifacts)
	}
	loaded, _, err := ReadManifest(recording.Dir())
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Schema != "persona-evidence/v1" || len(loaded.Artifacts) != 4 {
		t.Fatalf("manifest reader returned incomplete data: %+v", loaded)
	}
}

type imageTool struct{}

func (imageTool) Definition() tools.Definition {
	return tools.Definition{Name: "screenshot"}
}

func (imageTool) Run(context.Context, tools.Call) (tools.Result, error) {
	return tools.Result{Content: []tools.Content{{Type: "image", MimeType: "image/png", Data: base64.StdEncoding.EncodeToString([]byte("png"))}}}, nil
}

type oneRegistry struct{ tool tools.Tool }

func (r oneRegistry) Register(tools.Tool) error { return nil }
func (r oneRegistry) List(context.Context, int64) ([]tools.Definition, error) {
	return []tools.Definition{r.tool.Definition()}, nil
}
func (r oneRegistry) Call(ctx context.Context, call tools.Call, _ tools.Approver) (tools.Result, error) {
	return r.tool.Run(ctx, call)
}

func TestRegistryPreservesImageResult(t *testing.T) {
	if DiscoverProgram() == "" {
		t.Skip("persona-evidence binary is not built")
	}
	service := NewService(t.TempDir(), "")
	service.Required = true
	recording, err := service.Start(context.Background(), ExecutionMeta{TaskID: 8, BotID: 4, Runtime: RuntimeInfo{Kind: "process"}})
	if err != nil {
		t.Fatal(err)
	}
	wrapped := WrapRegistry(oneRegistry{tool: imageTool{}}, service)
	result, err := wrapped.Call(context.Background(), tools.Call{BotID: 4, TaskID: 8, CallID: "call", Name: "screenshot", Input: json.RawMessage(`{}`)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(result.Content[0].Data, "cG5n") {
		t.Fatalf("image result was replaced before reaching the gateway: %+v", result.Content[0])
	}
	if err := recording.Finish("complete", nil, ""); err != nil {
		t.Fatal(err)
	}
}

func BenchmarkRecordingArtifacts(b *testing.B) {
	if DiscoverProgram() == "" {
		b.Skip("persona-evidence binary is not built")
	}
	frames := make([][]byte, 20)
	for i := range frames {
		img := image.NewRGBA(image.Rect(0, 0, 320, 180))
		for x := 0; x < 320; x++ {
			img.SetRGBA(x, i%180, color.RGBA{R: uint8(i * 11), G: 80, B: 160, A: 255})
		}
		var png bytes.Buffer
		if err := pngencoding.Encode(&png, img); err != nil {
			b.Fatal(err)
		}
		frames[i] = png.Bytes()
	}
	service := NewService(b.TempDir(), "")
	b.ReportAllocs()
	for b.Loop() {
		recording, err := service.Start(context.Background(), ExecutionMeta{BotID: 1, TaskID: 2, Runtime: RuntimeInfo{Kind: "process"}})
		if err != nil {
			b.Fatal(err)
		}
		for i := 0; i < 20; i++ {
			if err := recording.Artifact(ArtifactMeta{Kind: "screenshot", Name: "frame.png", MimeType: "image/png"}, frames[i]); err != nil {
				b.Fatal(err)
			}
		}
		if err := recording.Finish("complete", nil, ""); err != nil {
			b.Fatal(err)
		}
	}
}
