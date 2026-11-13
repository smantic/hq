// Package hq is a command center: Claude sessions post their prompts to it and a paired phone answers them.
package hq

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const usage = "usage: hq [-port 8700] <store>"

// Options carries the process streams, so a caller can drive Run without a terminal.
type Options struct {
	Stdout io.Writer
	Stderr io.Writer
}

// Run serves the command center for one store directory until ctx ends, and returns the exit code.
func Run(ctx context.Context, args []string, opts Options) int {
	flags := flag.NewFlagSet("hq", flag.ContinueOnError)
	flags.SetOutput(opts.Stderr)
	flags.Usage = func() { _, _ = fmt.Fprintln(opts.Stderr, usage) }
	port := flags.Int("port", 8700, "loopback port to listen on")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return 2
	}
	if err := serve(ctx, flags.Arg(0), *port, opts.Stdout); err != nil {
		_, _ = fmt.Fprintln(opts.Stderr, "hq:", err)
		return 1
	}
	return 0
}

func serve(ctx context.Context, store string, port int, out io.Writer) error {
	asks := filepath.Join(store, "asks")
	if err := os.MkdirAll(asks, 0o700); err != nil {
		return fmt.Errorf("create store: %w", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("find home directory: %w", err)
	}
	// A fixed path, not the XDG one: hq and the sessions that call it must agree whatever their environments say.
	config := filepath.Join(home, ".hq")
	if err := os.MkdirAll(config, 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	token, err := secret(filepath.Join(config, "token"))
	if err != nil {
		return fmt.Errorf("load token: %w", err)
	}
	device := filepath.Join(config, "device")
	paired, err := os.ReadFile(device)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("load paired device: %w", err)
	}
	// One line per device: its cookie hash, then its push subscription, so unpairing drops both together.
	devices := map[string]string{}
	for line := range strings.Lines(string(paired)) {
		if hash, push, _ := strings.Cut(strings.TrimSpace(line), " "); hash != "" {
			devices[hash] = push
		}
	}
	seed, err := secret(filepath.Join(config, "vapid"))
	if err != nil {
		return fmt.Errorf("load push key: %w", err)
	}
	// The push key pair is derived from one stored secret, so there is no key file format to keep.
	scalar := sha256.Sum256([]byte(seed))
	signer, err := ecdh.P256().NewPrivateKey(scalar[:])
	if err != nil {
		return fmt.Errorf("derive push key: %w", err)
	}
	// Loopback only: the phone arrives through a proxy on this machine, never directly.
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	// Sessions read the address from this file, never from their environment, which a project's settings can set.
	if err := os.WriteFile(filepath.Join(config, "url"), []byte("http://"+listener.Addr().String()+"\n"), 0o600); err != nil {
		return fmt.Errorf("publish address: %w", err)
	}
	site := &server{
		asks:         asks,
		token:        token,
		device:       device,
		devices:      devices,
		vapidPublic:  base64.RawURLEncoding.EncodeToString(signer.PublicKey().Bytes()),
		vapidPrivate: base64.RawURLEncoding.EncodeToString(scalar[:]),
	}
	_, _ = fmt.Fprintf(out, "listening on http://%s\n", listener.Addr())
	// A code is printed only while nothing is paired: after that, a paired device asks for the next one.
	if len(devices) == 0 {
		site.code = rand.Text()
		_, _ = fmt.Fprintf(out, "pair a device at /pair?code=%s\n", site.code)
	} else {
		_, _ = fmt.Fprintf(out, "devices paired: %d\n", len(devices))
	}
	web := &http.Server{
		Handler: site.routes(),
		// Held hook requests end when ctx does, which lets Shutdown return.
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 10 * time.Second,
	}
	stopped := make(chan struct{})
	go func() {
		<-ctx.Done()
		// Held requests end with ctx. One still open a second later, such as a stalled upload, is cut off.
		grace, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		if web.Shutdown(grace) != nil {
			_ = web.Close()
		}
		close(stopped)
	}()
	if err := web.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", err)
	}
	<-stopped
	return nil
}

// secret reads the secret at path, creating it on first use.
func secret(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		value := rand.Text()
		return value, os.WriteFile(path, []byte(value+"\n"), 0o600)
	}
	if err != nil {
		return "", err
	}
	// An empty secret would match a request that sends none.
	if strings.TrimSpace(string(data)) == "" {
		return "", fmt.Errorf("%s is empty", path)
	}
	return strings.TrimSpace(string(data)), nil
}
