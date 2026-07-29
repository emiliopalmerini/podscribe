package main

import (
	"context"
	"errors"
	"os"
	"syscall"
	"testing"

	"github.com/emiliopalmerini/podscribe/internal/apperr"
)

func TestProcessExitCode(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		signal os.Signal
		want   int
	}{
		{name: "success", want: 0},
		{name: "invalid input", err: apperr.New(apperr.CodeInvalidInput, "bad input"), want: 2},
		{name: "other failure", err: errors.New("failed"), want: 1},
		{name: "canceled without signal", err: context.Canceled, want: 1},
		{name: "interrupt", err: context.Canceled, signal: os.Interrupt, want: 130},
		{name: "termination", err: context.Canceled, signal: syscall.SIGTERM, want: 143},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := processExitCode(tc.err, tc.signal); got != tc.want {
				t.Fatalf("processExitCode() = %d, want %d", got, tc.want)
			}
		})
	}
}
