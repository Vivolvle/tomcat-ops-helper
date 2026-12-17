package actions

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tomcat-ops-helper/internal/config"
	"tomcat-ops-helper/internal/execshell"
)

func TestLinuxService(t *testing.T) {
	home := t.TempDir()
	cfg := &config.HelperConfig{TomcatHome: home, AllowedDirs: []string{home}, ServiceName: "tomcat; false", CommandTimeout: 10 * time.Second, MaxOutputSize: 4096}
	r := NewRegistry(cfg, execshell.NewExecutor(cfg))
	ctx := context.Background()
	if _, err := r.Dispatch(ctx, "stop_service", nil); err == nil || !strings.Contains(err.Error(), "invalid service_name") {
		t.Fatalf("invalid unit: %v", err)
	}
	if err := os.Mkdir(filepath.Join(home, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Dispatch(ctx, "regen_service", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "bin", "service.sh")); err != nil {
		t.Fatal(err)
	}
	if !matchesBase(JavaProcess{Cmdline: "java -Dcatalina.base=/app org.apache.catalina.startup.Bootstrap start"}, "/app") || matchesBase(JavaProcess{Cmdline: "java -Dcatalina.base=/app2 org.apache.catalina.startup.Bootstrap start"}, "/app") {
		t.Fatal("incorrect target")
	}
	// Exercise the real shell and state transitions without touching system services.
	t.Setenv("PATH", home+":"+os.Getenv("PATH"))
	cfg.ServiceName = "tomcat-test"
	if err := os.WriteFile(filepath.Join(home, "systemctl"), []byte(`#!/bin/sh
case "$2" in
 show) echo LoadState=loaded; echo ActiveState=$(cat state);;
 stop) echo inactive > state;;
 start) echo active > state;;
 *) exit 2;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	for file, value := range map[string]string{"state": "active", "new.jar": "new", "old.jar": "old"} {
		if err := os.WriteFile(filepath.Join(home, file), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := r.Dispatch(ctx, "deploy", mustMarshal(map[string]string{"src": filepath.Join(home, "new.jar"), "dest": filepath.Join(home, "old.jar")}))
	if err != nil || !strings.Contains(string(raw), "RUNNING") {
		t.Fatalf("%s %v", raw, err)
	}
	for file, want := range map[string]string{"old.jar": "new", "old.jar.bak": "old"} {
		b, err := os.ReadFile(filepath.Join(home, file))
		if err != nil || string(b) != want {
			t.Fatalf("%s %s %v", file, b, err)
		}
	}
}
