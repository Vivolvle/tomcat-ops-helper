package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"tomcat-ops-helper/internal/execshell"
)

var linuxUnit = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_@.:-]*$")

func (r *Registry) linuxTarget() string {
	name := r.cfg.ServiceName
	if name == "" {
		return r.cfg.TomcatHome
	}
	if !strings.HasSuffix(name, ".service") {
		name += ".service"
	}
	return name
}

func (r *Registry) systemctl(ctx context.Context, action string) (execshell.Result, error) {
	name := r.linuxTarget()
	if !linuxUnit.MatchString(name) {
		return execshell.Result{}, fmt.Errorf("invalid service_name %q", name)
	}
	return r.executor.Exec(ctx, "systemctl --no-ask-password "+action+" "+name, r.cfg.TomcatHome)
}

func (r *Registry) linuxState(ctx context.Context) (string, error) {
	if r.cfg.ServiceName == "" {
		procs, err := r.probe.JavaProcesses(ctx)
		if err != nil {
			return "", err
		}
		for _, p := range procs {
			if matchesBase(p, r.cfg.TomcatHome) {
				return "RUNNING", nil
			}
		}
		return "STOPPED", nil
	}
	q, err := r.systemctl(ctx, "show -p ActiveState -p LoadState")
	if err != nil || q.ExitCode != 0 {
		return "", fmt.Errorf("systemctl show: %s", resultMessage(q, err))
	}
	state := ""
	loaded := false
	for _, line := range strings.Fields(q.Stdout) {
		switch line {
		case "LoadState=loaded":
			loaded = true
		case "ActiveState=active":
			state = "RUNNING"
		case "ActiveState=inactive":
			state = "STOPPED"
		case "ActiveState=activating":
			state = "START_PENDING"
		case "ActiveState=deactivating":
			state = "STOP_PENDING"
		case "ActiveState=failed":
			state = "FAILED"
		}
	}
	if !loaded || state == "" {
		return "", fmt.Errorf("cannot verify %s: %s", r.linuxTarget(), q.Stdout)
	}
	return state, nil
}

func matchesBase(p JavaProcess, home string) bool {
	return strings.Contains(" "+p.Cmdline+" ", " -Dcatalina.base="+filepath.Clean(home)+" ") && strings.Contains(p.Cmdline, "org.apache.catalina.startup.Bootstrap")
}

func (r *Registry) waitLinuxState(ctx context.Context, wanted string) error {
	for {
		state, err := r.linuxState(ctx)
		if err != nil {
			return err
		}
		if state == wanted {
			return nil
		}
		if state == "FAILED" {
			return fmt.Errorf("%s failed", r.linuxTarget())
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s still %s: %w", r.linuxTarget(), state, ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (r *Registry) linuxControl(parent context.Context, action string, timeout time.Duration) (execshell.Result, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	var res execshell.Result
	state, err := r.linuxState(ctx)
	if err != nil {
		return res, err
	}
	wanted := "STOPPED"
	script := "./bin/shutdown.sh"
	if action == "start" {
		wanted = "RUNNING"
		script = "./bin/startup.sh"
	}
	if state == wanted {
		return res, nil
	}
	if r.cfg.ServiceName != "" {
		res, err = r.systemctl(ctx, action)
	} else {
		res, err = r.executor.Exec(ctx, "sh "+script, r.cfg.TomcatHome)
	}
	if err != nil || res.ExitCode != 0 {
		return res, fmt.Errorf("%s %s: %s", action, r.linuxTarget(), resultMessage(res, err))
	}
	return res, r.waitLinuxState(ctx, wanted)
}

func (r *Registry) linuxService(ctx context.Context, action string, timeout time.Duration) (json.RawMessage, error) {
	res, err := r.linuxControl(ctx, action, timeout)
	if err != nil {
		return nil, err
	}
	if action == "start" {
		return mustMarshal(StartServiceData{ServiceName: r.linuxTarget(), Start: res, Running: true}), nil
	}
	return mustMarshal(StopServiceData{ServiceName: r.linuxTarget(), Stop: res, Exited: true}), nil
}
