package actions

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"tomcat-ops-helper/internal/config"
	"tomcat-ops-helper/internal/dbop"
)

func TestPlatformRunExportByBizID(t *testing.T) {
	const bizID = "123456789"
	db := &dbop.FakeOp{QueryHandler: func(_ context.Context, sql string, _ int) (dbop.QueryResult, error) {
		switch {
		case strings.Contains(sql, "FROM agent_task WHERE biz_id='"+bizID+"' AND task_type='CHAT'"):
			return dbRows([]string{"id", "initiator"}, "111", "first-user", "222", "other-user"), nil
		case strings.Contains(sql, "FROM agent_task_step WHERE task_id IN ('111','222')"):
			return dbRows([]string{"task_id", "kind"}, "222", "TOOL"), nil
		case strings.Contains(sql, "FROM agent_chat_message WHERE session_id='"+bizID+"'"):
			return dbRows([]string{"msg_role", "content"}, "user", "question", "assistant", "answer"), nil
		default:
			return dbop.QueryResult{}, fmt.Errorf("unexpected SQL: %s", sql)
		}
	}}
	reg := NewRegistry(&config.HelperConfig{}, nil).WithDB("esb_db_operator", db)
	defer reg.ClosePlatformDownloads()
	args := map[string]string{"biz_id": bizID}
	result := awaitPlatformDownload(t, reg, "platform_diagnostic_export", args)
	if result.Status != "ready" || result.Source != "helper_esb_database" {
		t.Fatalf("unexpected export status: %+v", result)
	}
	data := downloadThroughDispatch(t, reg, result)
	zipped, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for name, expected := range map[string][]string{
		"tasks.jsonl":    {"first-user", "other-user"},
		"steps.jsonl":    {"TOOL"},
		"messages.jsonl": {"question", "answer"},
		"manifest.json":  {bizID, `"tasks":2`, `"steps":1`, `"messages":2`},
	} {
		f, err := zipped.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, token := range expected {
			if !strings.Contains(string(content), token) {
				t.Fatalf("%s missing expected content %q", name, token)
			}
		}
	}
	if db.QueryCount != 3 || db.ExecCount != 0 {
		t.Fatal("export should issue exactly three SELECTs")
	}
	if _, err := reg.Dispatch(t.Context(), "platform_diagnostic_export", mustMarshal(map[string]string{"biz_id": "123'; bad"})); err == nil {
		t.Fatal("invalid ID accepted")
	}
}

func TestPlatformArtifactDownloadByKey(t *testing.T) {
	const key = "a_1234567890abcdef"
	const storage = "agent-artifact/202612/" + key + ".bin"
	original := bytes.Repeat([]byte{0, 255, 17, 10}, platformChunkSize/4+1)
	for _, tc := range []struct {
		name, producer, source, storageKey, failure string
		writeFile, shortFile                        bool
	}{
		{name: "input", producer: "upload", source: "input", writeFile: true, storageKey: storage},
		{name: "delivery", producer: "sandbox.deliver_artifact.work", source: "delivery", writeFile: true, storageKey: storage},
		{name: "unknown", producer: "other-tool", source: "unknown", writeFile: true, storageKey: storage},
		{name: "expired", storageKey: storage, failure: "original expired"},
		{name: "missing", storageKey: storage, failure: "original file missing"},
		{name: "wrong size", writeFile: true, shortFile: true, storageKey: storage, failure: "size differs"},
		{name: "unrelated storage key", storageKey: "agent-artifact/202612/a_1111111111111111.bin", failure: "invalid original storage key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			location := filepath.Join(root, filepath.FromSlash(storage))
			if err := os.MkdirAll(filepath.Dir(location), 0o700); err != nil {
				t.Fatal(err)
			}
			if tc.writeFile {
				data := original
				if tc.shortFile {
					data = data[:20]
				}
				if err := os.WriteFile(location, data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			db := &dbop.FakeOp{QueryHandler: func(_ context.Context, sql string, _ int) (dbop.QueryResult, error) {
				if !strings.Contains(sql, "artifact_key='"+key+"' AND kind") {
					t.Errorf("unscoped artifact query: %s", sql)
				}
				if tc.storageKey == "" {
					return dbop.QueryResult{}, nil
				}
				return dbop.QueryResult{Rows: [][]any{
					{key, "原件.bin", "application/octet-stream", strconv.Itoa(len(original)), tc.storageKey, tc.producer, map[bool]string{true: "0", false: "1"}[tc.name == "expired"]},
				}}, nil
			}}
			reg := NewRegistry(&config.HelperConfig{ArtifactUploadRoot: root, AllowedDirs: []string{root}}, nil).
				WithDB("esb_db_operator", db)
			defer reg.ClosePlatformDownloads()
			result := awaitPlatformDownload(t, reg, "platform_artifact_download", map[string]string{"artifact_key": key})
			if tc.failure != "" {
				if result.Status != "failed" || !strings.Contains(result.Error, tc.failure) || result.Bytes != nil {
					t.Fatalf("unexpected failure: %+v", result)
				}
				return
			}
			if result.Status != "ready" || result.Source != tc.source || result.Name != "原件.bin" || result.ReceiveHelp != "" {
				t.Fatalf("unexpected attachment status: %+v", result)
			}
			if !bytes.Equal(downloadThroughDispatch(t, reg, result), original) {
				t.Fatal("download differs from original")
			}
		})
	}
}

func dbRows(columns []string, values ...any) dbop.QueryResult {
	data := dbop.QueryResult{}
	for _, column := range columns {
		data.Columns = append(data.Columns, dbop.QueryColumn{Name: column})
	}
	for len(values) > 0 {
		data.Rows = append(data.Rows, values[:len(columns)])
		values = values[len(columns):]
	}
	return data
}

func awaitPlatformDownload(t *testing.T, r *Registry, action string, args any) platformDownloadResult {
	t.Helper()
	var initial platformDownloadResult
	dispatchPlatformTest(t, r, action, args, &initial)
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		var result platformDownloadResult
		dispatchPlatformTest(t, r, "platform_download_status", map[string]string{"handle": initial.Handle}, &result)
		if result.Status != "running" {
			return result
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("download timed out")
	return platformDownloadResult{}
}

func downloadThroughDispatch(t *testing.T, r *Registry, result platformDownloadResult) []byte {
	t.Helper()
	if result.Bytes == nil {
		t.Fatal("missing size")
	}
	var data []byte
	for int64(len(data)) < *result.Bytes {
		var chunk struct {
			Offset int
			Data   []byte
		}
		dispatchPlatformTest(t, r, "platform_download_chunk", map[string]any{"handle": result.Handle, "offset": len(data)}, &chunk)
		if chunk.Offset != len(data) || len(chunk.Data) == 0 || len(chunk.Data) > platformChunkSize {
			t.Fatal("invalid chunk")
		}
		data = append(data, chunk.Data...)
	}
	sum := sha256.Sum256(data)
	if int64(len(data)) != *result.Bytes || hex.EncodeToString(sum[:]) != result.SHA256 {
		t.Fatal("size or checksum mismatch")
	}
	var closed map[string]bool
	dispatchPlatformTest(t, r, "platform_download_close", map[string]string{"handle": result.Handle}, &closed)
	if !closed["closed"] {
		t.Fatal("download handle remained active")
	}
	return data
}

func dispatchPlatformTest(t *testing.T, r *Registry, action string, args, out any) {
	t.Helper()
	data, err := r.Dispatch(t.Context(), action, mustMarshal(args))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatal(err)
	}
}
