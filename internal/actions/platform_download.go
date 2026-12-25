package actions

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"tomcat-ops-helper/internal/execshell"
)

const (
	platformDownloadLimit = 256 << 20
	platformChunkSize     = 256 << 10
	platformDownloadSlots = 8
	platformDownloadTTL   = 15 * time.Minute

	platformDownloadReadyHelp = `For ready downloads, run locally in PowerShell 7 from the Helper Client repository: .\deploy\receive-platform-download.ps1 -ClientId '<helper-id>' -Handle '<handle>' -OutputPath '<local-output-path>'.`
	platformDownloadSudoHelp  = `For sudo_required, run locally in PowerShell 7 from the Helper Client repository: .\deploy\receive-platform-download.ps1 -ClientId '<helper-id>' -ArtifactKey '<original-artifact-key>' -SudoCredentialFile '<local-credential-file>' -OutputPath '<local-output-path>'. Omit -Handle. By default the script reads a labeled password entry. For .env use -CredentialKey KEY. Add -LastLine if the password is the last nonempty line. The script reads and encrypts the credential locally for a fresh single-use ticket. Keep the credential out of MCP arguments and chat.`
)

var (
	platformBizID       = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
	platformArtifactKey = regexp.MustCompile(`^a_[a-z0-9]{16}$`)
)

func platformDownloadTool(name, key, description string) Tool {
	properties := map[string]any{key: map[string]string{"type": "string"}}
	if key == "artifact_key" {
		properties["sudo_ticket"] = map[string]string{"type": "string", "description": "Single-use ticket returned when the attachment requires sudo."}
		properties["sudo_ciphertext"] = map[string]string{"type": "string", "description": "Encrypted sudo credential from the operator. Use the local receive script."}
	}
	return Tool{Name: name, Description: description, InputSchema: mustMarshal(map[string]any{
		"type": "object", "required": []string{key}, "additionalProperties": false,
		"properties": properties,
	})}
}

type platformDownloadResult struct {
	Handle        string                   `json:"handle"`
	Status        string                   `json:"status"`
	Error         string                   `json:"error,omitempty"`
	ReceiveHelp   string                   `json:"receive_help,omitempty"`
	Name          string                   `json:"file_name,omitempty"`
	ContentType   string                   `json:"content_type,omitempty"`
	Bytes         *int64                   `json:"bytes,omitempty"`
	SHA256        string                   `json:"sha256,omitempty"`
	Source        string                   `json:"source,omitempty"`
	ExpiresAt     *time.Time               `json:"expires_at,omitempty"`
	SudoChallenge *execshell.SudoChallenge `json:"sudo_challenge,omitempty"`
}

type platformDownload struct {
	platformDownloadResult
	file *os.File
}

type platformDownloads struct {
	mu      sync.Mutex
	jobs    map[string]*platformDownload
	workers sync.WaitGroup
	closed  bool
}

func (r *Registry) startPlatformDownload(ctx context.Context, name string, raw json.RawMessage) (json.RawMessage, error) {
	var p map[string]string
	if json.Unmarshal(raw, &p) != nil {
		return nil, fmt.Errorf("platform download: invalid parameters")
	}
	diagnostic := name == "platform_diagnostic_export"
	if diagnostic && (len(p) != 1 || !platformBizID.MatchString(p["biz_id"])) {
		return nil, fmt.Errorf("platform run export: invalid biz_id")
	}
	if !diagnostic && !platformArtifactKey.MatchString(p["artifact_key"]) {
		return nil, fmt.Errorf("platform attachment: invalid artifact_key")
	}
	for key := range p {
		switch key {
		case "biz_id", "artifact_key", "sudo_ticket", "sudo_ciphertext":
		default:
			return nil, fmt.Errorf("platform download: unexpected parameter")
		}
	}
	ticket, ciphertext := p["sudo_ticket"], p["sudo_ciphertext"]
	if !diagnostic && (p["biz_id"] != "" || (ticket == "") != (ciphertext == "") || (ticket != "" && r.executor == nil)) {
		return nil, fmt.Errorf("platform attachment: use only artifact_key and the matching sudo ticket and ciphertext")
	}
	r.reloadMu.Lock()
	op := r.dbops["esb_db_operator"]
	var root string
	var rootErr error
	var workDir string
	if r.cfg != nil {
		root = r.cfg.ArtifactUploadRoot
		if !diagnostic && root != "" {
			workDir, _ = r.resolveWorkDir("")
			var resolved string
			resolved, rootErr = filepath.EvalSymlinks(root)
			if rootErr == nil && !r.cfg.IsAllowedWorkDir(root) {
				rootErr = fmt.Errorf("resolved artifact_upload_root outside allowed_dirs")
			}
			if rootErr == nil && resolved != root && !r.cfg.IsAllowedWorkDir(resolved) {
				rootErr = fmt.Errorf("resolved artifact_upload_root outside allowed_dirs")
			}
			if rootErr == nil {
				root = resolved
			} else if errors.Is(rootErr, os.ErrPermission) && r.cfg.IsAllowedWorkDir(root) {
				// Linux sudo reopens every component without following links.
				rootErr = nil
			}
		}
	}
	r.reloadMu.Unlock()
	if op == nil {
		return nil, fmt.Errorf("platform download: configure the platform database as the helper's ESB connector")
	}
	if diagnostic {
		return r.startDownload(ctx, func(work context.Context) (*os.File, platformDownloadResult, error) {
			return exportPlatformRun(work, op, p["biz_id"])
		})
	}
	if rootErr != nil {
		return nil, fmt.Errorf("platform attachment: cannot use artifact_upload_root; check directory and allowed_dirs")
	}
	if root == "" {
		return nil, fmt.Errorf("platform attachment: configure artifact_upload_root for the platform's local attachment storage")
	}
	return r.startDownload(ctx, func(work context.Context) (*os.File, platformDownloadResult, error) {
		return r.stagePlatformArtifact(work, op, root, p["artifact_key"], workDir, ticket, ciphertext)
	})
}

func (r *Registry) startDownload(ctx context.Context, fetch func(context.Context) (*os.File, platformDownloadResult, error)) (json.RawMessage, error) {
	d := &r.downloads
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, fmt.Errorf("platform download: helper is shutting down")
	}
	d.prune(time.Now())
	if len(d.jobs) >= platformDownloadSlots {
		d.mu.Unlock()
		return nil, fmt.Errorf("platform download: all download slots are in use")
	}
	initial := platformDownloadResult{Handle: rand.Text(), Status: "running"}
	job := &platformDownload{platformDownloadResult: initial}
	if d.jobs == nil {
		d.jobs = make(map[string]*platformDownload)
	}
	d.jobs[initial.Handle] = job
	d.workers.Add(1)
	d.mu.Unlock()
	go func() {
		defer d.workers.Done()
		work, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		file, result, err := fetch(work)
		d.mu.Lock()
		defer d.mu.Unlock()
		expires := time.Now().UTC().Add(platformDownloadTTL)
		if err != nil {
			result = platformDownloadResult{Status: "failed", Error: err.Error()}
		} else if result.Status == "sudo_required" {
			expires = time.Now().UTC().Add(2 * time.Minute)
		} else {
			result.Status = "ready"
		}
		result.Handle, result.ExpiresAt = initial.Handle, &expires
		job.platformDownloadResult, job.file = result, file
	}()
	return mustMarshal(initial), nil
}

func (r *Registry) platformDownloadAction(action string, raw json.RawMessage) (json.RawMessage, error) {
	var p struct {
		Handle string `json:"handle"`
		Offset int64  `json:"offset"`
	}
	if json.Unmarshal(raw, &p) != nil || p.Handle == "" || p.Offset < 0 {
		return nil, fmt.Errorf("platform download: invalid handle or offset")
	}
	d := &r.downloads
	d.mu.Lock()
	defer d.mu.Unlock()
	d.prune(time.Now())
	job := d.jobs[p.Handle]
	if job == nil {
		return nil, fmt.Errorf("platform download: unknown or expired handle")
	}
	if action == "platform_download_status" {
		return mustMarshal(job.platformDownloadResult), nil
	}
	if job.Status == "running" {
		return nil, fmt.Errorf("platform download: still running")
	}
	if action == "platform_download_close" {
		d.remove(p.Handle, job)
		return mustMarshal(map[string]bool{"closed": true}), nil
	}
	if job.Status != "ready" || p.Offset > *job.Bytes {
		return nil, fmt.Errorf("platform download: download is not ready or offset is out of range")
	}
	data := make([]byte, min(platformChunkSize, *job.Bytes-p.Offset))
	if _, err := job.file.ReadAt(data, p.Offset); err != nil {
		return nil, fmt.Errorf("platform download: cannot read the staged file")
	}
	return mustMarshal(struct {
		Offset int64  `json:"offset"`
		Data   []byte `json:"data"`
	}{p.Offset, data}), nil
}

func (r *Registry) CleanupPlatformDownloads() {
	d := &r.downloads
	d.mu.Lock()
	defer d.mu.Unlock()
	d.prune(time.Now())
}

// ClosePlatformDownloads is called after the helper context has been canceled.
func (r *Registry) ClosePlatformDownloads() {
	d := &r.downloads
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	d.workers.Wait()
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, job := range d.jobs {
		d.remove(id, job)
	}
}

func (d *platformDownloads) prune(now time.Time) {
	for id, job := range d.jobs {
		if job.ExpiresAt != nil && !now.Before(*job.ExpiresAt) {
			d.remove(id, job)
		}
	}
}

func (d *platformDownloads) remove(id string, job *platformDownload) {
	if job.file != nil {
		discardPlatformFile(job.file)
	}
	delete(d.jobs, id)
}

func discardPlatformFile(file *os.File) {
	file.Close()
	os.Remove(file.Name())
}
