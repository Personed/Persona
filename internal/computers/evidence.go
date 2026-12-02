package computers

import (
	"context"

	"github.com/Personed/Persona/internal/controller"
	"github.com/Personed/Persona/internal/evidence"
)

// EvidenceEnvironment identifies the real execution environment for one Bot's
// proof manifest. Docker-compatible containers are marked as Kiri when the
// configured engine is Kiri; remote containers keep their SSH/runtime identity.
func (c *Catalog) EvidenceEnvironment(ctx context.Context, botID int64) (evidence.RuntimeInfo, error) {
	binding, err := c.Binding(ctx, botID)
	if err != nil {
		return evidence.RuntimeInfo{}, err
	}
	info := evidence.RuntimeInfo{Kind: "process"}
	if binding.ComputerID == nil {
		return info, nil
	}
	record, err := c.recordOf(ctx, *binding.ComputerID)
	if err != nil {
		return info, err
	}
	info.Kind = record.Config.Kind
	if binding.Computer != nil {
		info.Network = binding.Computer.Network
		info.OS = binding.Computer.OS
		info.Arch = binding.Computer.Arch
		info.Capabilities = map[string]bool{
			"commands":       binding.Computer.Capabilities.Commands,
			"files":          binding.Computer.Capabilities.Files,
			"desktop":        binding.Computer.Capabilities.Desktop,
			"browserService": binding.Services["browser"],
			"desktopService": binding.Services["desktop"],
		}
	}
	target := c.target(*record)
	if docker, ok := target.drv.(*dockerDriver); ok && docker.docker != nil {
		config := docker.docker.Config()
		if controller.UsesKiri(config) {
			info.Kind = "kiri"
		}
		info.Limits = map[string]any{"cpus": config.CPUs, "memoryMiB": config.MemoryMiB, "pids": config.Pids}
		if state, err := docker.inspect(ctx); err == nil && state == "running" {
			if info.Capabilities == nil {
				info.Capabilities = map[string]bool{}
			}
			if runtime, err := docker.docker.Evidence(ctx); err == nil {
				info.ContainerID = runtime.ContainerID
				info.ImageDigest = runtime.ImageDigest
				info.Capabilities["containerInspect"] = true
				info.Capabilities["imageDigest"] = runtime.ImageDigest != ""
			} else {
				info.Capabilities["containerInspect"] = false
				info.Capabilities["imageDigest"] = false
			}
		}
	}
	return info, nil
}
