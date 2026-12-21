package execshell

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"tomcat-ops-helper/internal/config"
)

func TestSudoArtifactReader(t *testing.T) {
	python := "/usr/bin/python3"
	if _, err := os.Stat(python); err != nil {
		t.Skip("python3 not installed")
	}
	root := t.TempDir()
	month := filepath.Join(root, "agent-artifact", "202612")
	if err := os.MkdirAll(month, 0o700); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(month, "a_1234567890abcdef.bin")
	contents := bytes.Repeat([]byte{0, 255, 10, 13}, 200000)
	if err := os.WriteFile(original, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(month, "a_0123456789abcdef.bin")
	if err := os.Symlink(original, link); err != nil {
		t.Fatal(err)
	}
	redirected := filepath.Join(root, "redirected")
	if err := os.Symlink(month, redirected); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, file string
		size       int
		ok         bool
	}{
		{"ordinary file", original, len(contents), true},
		{"different size", original, len(contents) - 1, false},
		{"missing file", filepath.Join(month, "missing"), 0, false},
		{"file link", link, len(contents), false},
		{"directory link", filepath.Join(redirected, filepath.Base(original)), len(contents), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), python, "-I", "-S", "-c", sudoArtifactReader, tc.file, strconv.Itoa(tc.size))
			got, err := cmd.Output()
			if tc.ok {
				if err != nil || !bytes.Equal(got, contents) {
					t.Fatalf("binary read failed: %v", err)
				}
			} else if err == nil || len(got) != 0 {
				t.Fatal("invalid attachment was read")
			}
		})
	}
}

func TestArtifactSudoTicketCannotAuthorizeGenericExec(t *testing.T) {
	work := t.TempDir()
	e := NewExecutor(&config.HelperConfig{AllowedDirs: []string{work}})
	storage := "agent-artifact/202612/a_1234567890abcdef.bin"
	challenge, err := e.NewArtifactSudoChallenge(work, storage, work, 20)
	if err != nil {
		t.Fatal(err)
	}
	command := fmt.Sprintf("sudo %q", []string{"cat", filepath.Join(work, storage)})
	if _, err := e.sudoTickets.decrypt(challenge.Ticket, "", command, work); err == nil || err.Error() == "invalid encrypted sudo credential" {
		t.Fatal("generic sudo reached credential decryption with an attachment ticket")
	}
	if _, err := e.NewArtifactSudoChallenge(work, "agent-artifact/../private", work, 20); err == nil {
		t.Fatal("unexpected storage path accepted")
	}
}

func TestRunSudoStreamsBinary(t *testing.T) {
	dir := t.TempDir()
	sudo := filepath.Join(dir, "test-sudo")
	script := "#!/bin/sh\nprintf '%s' \"$4\" >&2\nIFS= read -r password || exit 1\n" +
		"[ \"$password\" = fake-test-credential ] || exit 1\nprintf '\\000\\377fake-test-credential\\r\\n'\n"
	if err := os.WriteFile(sudo, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	want := append([]byte{0, 255}, []byte("fake-test-credential\r\n")...)
	for _, password := range []string{"fake-test-credential", "incorrect"} {
		var got bytes.Buffer
		result, err := runSudo(t.Context(), sudo, []string{"fixed-file"}, dir, []byte(password), &got)
		if err != nil || result.Stdout != "" || result.Stderr != "" {
			t.Fatalf("unexpected streamed result: %v", err)
		}
		if password == "fake-test-credential" {
			if result.ExitCode != 0 || !bytes.Equal(got.Bytes(), want) {
				t.Fatal("binary stdout was not preserved")
			}
		} else if result.ExitCode == 0 || got.Len() != 0 {
			t.Fatal("denied sudo exposed output")
		}
	}
}
