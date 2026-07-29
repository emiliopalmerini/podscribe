package main

import (
	"context"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"

	"github.com/emiliopalmerini/podscribe/internal/apperr"
	"github.com/emiliopalmerini/podscribe/internal/cli"
)

var version = "dev"

func main() {
	if code := run(); code != 0 {
		os.Exit(code)
	}
}

func run() int {
	ctx, cancel := context.WithCancel(context.Background())
	signals := make(chan os.Signal, 1)
	done := make(chan struct{})
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	var receivedSignal atomic.Int32
	go func() {
		select {
		case received := <-signals:
			if received == os.Interrupt {
				receivedSignal.Store(2)
			} else if received == syscall.SIGTERM {
				receivedSignal.Store(int32(syscall.SIGTERM))
			}
			cancel()
		case <-done:
		}
	}()

	err := cli.Execute(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, version)
	signal.Stop(signals)
	close(done)
	cancel()

	var received os.Signal
	switch receivedSignal.Load() {
	case 2:
		received = os.Interrupt
	case int32(syscall.SIGTERM):
		received = syscall.SIGTERM
	}
	return processExitCode(err, received)
}

func processExitCode(err error, received os.Signal) int {
	if err == nil {
		return 0
	}
	if received == os.Interrupt {
		return 130
	}
	if received == syscall.SIGTERM {
		return 143
	}
	if apperr.Code(err) == apperr.CodeInvalidInput {
		return 2
	}
	return 1
}
