package config

import "testing"

func TestWorkspaceImageRefUsesLocalRegistryByDefault(t *testing.T) {
	withImagePrefix(t, "")
	withImageTag(t, "v1.2.3")

	configuration := Configuration{RegistryHost: "localhost:5000"}

	if got := configuration.WorkspaceImageRef(); got != "localhost:5000/unitman/workspace:v1.2.3" {
		t.Fatalf("WorkspaceImageRef = %q", got)
	}

	if got := configuration.WorkspaceIdeImageRef(); got != "localhost:5000/unitman/workspace-ide:v1.2.3" {
		t.Fatalf("WorkspaceIdeImageRef = %q", got)
	}
}

func TestWorkspaceImageRefUsesImagePrefixForDirectPull(t *testing.T) {
	withImagePrefix(t, "ghcr.io/acme/")
	withImageTag(t, "v1.2.3")

	configuration := Configuration{RegistryHost: "localhost:5000"}

	if got := configuration.WorkspaceImageRef(); got != "ghcr.io/acme/unitman-workspace:v1.2.3" {
		t.Fatalf("WorkspaceImageRef = %q", got)
	}

	if got := configuration.WorkspaceIdeImageRef(); got != "ghcr.io/acme/unitman-workspace-ide:v1.2.3" {
		t.Fatalf("WorkspaceIdeImageRef = %q", got)
	}
}

func TestWorkspaceImageRefFallsBackToBuildVersion(t *testing.T) {
	withImagePrefix(t, "ghcr.io/acme")
	withImageTag(t, "")

	previousVersion := BuildVersion
	BuildVersion = "dev"
	t.Cleanup(func() { BuildVersion = previousVersion })

	configuration := Configuration{}

	if got := configuration.WorkspaceImageRef(); got != "ghcr.io/acme/unitman-workspace:dev" {
		t.Fatalf("WorkspaceImageRef = %q", got)
	}
}

func withImagePrefix(t *testing.T, value string) {
	t.Helper()
	previous := ImagePrefix
	ImagePrefix = value
	t.Cleanup(func() { ImagePrefix = previous })
}

func withImageTag(t *testing.T, value string) {
	t.Helper()
	previous := UnitImageTag
	UnitImageTag = value
	t.Cleanup(func() { UnitImageTag = previous })
}
