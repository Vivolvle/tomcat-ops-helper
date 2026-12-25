package actions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"tomcat-ops-helper/internal/dbop"
)

var platformArtifactStorageKey = regexp.MustCompile(`^agent-artifact/[0-9]{6}/a_[a-z0-9]{16}(\.[a-z0-9]{1,8})?$`)

func (r *Registry) stagePlatformArtifact(ctx context.Context, op dbop.Op, uploadRoot, key, workDir, ticket, ciphertext string) (*os.File, platformDownloadResult, error) {
	var result platformDownloadResult
	if !platformArtifactKey.MatchString(key) {
		return nil, result, fmt.Errorf("platform attachment: invalid artifact_key")
	}
	rows, err := op.Query(ctx, "SELECT artifact_key,name,content_type,size_bytes,storage_key,producer_tool,CASE WHEN expires_at>CURRENT_TIMESTAMP THEN 1 WHEN expires_at<=CURRENT_TIMESTAMP THEN 0 ELSE -1 END FROM agent_artifact"+
		" WHERE artifact_key='"+key+"' AND kind IN ('FILE','IMAGE')"+
		" AND source_key IS NULL AND (producer_tool IS NULL OR producer_tool NOT LIKE 'workspace.chat.snapshot.%')", 2)
	if err != nil {
		return nil, result, fmt.Errorf("platform attachment: cannot query the platform attachment index")
	}
	if rows.Truncated || len(rows.Rows) != 1 || len(rows.Rows[0]) != 7 {
		return nil, result, fmt.Errorf("platform attachment: original unavailable")
	}
	row := rows.Rows[0]
	recordKey, _ := row[0].(string)
	storageKey, _ := row[4].(string)
	if recordKey != key || !platformArtifactStorageKey.MatchString(storageKey) ||
		strings.TrimSuffix(path.Base(storageKey), path.Ext(storageKey)) != key {
		return nil, result, fmt.Errorf("platform attachment: invalid original storage key")
	}
	switch fmt.Sprint(row[6]) {
	case "0":
		return nil, result, fmt.Errorf("platform attachment: original expired")
	case "1":
	default:
		return nil, result, fmt.Errorf("platform attachment: original unavailable")
	}
	sizeText, _ := row[3].(string)
	size, err := strconv.ParseInt(sizeText, 10, 64)
	if err != nil || size < 0 || size > platformDownloadLimit {
		return nil, result, fmt.Errorf("platform attachment: invalid size or exceeds 256 MiB")
	}

	var original *os.File
	if ticket == "" {
		original, err = openPlatformArtifact(uploadRoot, storageKey, size)
		if errors.Is(err, os.ErrPermission) && runtime.GOOS == "linux" && r.executor != nil {
			challenge, err := r.executor.NewArtifactSudoChallenge(uploadRoot, storageKey, workDir, size)
			if err != nil {
				return nil, result, err
			}
			return nil, platformDownloadResult{
				Status: "sudo_required", ReceiveHelp: platformDownloadSudoHelp, SudoChallenge: &challenge,
			}, nil
		}
		if errors.Is(err, os.ErrNotExist) {
			return nil, result, fmt.Errorf("platform attachment: original file missing")
		}
		if errors.Is(err, os.ErrPermission) {
			return nil, result, fmt.Errorf("platform attachment: read permission denied")
		}
		if err != nil {
			return nil, result, err
		}
		defer original.Close()
	}
	file, err := os.CreateTemp("", "tomcat-helper-download-*")
	if err != nil {
		return nil, result, fmt.Errorf("platform attachment: cannot create temporary file")
	}
	hash := sha256.New()
	dest := io.MultiWriter(file, hash)
	if original == nil {
		err = r.executor.ReadArtifactSudo(ctx, uploadRoot, storageKey, workDir, size, ticket, ciphertext, dest)
	} else {
		var n int64
		n, err = io.Copy(dest, io.LimitReader(original, size+1))
		if err != nil || n != size {
			err = fmt.Errorf("platform attachment: transfer incomplete or size mismatch")
		}
	}
	if err != nil {
		discardPlatformFile(file)
		return nil, result, err
	}
	name, _ := row[1].(string)
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "." || name == "/" || name == ".." || strings.ContainsFunc(name, func(c rune) bool { return c < 32 || c == 127 }) {
		name = path.Base(storageKey)
	}
	rawType, _ := row[2].(string)
	contentType, _, err := mime.ParseMediaType(rawType)
	if err != nil {
		contentType = "application/octet-stream"
	}
	source := "unknown"
	switch row[5] {
	case "upload":
		source = "input"
	case "sandbox.deliver_artifact", "sandbox.deliver_artifact.work":
		source = "delivery"
	}
	return file, platformDownloadResult{
		Name: name, ContentType: contentType, Bytes: &size, SHA256: hex.EncodeToString(hash.Sum(nil)), Source: source,
	}, nil
}

func openPlatformArtifact(uploadRoot, storageKey string, size int64) (*os.File, error) {
	root, err := os.OpenRoot(uploadRoot)
	if err != nil {
		return nil, fmt.Errorf("platform attachment: upload directory unavailable: %w", err)
	}
	defer root.Close()
	attachmentRoot, err := root.OpenRoot("agent-artifact")
	if err != nil {
		return nil, fmt.Errorf("platform attachment: attachment directory unavailable: %w", err)
	}
	defer attachmentRoot.Close()
	relative := filepath.FromSlash(strings.TrimPrefix(storageKey, "agent-artifact/"))
	info, err := attachmentRoot.Stat(relative)
	if err != nil {
		return nil, fmt.Errorf("platform attachment: original missing or unreadable: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("platform attachment: original is not a regular file")
	}
	if info.Size() != size {
		return nil, fmt.Errorf("platform attachment: original size differs from attachment index")
	}
	return attachmentRoot.Open(relative)
}
