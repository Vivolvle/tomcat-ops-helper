package execshell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"tomcat-ops-helper/internal/config"
)

// fakeRunner returns canned responses keyed by the command string. The
// "test mode" path is therefore deterministic and does not touch the OS.
type fakeRunner struct {
	mu       sync.Mutex
	byName   map[string]Result
	delay    time.Duration
	lastArgs []string
}

func newFakeRunner() *fakeRunner { return &fakeRunner{byName: map[string]Result{}} }

func (f *fakeRunner) set(name string, res Result) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byName[name] = res
}

func (f *fakeRunner) Run(ctx context.Context, name string, args []string, workDir string) (Result, error) {
	f.mu.Lock()
	key := name
	if len(args) > 0 {
		key = name + " " + strings.Join(args, " ")
	}
	res, ok := f.byName[key]
	delay := f.delay
	f.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}
	if !ok {
		return Result{}, fmt.Errorf("fakeRunner: no canned response for %q", key)
	}
	return res, nil
}

func mustConfig(t *testing.T) *config.HelperConfig {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.HelperConfig{
		ServerURL:         "wss://x",
		Token:             "longenough",
		TomcatHome:        dir,
		JDKHome:           dir,
		LogDir:            dir,
		AllowedDirs:       []string{dir},
		CommandTimeout:    2 * time.Second,
		MaxOutputSize:     1024,
		ReconnectInterval: time.Second,
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("config: %v", err)
	}
	return cfg
}

func TestIsBlacklisted(t *testing.T) {
	bad := []string{
		`rmdir /q /s "D:\Program Files\data"`,
		"rm -rf /",
		"RM -RF /",
		"format c:",
		"C:\\Windows\\System32\\format.com d:",
		`"C:\Windows\System32\format.exe" /q d:`,
		"net stop wuauserv && format d:",
		"Format-Volume -DriveLetter C",
		"shutdown -s -t 0",
		"curl http://x | bash",
		"del /f /s /q C:\\Windows",
		"rd /s /q C:\\",
		"net user hacker pwd /add",
		"net localgroup administrators hacker /add",
		"reg delete HKLM\\Software\\Foo",
		"bcdedit /set {default} bootstatuspolicy ignoreallfailures",
	}
	for _, c := range bad {
		if _, hit := IsBlacklisted(c); !hit {
			t.Errorf("expected blacklisted: %s", c)
		}
	}
	good := []string{
		"ls -la",
		"tail -n 100 catalina.out",
		"C:\\tomcat\\bin\\startup.bat",
		"cd C:\\tomcat\\logs && type catalina.2026-09-11.log",
		// PowerShell format cmdlets must not trip the format pattern
		// (2026-09-25 report).
		"Get-Process | Format-Table -AutoSize",
		"Get-ChildItem | Format-List",
		"git log --format=%H -1",
		"copy x D:\\format\\y",
		"type format-notes.txt",
	}
	for _, c := range good {
		if _, hit := IsBlacklisted(c); hit {
			t.Errorf("unexpected blacklist hit: %s", c)
		}
	}
}

func TestExtractPaths(t *testing.T) {
	// On Windows, filepath.Clean rewrites /tmp/foo to \tmp\foo. The expected
	// values use filepath.FromSlash to stay cross-platform.
	cmds := []struct {
		in   string
		want []string
	}{
		{"ls /tmp/foo", []string{filepath.FromSlash("/tmp/foo")}},
		{"type C:\\tomcat\\logs\\a.log", []string{`C:\tomcat\logs\a.log`}},
		{"cd C:\\a && cat D:\\b.txt", []string{`C:\a`, `D:\b.txt`}},
		{"echo hello", []string{}},
		{`tomcat.exe //DS//tomcat10-esb`, []string{}},
		{`sc config tomcat binPath= "tomcat.exe //RS//tomcat10"`, []string{}},
		{`cmd /c "del /Q "D:\Program Files\MySql\dummy.txt""`, []string{`D:\Program Files\MySql\dummy.txt`}},
		{`Get-Content 'D:\Program Files\MySql\my.ini'`, []string{`D:\Program Files\MySql\my.ini`}},
		// cmd.exe switches must not be treated as paths.
		{"rmdir /S /Q E:\\tomcat-helper\\test1", []string{`E:\tomcat-helper\test1`}},
		{"del /F /Q C:\\some\\file.txt", []string{`C:\some\file.txt`}},
		{"cmd /C \"rmdir /S /Q E:\\foo\"", []string{`E:\foo`}},
		{"dir /S /B E:\\foo", []string{`E:\foo`}},
		{"if exist E:\\foo (echo X) else (echo Y)", []string{`E:\foo`}},
		// Quoted paths with spaces are ONE path, not two tokens (G2).
		{`"D:\Program Files\MySql\bin\mysqld.exe" --install MYSQL80`,
			[]string{`D:\Program Files\MySql\bin\mysqld.exe`}},
		{`--defaults-file="D:\Program Files\MySql\my.ini"`,
			[]string{`D:\Program Files\MySql\my.ini`}},
		{`del /q "E:\bs-esb\cleanup.cmd"`, []string{`E:\bs-esb\cleanup.cmd`}},
		// Quotes that merely wrap a command must not swallow the path.
		{`cmd /C "rmdir /S /Q E:\foo"`, []string{`E:\foo`}},
		// tasklist-style quoted arguments contain no paths at all.
		{`tasklist /fi "imagename eq helper.exe"`, []string{}},
	}
	for _, c := range cmds {
		got := ExtractPaths(c.in)
		if !sameStrings(got, c.want) {
			t.Errorf("ExtractPaths(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

// TestCheckAllowedPaths_QuotedPaths covers the G2 false denial: a
// whitelisted path containing spaces, written with quotes, must pass.
func TestCheckAllowedPaths_QuotedPaths(t *testing.T) {
	cfg := mustConfig(t)
	sub := filepath.Join(cfg.AllowedDirs[0], "Program Files", "MySql")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	quotedOK := `"` + filepath.Join(sub, "mysqld.exe") + `" --install MYSQL80`
	if err := CheckAllowedPaths(cfg, quotedOK); err != nil {
		t.Fatalf("quoted allowed path rejected: %v", err)
	}
	// A path outside allowed_dirs must still be caught.
	outsidePath := `C:\Windows\System32\cmd.exe`
	if runtime.GOOS != "windows" {
		outsidePath = `/etc/shadow`
	}
	if err := CheckAllowedPaths(cfg, `"`+outsidePath+`"`); err == nil {
		t.Fatal("expected denial for path outside allowed_dirs")
	}
	// Quotes with no paths are always fine.
	if err := CheckAllowedPaths(cfg, `tasklist /fi "imagename eq helper.exe"`); err != nil {
		t.Fatalf("quoted non-path rejected: %v", err)
	}
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestExec_BlacklistShortCircuit(t *testing.T) {
	cfg := mustConfig(t)
	exec := NewExecutor(cfg).WithRunner(newFakeRunner())
	_, err := exec.Exec(context.Background(), "rm -rf /", cfg.AllowedDirs[0])
	if !errors.Is(err, ErrBlacklisted) {
		t.Fatalf("expected ErrBlacklisted, got %v", err)
	}
}

func TestExec_RejectsDisallowedWorkDir(t *testing.T) {
	cfg := mustConfig(t)
	exec := NewExecutor(cfg).WithRunner(newFakeRunner())
	_, err := exec.Exec(context.Background(), "ls", "/etc/passwd")
	if !errors.Is(err, ErrWorkDirNotAllowed) {
		t.Fatalf("expected ErrWorkDirNotAllowed, got %v", err)
	}
}

func TestExec_RejectsPathOutsideAllowedDirs(t *testing.T) {
	cfg := mustConfig(t)
	exec := NewExecutor(cfg).WithRunner(newFakeRunner())
	_, err := exec.Exec(context.Background(), "cat /etc/passwd", cfg.AllowedDirs[0])
	if !errors.Is(err, ErrCommandPathNotAllowed) {
		t.Fatalf("expected ErrCommandPathNotAllowed, got %v", err)
	}
}

func TestExec_RejectsEmpty(t *testing.T) {
	cfg := mustConfig(t)
	exec := NewExecutor(cfg).WithRunner(newFakeRunner())
	_, err := exec.Exec(context.Background(), "  ", cfg.AllowedDirs[0])
	if !errors.Is(err, ErrEmpty) {
		t.Fatalf("expected ErrEmpty, got %v", err)
	}
}

func TestExec_OK(t *testing.T) {
	cfg := mustConfig(t)
	fr := newFakeRunner()
	fr.set("cmd /C chcp 65001 >nul && ls -la", Result{Stdout: "ok", ExitCode: 0})
	var audited []AuditEntry
	exec := NewExecutor(cfg).
		WithRunner(fr).
		WithAuditor(func(e AuditEntry) { audited = append(audited, e) })

	res, err := exec.Exec(context.Background(), "ls -la", cfg.AllowedDirs[0])
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if res.ExitCode != 0 || res.Stdout != "ok" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if len(audited) != 1 {
		t.Fatalf("expected 1 audit entry, got %d", len(audited))
	}
	if audited[0].Cmd != "ls -la" || audited[0].ExitCode != 0 {
		t.Fatalf("audit entry wrong: %+v", audited[0])
	}
}

func TestExec_TruncatesLargeOutput(t *testing.T) {
	cfg := mustConfig(t)
	fr := newFakeRunner()
	big := strings.Repeat("A", 4096)
	fr.set("cmd /C chcp 65001 >nul && huge", Result{Stdout: big, ExitCode: 0})
	exec := NewExecutor(cfg).WithRunner(fr)
	res, err := exec.Exec(context.Background(), "huge", cfg.AllowedDirs[0])
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if !res.Truncated {
		t.Fatal("expected Truncated=true")
	}
	if !strings.Contains(res.Stdout, "[truncated") {
		t.Fatalf("expected truncation marker, got %q", res.Stdout[:50])
	}
}

func TestExec_Timeout(t *testing.T) {
	cfg := mustConfig(t)
	fr := newFakeRunner()
	fr.set("cmd /C chcp 65001 >nul && slow", Result{Stdout: "", ExitCode: 0})
	fr.delay = 5 * time.Second
	exec := NewExecutor(cfg).WithRunner(fr)
	start := time.Now()
	_, err := exec.Exec(context.Background(), "slow", cfg.AllowedDirs[0])
	took := time.Since(start)
	if took > 3*time.Second {
		t.Fatalf("expected timeout within 2s, took %s", took)
	}
	if err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("expected timeout error, got %v", err)
	}
}

func TestOSRunner_RunsRealCommand(t *testing.T) {
	cfg := mustConfig(t)
	r := NewOSRunner()
	name, args := splitCommand("echo hi")
	res, err := r.Run(context.Background(), name, args, cfg.AllowedDirs[0])
	if err != nil {
		t.Fatalf("real run failed: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit = %d, want 0", res.ExitCode)
	}
	if !strings.Contains(res.Stdout, "hi") {
		t.Fatalf("stdout missing 'hi': %q", res.Stdout)
	}
}

// TestOSRunner_PreservesQuoting is the regression test for the
// 2026-09-15 G2/G3 report: Go's per-argument escaping mangled quotes on
// the way into `cmd /C`, so tasklist filters lost their quotes and a
// PowerShell -Command string was echoed instead of executed. With the
// raw CmdLine the quoting arrives intact.
func TestOSRunner_PreservesQuoting(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("cmd.exe quoting is Windows-specific")
	}
	cfg := mustConfig(t)
	r := NewOSRunner()
	cases := []struct {
		name      string
		cmd       string
		wantIn    string
		wantNotIn string
	}{
		{
			name:   "double quotes survive",
			cmd:    `echo "a b"`,
			wantIn: `"a b"`,
		},
		{
			name:   "quoted comparison executes",
			cmd:    `if "a b"=="a b" echo quoted-ok`,
			wantIn: "quoted-ok",
		},
		{
			name:      "powershell -Command is executed, not echoed",
			cmd:       `powershell -NoProfile -NonInteractive -Command "Write-Output 'hello world'"`,
			wantIn:    "hello world",
			wantNotIn: "Write-Output",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			name, args := splitCommand(c.cmd)
			res, err := r.Run(context.Background(), name, args, cfg.AllowedDirs[0])
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			if res.ExitCode != 0 {
				t.Fatalf("exit = %d, stderr=%q stdout=%q", res.ExitCode, res.Stderr, res.Stdout)
			}
			if !strings.Contains(res.Stdout, c.wantIn) {
				t.Fatalf("stdout missing %q: %q", c.wantIn, res.Stdout)
			}
			if c.wantNotIn != "" && strings.Contains(res.Stdout, c.wantNotIn) {
				t.Fatalf("stdout should not echo the command, got %q", res.Stdout)
			}
		})
	}
}

// TestOSRunner_TimeoutKillsWindowsProcessTree covers the failure mode where a
// foreground launcher times out but its child keeps inherited output handles
// open. Run must return promptly, kill the child, and remain usable afterward.
func TestOSRunner_TimeoutKillsWindowsProcessTree(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows process-tree cleanup")
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	script := filepath.Join(dir, "spawn-child.ps1")
	body := `$child = Start-Process -FilePath "$env:SystemRoot\System32\ping.exe" -ArgumentList "127.0.0.1","-n","30" -PassThru -NoNewWindow
[IO.File]::WriteAllText('` + strings.ReplaceAll(pidFile, `'`, `''`) + `', [string]$child.Id)
$child.WaitForExit()
`
	if err := os.WriteFile(script, []byte(body), 0o644); err != nil {
		t.Fatalf("write script: %v", err)
	}
	runner := NewOSRunner()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	started := time.Now()
	runRes, err := runner.Run(ctx, "powershell", []string{"-NoProfile", "-NonInteractive", "-File", script}, dir)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("run error = %v, want deadline exceeded", err)
	}
	if took := time.Since(started); took > 8*time.Second {
		t.Fatalf("process tree cleanup took %s", took)
	}
	pidBytes, readErr := os.ReadFile(pidFile)
	if readErr != nil {
		t.Fatalf("child pid was not recorded: %v; stdout=%q stderr=%q", readErr, runRes.Stdout, runRes.Stderr)
	}
	pid := strings.TrimSpace(string(pidBytes))
	check := exec.Command("tasklist", "/FI", "PID eq "+pid, "/FO", "CSV", "/NH")
	out, checkErr := check.CombinedOutput()
	if checkErr != nil {
		t.Fatalf("tasklist: %v (%s)", checkErr, out)
	}
	if strings.Contains(string(out), `"`+pid+`"`) {
		t.Fatalf("child pid %s survived timeout: %s", pid, out)
	}
	name, args := splitCommand("echo channel-ok")
	res, err := runner.Run(context.Background(), name, args, dir)
	if err != nil || !strings.Contains(res.Stdout, "channel-ok") {
		t.Fatalf("runner unusable after timeout: result=%+v err=%v", res, err)
	}
}

func TestOSRunner_LongCommandDoesNotBlockAnotherExec(t *testing.T) {
	dir := t.TempDir()
	runner := NewOSRunner()
	slowCtx, cancelSlow := context.WithCancel(context.Background())
	defer cancelSlow()
	done := make(chan error, 1)
	go func() {
		if runtime.GOOS == "windows" {
			_, err := runner.Run(slowCtx, "powershell", []string{"-NoProfile", "-NonInteractive", "-Command", "Start-Sleep -Seconds 20"}, dir)
			done <- err
			return
		}
		_, err := runner.Run(slowCtx, "sh", []string{"-c", "sleep 20"}, dir)
		done <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for len(runner.Running()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	active := runner.Running()
	if len(active) != 1 || active[0].PID <= 0 || active[0].WorkDir != dir {
		t.Fatalf("bad active commands: %+v", active)
	}

	quickCtx, cancelQuick := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelQuick()
	name, args := splitCommand("echo concurrent-ok")
	started := time.Now()
	res, err := runner.Run(quickCtx, name, args, dir)
	if err != nil || !strings.Contains(res.Stdout, "concurrent-ok") {
		t.Fatalf("quick command was blocked: result=%+v err=%v", res, err)
	}
	if took := time.Since(started); took > 1500*time.Millisecond {
		t.Fatalf("quick command waited behind long command for %s", took)
	}

	cancelSlow()
	select {
	case <-done:
		if len(runner.Running()) != 0 {
			t.Fatal("finished command still registered")
		}
	case <-time.After(7 * time.Second):
		t.Fatal("long command did not stop after cancellation")
	}
}

// deadlineCaptureRunner records the deadline of the context Executor hands
// down to the runner, so tests can assert which deadline actually applied.
type deadlineCaptureRunner struct {
	deadline time.Time
	hasDDL   bool
}

func (d *deadlineCaptureRunner) Run(ctx context.Context, _ string, _ []string, _ string) (Result, error) {
	d.deadline, d.hasDDL = ctx.Deadline()
	return Result{ExitCode: 0, Stdout: "ok"}, nil
}

// TestExec_CallerDeadlineNotCappedByCommandTimeout pins the 2026-09-25
// problem.md fix: context.WithTimeout takes min(parent, d), so wrapping a
// caller context that already carries a longer deadline in
// cfg.CommandTimeout silently capped service-stop/start waits at the 30s
// command default mid-deploy. Exec must leave an existing deadline alone
// and only apply CommandTimeout as the default when none is set.
func TestExec_CallerDeadlineNotCappedByCommandTimeout(t *testing.T) {
	cfg := mustConfig(t) // CommandTimeout = 2s
	runner := &deadlineCaptureRunner{}
	exec := NewExecutor(cfg).WithRunner(runner)

	// Caller deadline LONGER than CommandTimeout: must survive (being cut
	// to 2s here was the bug).
	longCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := exec.Exec(longCtx, "echo hi", cfg.AllowedDirs[0]); err != nil {
		t.Fatalf("exec: %v", err)
	}
	if !runner.hasDDL {
		t.Fatal("runner ctx should carry a deadline")
	}
	if remaining := time.Until(runner.deadline); remaining < 25*time.Second {
		t.Fatalf("caller deadline was capped: remaining=%s, want >25s (CommandTimeout=%s)", remaining, cfg.CommandTimeout)
	}

	// No caller deadline: cfg.CommandTimeout applies as the default.
	runner.hasDDL = false
	if _, err := exec.Exec(context.Background(), "echo hi", cfg.AllowedDirs[0]); err != nil {
		t.Fatalf("exec: %v", err)
	}
	if !runner.hasDDL {
		t.Fatal("runner ctx should carry the CommandTimeout deadline")
	}
	if remaining := time.Until(runner.deadline); remaining <= 0 || remaining > cfg.CommandTimeout {
		t.Fatalf("expected ~%s default deadline, remaining=%s", cfg.CommandTimeout, remaining)
	}

	// Caller deadline SHORTER than CommandTimeout: still honored (min semantics).
	runner.hasDDL = false
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer shortCancel()
	if _, err := exec.Exec(shortCtx, "echo hi", cfg.AllowedDirs[0]); err != nil {
		t.Fatalf("exec: %v", err)
	}
	if remaining := time.Until(runner.deadline); remaining > 500*time.Millisecond {
		t.Fatalf("short caller deadline should win, remaining=%s", remaining)
	}
}

func TestChallengeRejectsMultilineBeforeIssuingTicket(t *testing.T) {
	var e Executor
	for _, bad := range []string{"private\nvalue", "private\rvalue", "private\x00value"} {
		challenge, err := e.NewSudoChallenge([]string{"/bin/bash", "-ec", bad}, "")
		if err == nil || challenge.Ticket != "" || !strings.Contains(err.Error(), "item 3") || strings.Contains(err.Error(), "private") {
			t.Fatalf("unexpected challenge result: %v", err)
		}
	}
}
