package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/smantic/hq/judge"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	code := judge.Run(ctx, os.Args[1:], judge.Options{Stdout: os.Stdout, Stderr: os.Stderr})
	stop()
	os.Exit(code)
}
