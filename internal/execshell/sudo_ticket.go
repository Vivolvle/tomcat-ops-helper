package execshell

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"runtime"
	"sync"
	"time"
)

type SudoChallenge struct {
	Ticket    string `json:"ticket"`
	PublicKey string `json:"public_key_spki"`
}

type sudoTicket struct {
	key     *rsa.PrivateKey
	command string
	workDir string
	expires time.Time
}

type sudoTickets struct {
	mu      sync.Mutex
	pending map[string]sudoTicket
}

func (e *Executor) NewSudoChallenge(argv []string, workDir string) (SudoChallenge, error) {
	if err := validateSudoArgv(argv); err != nil {
		return SudoChallenge{}, err
	}
	return e.newSudoChallenge(fmt.Sprintf("sudo %q", argv), workDir)
}

func (e *Executor) newSudoChallenge(command, workDir string) (SudoChallenge, error) {
	if runtime.GOOS != "linux" {
		return SudoChallenge{}, fmt.Errorf("sudo authentication is available on Linux")
	}
	tickets := &e.sudoTickets
	tickets.mu.Lock()
	defer tickets.mu.Unlock()
	now := time.Now()
	for id, ticket := range tickets.pending {
		if !now.Before(ticket.expires) {
			delete(tickets.pending, id)
		}
	}
	if len(tickets.pending) >= 16 {
		return SudoChallenge{}, fmt.Errorf("too many pending sudo challenges; retry after they expire")
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return SudoChallenge{}, err
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return SudoChallenge{}, err
	}
	if tickets.pending == nil {
		tickets.pending = make(map[string]sudoTicket)
	}
	id := rand.Text()
	tickets.pending[id] = sudoTicket{key, command, workDir, now.Add(2 * time.Minute)}
	return SudoChallenge{Ticket: id, PublicKey: base64.StdEncoding.EncodeToString(pub)}, nil
}

func (t *sudoTickets) decrypt(id, ciphertext, command, workDir string) ([]byte, error) {
	t.mu.Lock()
	ticket, ok := t.pending[id]
	delete(t.pending, id)
	t.mu.Unlock()
	if !ok || !time.Now().Before(ticket.expires) || ticket.command != command || ticket.workDir != workDir {
		return nil, fmt.Errorf("sudo challenge is missing, expired, already used or bound to different arguments")
	}
	if len(ciphertext) != base64.StdEncoding.EncodedLen(ticket.key.Size()) {
		return nil, fmt.Errorf("invalid encrypted sudo credential")
	}
	sealed, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		return nil, fmt.Errorf("invalid encrypted sudo credential")
	}
	password, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, ticket.key, sealed, nil)
	if err != nil || len(password) == 0 || bytes.ContainsAny(password, "\x00\r\n") {
		clear(password)
		return nil, fmt.Errorf("invalid encrypted sudo credential")
	}
	return password, nil
}
