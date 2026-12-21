package actions

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"tomcat-ops-helper/internal/dbop"
)

func exportPlatformRun(ctx context.Context, op dbop.Op, bizID string) (*os.File, platformDownloadResult, error) {
	var result platformDownloadResult
	// Op.Query takes SQL text. Validate the identifier before constructing any SQL.
	if !platformBizID.MatchString(bizID) {
		return nil, result, fmt.Errorf("platform run export: invalid biz_id")
	}
	session := "'" + bizID + "'"
	const taskColumns = "id,biz_id,staff_key,initiator,task_type,status,error_code,error_msg,attempts,cost_ms,token_in,token_out,create_time,started_at,finished_at"
	tasks, err := queryPlatformRun(ctx, op, "tasks", "SELECT "+taskColumns+
		" FROM agent_task WHERE biz_id="+session+" AND task_type='CHAT' ORDER BY create_time,id")
	if err != nil {
		return nil, result, err
	}
	if len(tasks.Rows) == 0 {
		return nil, result, fmt.Errorf("platform run export: no CHAT runs for this biz_id")
	}
	ids := make([]string, 0, len(tasks.Rows))
	for _, row := range tasks.Rows {
		id, _ := row[0].(string)
		if !platformBizID.MatchString(id) {
			return nil, result, fmt.Errorf("platform run export: invalid task ID returned by database")
		}
		ids = append(ids, "'"+id+"'")
	}

	file, err := os.CreateTemp("", "tomcat-helper-download-*")
	if err != nil {
		return nil, result, fmt.Errorf("platform run export: cannot create temporary file")
	}
	keep := false
	defer func() {
		if !keep {
			discardPlatformFile(file)
		}
	}()
	hash := sha256.New()
	archive := zip.NewWriter(io.MultiWriter(file, hash))
	counts := map[string]int{"tasks": len(tasks.Rows)}
	if err := writePlatformRunRows(archive, "tasks", tasks); err != nil {
		return nil, result, err
	}
	for _, query := range []struct{ name, sql string }{
		{"steps", "SELECT id,task_id,seq,kind,name,status,input_digest,output_digest,error_msg,cost_ms,token_in,token_out,started_at" +
			" FROM agent_task_step WHERE task_id IN (" + strings.Join(ids, ",") + ") ORDER BY task_id,seq,id"},
		{"messages", "SELECT id,session_id,parent_id,msg_role,content,task_id,msg_time" +
			" FROM agent_chat_message WHERE session_id=" + session + " AND msg_role IN ('user','assistant') ORDER BY msg_time,id"},
	} {
		rows, err := queryPlatformRun(ctx, op, query.name, query.sql)
		if err != nil {
			return nil, result, err
		}
		if err := writePlatformRunRows(archive, query.name, rows); err != nil {
			return nil, result, err
		}
		counts[query.name] = len(rows.Rows)
	}
	manifest, err := archive.Create("manifest.json")
	if err != nil {
		return nil, result, fmt.Errorf("platform run export: cannot write manifest")
	}
	if err := json.NewEncoder(manifest).Encode(map[string]any{
		"biz_id": bizID, "source": "helper_esb_database", "exported_at": time.Now().UTC(), "rows": counts,
	}); err != nil {
		return nil, result, fmt.Errorf("platform run export: cannot write manifest")
	}
	if err := archive.Close(); err != nil {
		return nil, result, fmt.Errorf("platform run export: cannot finish ZIP")
	}
	info, err := file.Stat()
	if err != nil || info.Size() > platformDownloadLimit {
		return nil, result, fmt.Errorf("platform run export: cannot read ZIP size or size exceeds 256 MiB")
	}
	size := info.Size()
	keep = true
	return file, platformDownloadResult{
		Name: "run-" + bizID + ".zip", ContentType: "application/zip",
		Bytes: &size, SHA256: hex.EncodeToString(hash.Sum(nil)), Source: "helper_esb_database",
	}, nil
}

func queryPlatformRun(ctx context.Context, op dbop.Op, name, sql string) (dbop.QueryResult, error) {
	rows, err := op.Query(ctx, sql, dbop.MaxRowsCap)
	if err != nil {
		return rows, fmt.Errorf("platform run export: cannot query %s from the configured platform database", name)
	}
	if rows.Truncated {
		return rows, fmt.Errorf("platform run export: %s exceed the %d-row limit", name, dbop.MaxRowsCap)
	}
	return rows, nil
}

func writePlatformRunRows(archive *zip.Writer, name string, data dbop.QueryResult) error {
	entry, err := archive.Create(name + ".jsonl")
	if err != nil {
		return fmt.Errorf("platform run export: cannot create %s in ZIP", name)
	}
	encode := json.NewEncoder(entry)
	for _, values := range data.Rows {
		row := make(map[string]any, len(data.Columns))
		for i, column := range data.Columns {
			row[column.Name] = values[i]
		}
		if err := encode.Encode(row); err != nil {
			return fmt.Errorf("platform run export: cannot write %s to ZIP", name)
		}
	}
	return nil
}
