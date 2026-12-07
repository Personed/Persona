package pi

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// alive reports whether pid is a running process.
func alive(pid int) bool {
	const queryLimitedInformation = 0x1000
	handle, err := syscall.OpenProcess(queryLimitedInformation, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(handle)
	var code uint32
	if syscall.GetExitCodeProcess(handle, &code) != nil {
		return false
	}
	const stillActive = 259
	return code == stillActive
}

func TestPiInvocationRewritesNpmShimToNodeEntry(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "node_modules", ".bin")
	entry := filepath.Join(root, "node_modules", "@earendil-works", "pi-coding-agent", "dist", "bundle", "cli.js")
	if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entry, []byte("// pi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(bin, "pi.CMD")
	if err := os.WriteFile(shim, []byte("@echo off\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	nodeBin := filepath.Join(root, "node")
	if err := os.MkdirAll(nodeBin, 0o755); err != nil {
		t.Fatal(err)
	}
	node := filepath.Join(nodeBin, "node.exe")
	if err := os.WriteFile(node, []byte{}, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", nodeBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	path, args := piInvocation(shim, []string{"--version"})
	if path != node {
		t.Fatalf("path = %q, want %q", path, node)
	}
	if len(args) != 2 || args[0] != entry || args[1] != "--version" {
		t.Fatalf("args = %#v", args)
	}
}
