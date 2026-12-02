package evidence

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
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
	if err := recording.Artifact(ArtifactMeta{Kind: "screenshot", Name: "screen.png", MimeType: "image/png", CallID: "call"}, []byte("png")); err != nil {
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
	if len(manifest.Artifacts) != 1 {
		t.Fatalf("screenshot artifact missing: %+v", manifest.Artifacts)
	}
}
