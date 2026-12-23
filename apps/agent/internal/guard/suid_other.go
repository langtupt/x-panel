//go:build !linux

package guard

import (
	"context"
	"errors"
	"syscall"
)

func collectSuid(context.Context, string) map[string]string { return map[string]string{} }

func killPID(int, syscall.Signal) error { return errors.New("linux only") }
