package main

import (
	"os"
	"regexp"
	"testing"
)

// TestSidecarImages checks that both compose examples pin the same
// Tailscale image: Dependabot bumps only compose.example.yml.
func TestSidecarImages(t *testing.T) {
	image := regexp.MustCompile(`(?m)^\s*image: (tailscale/tailscale:\S+@sha256:[0-9a-f]{64})\s*$`)
	pin := func(name string) string {
		t.Helper()
		src, err := os.ReadFile("../../" + name)
		if err != nil {
			t.Fatal(err)
		}
		m := image.FindAllSubmatch(src, -1)
		if len(m) != 1 {
			t.Fatalf("%s pins %d Tailscale images by tag and digest, want 1", name, len(m))
		}
		return string(m[0][1])
	}
	app, mcp := pin("compose.example.yml"), pin("compose.mcp.example.yml")
	if app != mcp {
		t.Errorf("the Tailscale images differ; give both files the newer one:\ncompose.example.yml:     %s\ncompose.mcp.example.yml: %s", app, mcp)
	}
}
