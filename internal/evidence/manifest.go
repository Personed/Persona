package evidence

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// ArtifactRecord is one artifact entry in a finalized evidence manifest.
type ArtifactRecord struct {
	ID            string          `json:"id"`
	Kind          string          `json:"kind"`
	Name          string          `json:"name"`
	MimeType      string          `json:"mimeType"`
	Bytes         int64           `json:"bytes"`
	SHA256        string          `json:"sha256"`
	Path          string          `json:"path"`
	CallID        string          `json:"callId"`
	CreatedUnixMs int64           `json:"createdUnixMs"`
	Source        json.RawMessage `json:"source"`
}

// Manifest is the finalized execution proof written by the Rust recorder.
type Manifest struct {
	Schema      string           `json:"schema"`
	ExecutionID string           `json:"executionId"`
	TaskID      int64            `json:"taskId"`
	BotID       int64            `json:"botId"`
	Status      string           `json:"status"`
	Artifacts   []ArtifactRecord `json:"artifacts"`
	Limitations []string         `json:"limitations"`
}

// ReadManifest reads the finalized manifest in an execution evidence directory.
func ReadManifest(dir string) (Manifest, []byte, error) {
	path := filepath.Join(dir, "manifest.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, nil, err
	}
	var manifest Manifest
	err = json.Unmarshal(raw, &manifest)
	return manifest, raw, err
}
