package actions

import (
	"context"
	"runtime"
	"strings"
	"testing"

	"tomcat-ops-helper/internal/config"
)

func TestProtectedReleaseDispatch(t *testing.T) {
	registry := NewRegistry(&config.HelperConfig{}, nil)
	ctx := context.Background()
	for _, input := range []string{
		`{"version":"../test"}`,
		`{"version":"-test"}`,
		`{"version":"a\nb"}`,
		`{"version":"v1","src":"/tmp/app.jar"}`,
		`{"version":"v1","password":"invalid"}`,
		`{"version":null}`,
	} {
		if _, err := registry.Dispatch(ctx, "deploy", []byte(input)); err == nil || !strings.Contains(err.Error(), "send only version") {
			t.Fatalf("release input %s was not rejected: %v", input, err)
		}
	}
	if _, err := registry.Dispatch(ctx, "deploy", []byte(`{"version":"v1"}`)); err == nil || !strings.Contains(err.Error(), "administrator-configured") {
		t.Fatalf("missing publisher: %v", err)
	}
	registry.cfg.LinuxReleaseProgram = "/usr/local/sbin/example-app-release"
	for _, tool := range registry.Tools() {
		if tool.Name == "deploy" && strings.Contains(string(tool.InputSchema), `"version"`) != (runtime.GOOS == "linux") {
			t.Fatalf("unexpected deploy schema on %s: %s", runtime.GOOS, tool.InputSchema)
		}
	}
	if runtime.GOOS == "linux" {
		if _, err := registry.Dispatch(ctx, "deploy", []byte(`{}`)); err == nil || !strings.Contains(err.Error(), "provide both src and dest") {
			t.Fatalf("incomplete request: %v", err)
		}
	}
}
