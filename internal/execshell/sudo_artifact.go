package execshell

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var sudoArtifactPath = regexp.MustCompile(`^agent-artifact/[0-9]{6}/a_[a-z0-9]{16}(\.[a-z0-9]{1,8})?$`)

// The installed interpreter receives fixed code and data arguments. A
// descriptor-relative walk rejects symlinks before any privileged file read.
// No customer path, input file, or environment can supply Python code.
const sudoArtifactReader = `
import os, stat, sys

path, expected = sys.argv[1], int(sys.argv[2])
parts = path.split("/")[1:]
if not path.startswith("/") or any(p in ("", ".", "..") for p in parts):
    sys.exit(2)
directory = os.open("/", os.O_RDONLY | os.O_DIRECTORY)
try:
    for part in parts[:-1]:
        child = os.open(part, os.O_RDONLY | os.O_NOFOLLOW | os.O_DIRECTORY, dir_fd=directory)
        os.close(directory)
        directory = child
    fd = os.open(parts[-1], os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=directory)
    with os.fdopen(fd, "rb", buffering=0) as source:
        info = os.fstat(source.fileno())
        if not stat.S_ISREG(info.st_mode) or info.st_size != expected:
            sys.exit(3)
        remaining = expected
        while remaining:
            chunk = source.read(min(remaining, 65536))
            if not chunk:
                sys.exit(3)
            sys.stdout.buffer.write(chunk)
            remaining -= len(chunk)
        if source.read(1):
            sys.exit(3)
        sys.stdout.buffer.flush()
finally:
    os.close(directory)
`

func (e *Executor) artifactSudoTarget(uploadRoot, storageKey, workDir string, size int64) (string, string, error) {
	if !filepath.IsAbs(uploadRoot) || filepath.Clean(uploadRoot) != uploadRoot ||
		strings.ContainsAny(uploadRoot, "\x00\r\n") || !sudoArtifactPath.MatchString(storageKey) ||
		size < 0 || size > 256<<20 {
		return "", "", fmt.Errorf("invalid sudo attachment target")
	}
	fullPath := filepath.Join(uploadRoot, filepath.FromSlash(storageKey))
	if !e.cfg.IsAllowedWorkDir(uploadRoot) || !e.cfg.IsAllowedWorkDir(fullPath) || !e.cfg.IsAllowedWorkDir(workDir) {
		return "", "", ErrWorkDirNotAllowed
	}
	return fullPath, fmt.Sprintf("sudo artifact read %q (%d bytes)", fullPath, size), nil
}

func (e *Executor) NewArtifactSudoChallenge(uploadRoot, storageKey, workDir string, size int64) (SudoChallenge, error) {
	_, binding, err := e.artifactSudoTarget(uploadRoot, storageKey, workDir, size)
	if err != nil {
		return SudoChallenge{}, err
	}
	return e.newSudoChallenge(binding, workDir)
}

func (e *Executor) ReadArtifactSudo(ctx context.Context, uploadRoot, storageKey, workDir string, size int64, ticket, ciphertext string, dst io.Writer) error {
	fullPath, binding, err := e.artifactSudoTarget(uploadRoot, storageKey, workDir, size)
	if err != nil {
		return err
	}
	started := e.now()
	password, err := e.sudoTickets.decrypt(ticket, ciphertext, binding, workDir)
	if err != nil {
		e.audit(binding, workDir, Result{ExitCode: -1}, e.now().Sub(started), err.Error())
		return err
	}
	defer clear(password)
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	writer := &artifactOutput{dst: dst, remaining: size}
	argv := []string{"/usr/bin/python3", "-I", "-S", "-c", sudoArtifactReader, fullPath, strconv.FormatInt(size, 10)}
	result, err := runSudo(ctx, "/usr/bin/sudo", argv, workDir, password, writer)
	result.OutputBytes = int(size - writer.remaining)
	note := ""
	if err != nil || result.ExitCode != 0 || writer.remaining != 0 {
		note = "sudo attachment read failed or size mismatch"
		err = fmt.Errorf("%s (exit code %d)", note, result.ExitCode)
	}
	e.audit(binding, workDir, result, e.now().Sub(started), note)
	return err
}

type artifactOutput struct {
	dst       io.Writer
	remaining int64
}

func (w *artifactOutput) Write(p []byte) (int, error) {
	if int64(len(p)) > w.remaining {
		return 0, fmt.Errorf("sudo attachment output exceeds expected size")
	}
	n, err := w.dst.Write(p)
	w.remaining -= int64(n)
	return n, err
}
