package execshell

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
)

type sudoPrompt struct {
	output   bytes.Buffer
	marker   []byte
	password []byte
	input    *os.File
	sent     bool
}

func (p *sudoPrompt) Write(data []byte) (int, error) {
	n, err := p.output.Write(data)
	if !p.sent && bytes.Contains(p.output.Bytes(), p.marker) {
		p.sent = true
		line := make([]byte, len(p.password)+1)
		copy(line, p.password)
		line[len(line)-1] = '\n'
		_, _ = p.input.Write(line)
		clear(line)
		p.input.Close()
	}
	return n, err
}

func runSudo(ctx context.Context, name string, argv []string, workDir string, password []byte, sink io.Writer) (Result, error) {
	input, writer, err := os.Pipe()
	if err != nil {
		return Result{}, err
	}
	defer input.Close()
	defer writer.Close()
	marker := "helper-sudo-" + rand.Text()
	prompt := &sudoPrompt{marker: []byte(marker), password: password, input: writer}
	var stdout bytes.Buffer
	streaming := sink != nil
	if !streaming {
		sink = &stdout
	}
	args := append([]string{"-S", "-k", "-p", marker, "--"}, argv...)
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Stdin, cmd.Stdout, cmd.Stderr = workDir, input, sink, prompt
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 2 * time.Second
	err = cmd.Run()
	var result Result
	if !streaming {
		result.Stdout = string(bytes.ReplaceAll(stdout.Bytes(), password, []byte("[redacted]")))
		result.Stderr = string(bytes.ReplaceAll(bytes.ReplaceAll(prompt.output.Bytes(), prompt.marker, nil), password, []byte("[redacted]")))
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		result.ExitCode = exit.ExitCode()
		return result, nil
	}
	return result, err
}
