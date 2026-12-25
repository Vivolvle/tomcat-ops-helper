package actions

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tomcat-ops-helper/internal/config"
	"tomcat-ops-helper/internal/dbop"
	"tomcat-ops-helper/internal/execshell"
)

func TestUnreadableArtifactOffersScopedSudo(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission denial requires a non-root test process")
	}
	const key = "a_1234567890abcdef"
	work := t.TempDir()
	blocked := filepath.Join(work, "blocked")
	if err := os.Mkdir(blocked, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(blocked, 0o700)
	configPath := filepath.Join(work, "config.json")
	if err := os.WriteFile(configPath, mustMarshal(map[string]any{
		"server_url": "ws://127.0.0.1:8444/ws", "token": "fixture-token",
		"tomcat_home": work, "jdk_home": work, "log_dir": work, "allowed_dirs": []string{work},
		"artifact_upload_root": filepath.Join(blocked, "upload"),
	}), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadHelper(configPath)
	if err != nil {
		t.Fatal(err)
	}
	db := &dbop.FakeOp{QueryHandler: func(context.Context, string, int) (dbop.QueryResult, error) {
		return dbop.QueryResult{Rows: [][]any{{key, "original.bin", "application/octet-stream", "1", "agent-artifact/202612/" + key + ".bin", "upload", "1"}}}, nil
	}}
	reg := NewRegistry(cfg, execshell.NewExecutor(cfg)).WithDB("esb_db_operator", db)
	defer reg.ClosePlatformDownloads()
	result := awaitPlatformDownload(t, reg, "platform_artifact_download", map[string]string{"artifact_key": key})
	if result.Status != "sudo_required" || result.SudoChallenge == nil ||
		result.SudoChallenge.Ticket == "" || result.SudoChallenge.PublicKey == "" {
		t.Fatalf("permission denial did not yield a scoped challenge: %+v", result)
	}
	const command = `.\deploy\receive-platform-download.ps1 -ClientId '<helper-id>' -ArtifactKey '<original-artifact-key>' -SudoCredentialFile '<local-credential-file>' -OutputPath '<local-output-path>'`
	for _, part := range []string{command, "PowerShell 7", "Add -LastLine", "Omit -Handle"} {
		if !strings.Contains(result.ReceiveHelp, part) {
			t.Errorf("sudo_required receive_help is missing %q: %q", part, result.ReceiveHelp)
		}
	}
}

func TestListLogsPermissionGuidance(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires non-root")
	}
	cfg := mustCfg(t)
	cfg.LogDir = filepath.Join(filepath.Dir(cfg.LogDir), "logs'2026")
	if err := os.Mkdir(cfg.LogDir, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(cfg.LogDir, 0700)
	reg := NewRegistry(cfg, execshell.NewExecutor(cfg))
	raw, err := reg.Dispatch(context.Background(), "list_logs", mustMarshal(map[string]any{}))
	if err != nil || !strings.Contains(string(raw), "EACCES") || !strings.Contains(string(raw), "invoke-sudo.ps1") || !strings.Contains(string(raw), "logs''2026") {
		t.Fatalf("guidance: %s %v", raw, err)
	}
}
