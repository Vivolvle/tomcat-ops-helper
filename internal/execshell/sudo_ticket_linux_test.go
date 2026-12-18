package execshell

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"testing"

	"tomcat-ops-helper/internal/config"
)

func TestSudoTicketIsSingleUseAndBoundToCommand(t *testing.T) {
	executor := NewExecutor(&config.HelperConfig{})
	workDir := t.TempDir()
	argv := []string{"docker", "ps", "-a"}
	credential := []byte("fake-test-credential")

	seal := func() (SudoChallenge, string) {
		t.Helper()
		challenge, err := executor.NewSudoChallenge(argv, workDir)
		if err != nil {
			t.Fatal(err)
		}
		der, err := base64.StdEncoding.DecodeString(challenge.PublicKey)
		if err != nil {
			t.Fatal(err)
		}
		public, err := x509.ParsePKIXPublicKey(der)
		if err != nil {
			t.Fatal(err)
		}
		ciphertext, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, public.(*rsa.PublicKey), credential, nil)
		if err != nil {
			t.Fatal(err)
		}
		return challenge, base64.StdEncoding.EncodeToString(ciphertext)
	}

	challenge, ciphertext := seal()
	command := fmt.Sprintf("sudo %q", argv)
	got, err := executor.sudoTickets.decrypt(challenge.Ticket, ciphertext, command, workDir)
	if err != nil || !bytes.Equal(got, credential) {
		t.Fatalf("first use failed: %v", err)
	}
	clear(got)
	if _, err := executor.sudoTickets.decrypt(challenge.Ticket, ciphertext, command, workDir); err == nil {
		t.Fatal("replayed ticket accepted")
	}

	challenge, ciphertext = seal()
	if _, err := executor.sudoTickets.decrypt(challenge.Ticket, ciphertext, command+" other", workDir); err == nil {
		t.Fatal("ticket accepted for a different command")
	}
}
