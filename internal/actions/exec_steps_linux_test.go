package actions

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tomcat-ops-helper/internal/config"
	"tomcat-ops-helper/internal/execshell"
)

func TestLinuxExecSteps(t *testing.T) {
	home := t.TempDir()
	cfg := &config.HelperConfig{
		TomcatHome: home, AllowedDirs: []string{home},
		CommandTimeout: 5 * time.Second, MaxOutputSize: 8,
	}
	r := NewRegistry(cfg, execshell.NewExecutor(cfg))
	ctx := context.Background()
	raw, err := r.Dispatch(ctx, "exec", []byte(`{"cmd":"false; true"}`))
	if err != nil || !strings.Contains(string(raw), `"exit_code":0`) {
		t.Fatalf("legacy shell exit status: %s %v", raw, err)
	}

	raw, err = r.Dispatch(ctx, "exec", []byte(`{"async":false,"steps":[
		{"name":"ok","cmd":"printf 'sensitive output'"},
		{"name":"failure","cmd":"exit 7"},
		{"name":"skipped","cmd":"touch unexpected"}
	]}`))
	var status TaskStatusData
	if err != nil || json.Unmarshal(raw, &status) != nil || !status.Done || status.Exec == nil || len(status.Exec.Steps) != 3 {
		t.Fatalf("step results: %s %v", raw, err)
	}
	steps := status.Exec.Steps
	if steps[0].Status != "succeeded" || !steps[0].Truncated || steps[0].OutputBytes != 16 || strings.Contains(string(raw), "sensitive") ||
		steps[1].Status != "failed" || steps[1].ExitCode == nil || *steps[1].ExitCode != 7 || steps[2].Status != "skipped" {
		t.Fatalf("unexpected results: %s", raw)
	}
	if _, err := os.Stat(filepath.Join(home, "unexpected")); !os.IsNotExist(err) {
		t.Fatalf("skipped step ran: %v", err)
	}
	raw, err = r.Dispatch(ctx, "task_status", mustMarshal(map[string]any{"task_id": status.TaskID, "offset": 1, "limit": 1}))
	if err != nil || !strings.Contains(string(raw), `"next_offset":2`) || strings.Contains(string(raw), `"name":"ok"`) {
		t.Fatalf("page: %s %v", raw, err)
	}

	raw, err = r.Dispatch(ctx, "exec", []byte(`{"steps":[
		{"name":"timeout","cmd":"(sleep 2; touch escaped) & wait","timeout":1},
		{"name":"skipped","cmd":"touch unexpected"}
	]}`))
	var accepted struct {
		TaskID string `json:"task_id"`
	}
	if err != nil || json.Unmarshal(raw, &accepted) != nil || accepted.TaskID == "" {
		t.Fatalf("task acceptance: %s %v", raw, err)
	}
	task := r.tasks.get(accepted.TaskID)
	select {
	case <-task.doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("exec task did not finish")
	}
	result, _, _ := task.snapshot()
	if result.ExecSteps[0].Status != "timed_out" || result.ExecSteps[1].Status != "skipped" {
		t.Fatalf("unexpected timeout results: %+v", result.ExecSteps)
	}
	time.Sleep(1200 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(home, "escaped")); !os.IsNotExist(err) {
		t.Fatalf("timed-out step left a running process: %v", err)
	}
}
