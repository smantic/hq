package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/smantic/hq"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	code := hq.Run(ctx, os.Args[1:], hq.Options{Stdout: os.Stdout, Stderr: os.Stderr})
	stop()
	os.Exit(code)
}
