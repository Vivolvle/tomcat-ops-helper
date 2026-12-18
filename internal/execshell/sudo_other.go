//go:build !linux

package execshell

import (
	"context"
	"fmt"
)

func runSudo(context.Context, string, []string, string, []byte) (Result, error) {
	return Result{}, fmt.Errorf("sudo authentication is available on Linux")
}
