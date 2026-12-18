package actions

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"time"

	"tomcat-ops-helper/internal/execshell"
)

const maxExecSteps = 32

type execStep struct {
	Name    string `json:"name"`
	Command string `json:"cmd"`
	Timeout *int   `json:"timeout,omitempty"`
}

type ExecStepStatus struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	ExitCode    *int   `json:"exit_code,omitempty"`
	TookMs      int64  `json:"took_ms,omitempty"`
	OutputBytes int    `json:"output_bytes"`
	Truncated   bool   `json:"truncated"`
}

type ExecStepsPage struct {
	Steps      []ExecStepStatus `json:"steps"`
	Total      int              `json:"total"`
	NextOffset *int             `json:"next_offset,omitempty"`
}

func (r *Registry) execSteps(ctx context.Context, params json.RawMessage) (json.RawMessage, error) {
	if runtime.GOOS != "linux" {
		return nil, fmt.Errorf("exec: steps are available on Linux")
	}
	var request struct {
		Steps   []execStep `json:"steps"`
		WorkDir string     `json:"work_dir"`
		Async   *bool      `json:"async"`
	}
	decoder := json.NewDecoder(bytes.NewReader(params))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return nil, fmt.Errorf("exec: invalid step request: %w", err)
	}
	if len(request.Steps) == 0 || len(request.Steps) > maxExecSteps {
		return nil, fmt.Errorf("exec: provide 1–%d steps", maxExecSteps)
	}
	workDir, defaultTimeout, err := r.checkExecSteps(request.WorkDir, request.Steps)
	if err != nil {
		return nil, err
	}
	initial := DeployData{Step: "begin", ExecSteps: make([]ExecStepStatus, len(request.Steps))}
	for i, step := range request.Steps {
		initial.ExecSteps[i] = ExecStepStatus{Name: step.Name, Status: "pending"}
	}
	task := r.runTrackedTask(ctx, "exec", initial, func(ctx context.Context, data *DeployData, notify func()) {
		statuses := append([]ExecStepStatus(nil), data.ExecSteps...)
		for i, step := range request.Steps {
			data.Step = step.Name
			statuses[i].Status = "running"
			// Keep each published snapshot immutable.
			data.ExecSteps = append([]ExecStepStatus(nil), statuses...)
			notify()
			status := r.runExecStep(ctx, step, workDir, defaultTimeout)
			statuses[i] = status
			if status.Status != "succeeded" {
				data.Error = fmt.Sprintf("step %s: %s", step.Name, status.Status)
				for j := i + 1; j < len(statuses); j++ {
					statuses[j].Status = "skipped"
				}
				data.ExecSteps = statuses
				return
			}
		}
		data.Step = "done"
		data.ExecSteps = statuses
	})
	taskParams := mustMarshal(map[string]any{"task_id": task.ID})
	if request.Async != nil && !*request.Async {
		select {
		case <-task.doneCh:
			return r.taskStatus(ctx, taskParams)
		case <-ctx.Done():
		}
	}
	return mustMarshal(map[string]string{
		"task_id": task.ID,
		"tool":    "exec",
		"status":  "accepted",
		"hint":    "poll task_status with this task_id for step results",
	}), nil
}

func (r *Registry) checkExecSteps(workDir string, steps []execStep) (string, time.Duration, error) {
	r.reloadMu.Lock()
	defer r.reloadMu.Unlock()
	workDir, _ = r.resolveWorkDir(workDir)
	if !r.cfg.IsAllowedWorkDir(workDir) || !dirExists(workDir) {
		return "", 0, fmt.Errorf("exec: work_dir must exist within allowed_dirs")
	}
	seen := make(map[string]bool, len(steps))
	for i, step := range steps {
		badTimeout := step.Timeout != nil && (*step.Timeout < 1 || *step.Timeout > 1800)
		if !releaseVersion.MatchString(step.Name) || seen[step.Name] || strings.TrimSpace(step.Command) == "" || badTimeout {
			return "", 0, fmt.Errorf("exec: step %d needs a unique name, a non-empty cmd, and timeout of 1–1800 seconds when supplied", i+1)
		}
		seen[step.Name] = true
		if _, blocked := execshell.IsBlacklisted(step.Command); blocked {
			return "", 0, fmt.Errorf("exec: step %s: %w", step.Name, execshell.ErrBlacklisted)
		}
		if err := execshell.CheckAllowedPaths(r.cfg, step.Command); err != nil {
			return "", 0, fmt.Errorf("exec: step %s: %w", step.Name, err)
		}
	}
	return workDir, r.cfg.CommandTimeout, nil
}

func (r *Registry) runExecStep(ctx context.Context, step execStep, workDir string, timeout time.Duration) ExecStepStatus {
	if step.Timeout != nil {
		timeout = time.Duration(*step.Timeout) * time.Second
	}
	stepCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result, err := r.executor.ExecSummary(stepCtx, step.Command, workDir)
	status := ExecStepStatus{
		Name: step.Name, Status: "succeeded", TookMs: result.Took.Milliseconds(),
		OutputBytes: result.OutputBytes, Truncated: result.Truncated,
	}
	switch {
	case err != nil && stepCtx.Err() != nil:
		status.Status = "timed_out"
	case err != nil:
		status.Status = "execution_error"
	default:
		status.ExitCode = &result.ExitCode
		if result.ExitCode != 0 {
			status.Status = "failed"
		}
	}
	return status
}

func pageExecSteps(steps []ExecStepStatus, params map[string]any) (*ExecStepsPage, error) {
	offset, limit := 0, 10
	if value, exists := params["offset"]; exists {
		n, ok := value.(float64)
		if !ok || n < 0 || n > float64(len(steps)) || n != float64(int(n)) {
			return nil, fmt.Errorf("task_status: offset must be an integer from 0 through %d", len(steps))
		}
		offset = int(n)
	}
	if value, exists := params["limit"]; exists {
		n, ok := value.(float64)
		if !ok || n < 1 || n > maxExecSteps || n != float64(int(n)) {
			return nil, fmt.Errorf("task_status: limit must be an integer from 1 through %d", maxExecSteps)
		}
		limit = int(n)
	}
	end := min(offset+limit, len(steps))
	page := &ExecStepsPage{Steps: steps[offset:end], Total: len(steps)}
	if end < len(steps) {
		page.NextOffset = &end
	}
	return page, nil
}
