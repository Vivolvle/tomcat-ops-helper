//go:build !linux

package execshell

import (
	"context"
	"fmt"
	"io"
)

func runSudo(context.Context, string, []string, string, []byte, io.Writer) (Result, error) {
	return Result{}, fmt.Errorf("sudo authentication is available on Linux")
}
