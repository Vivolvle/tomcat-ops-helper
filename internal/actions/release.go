package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
)

const releaseVersionPattern = "^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$"

var releaseVersion = regexp.MustCompile(releaseVersionPattern)

type ReleaseResult struct {
	Version  string `json:"version"`
	Outcome  string `json:"outcome"`
	ExitCode *int   `json:"exit_code,omitempty"`
}

func (r *Registry) linuxReleaseProgram() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	r.reloadMu.Lock()
	defer r.reloadMu.Unlock()
	return r.cfg.LinuxReleaseProgram
}

func (r *Registry) deployRelease(ctx context.Context, params map[string]any) (json.RawMessage, error) {
	version, _ := params["version"].(string)
	if len(params) != 1 || !releaseVersion.MatchString(version) {
		return nil, fmt.Errorf("deploy: send only version (1–64 ASCII letters, digits, dots, underscores or hyphens, starting with a letter or digit)")
	}
	program := r.linuxReleaseProgram()
	if program == "" {
		return nil, fmt.Errorf("deploy: version publishing requires an administrator-configured linux_release_program on Linux")
	}

	task := r.runDeployTask(ctx, func(ctx context.Context, data *DeployData, notify func()) {
		data.Step = "publish_release"
		data.Release = &ReleaseResult{Version: version, Outcome: "running"}
		notify()
		data.Release, data.Error = runLinuxRelease(ctx, program, version)
		if data.Error == "" {
			data.Step = "done"
		}
	})
	return mustMarshal(map[string]any{
		"task_id": task.ID,
		"tool":    "deploy",
		"status":  "accepted",
		"version": version,
		"hint":    "poll task_status with this task_id for the release outcome",
	}), nil
}

func runLinuxRelease(ctx context.Context, program, version string) (*ReleaseResult, string) {
	// The OS authorization is an exact sudoers entry for this executable with
	// no arguments. Send only the version on stdin. Ignore cached sudo auth.
	cmd := exec.CommandContext(ctx, "/usr/bin/sudo", "-n", "-k", "--", program)
	cmd.Dir = "/"
	cmd.Stdin = strings.NewReader(version + "\n")
	result := &ReleaseResult{Version: version, Outcome: "unknown"}
	err := cmd.Run()
	if ctx.Err() != nil {
		return result, "publisher timed out; consult the host release audit and current version before retrying"
	}
	if err == nil {
		code := 0
		result.ExitCode = &code
		result.Outcome = "healthy"
		return result, ""
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return result, fmt.Sprintf("unable to start the release entry point: %v", err)
	}
	code := exitErr.ExitCode()
	result.ExitCode = &code
	switch code {
	case 10:
		result.Outcome = "busy"
		return result, "another release is in progress"
	case 11:
		result.Outcome = "rejected"
		return result, "release validation failed; see the host release audit"
	case 12:
		result.Outcome = "rolled_back"
		return result, "release failed; the previous version was restored and passed health checks"
	case 13:
		result.Outcome = "rollback_failed"
		return result, "release failed and rollback could not be verified; check the host immediately"
	case 14:
		result.Outcome = "switch_failed"
		return result, "could not switch the release pointer"
	case 15:
		result.Outcome = "unhealthy"
		return result, "the requested version is already selected but failed health checks"
	default:
		return result, fmt.Sprintf("release entry point exited with code %d; check its configuration, exact sudo authorization and the host release audit before retrying", code)
	}
}
