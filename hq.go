// Package hq is a command center: Claude sessions post their prompts to it and a paired phone answers them.
package hq

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"uuid"
)

const (
	usage = "usage: hq [-port 8700] <store>"
	// More workers at once would spend the Claude account's limits faster than one person can review their work.
	workers = 2

	accept   = "Accept"
	retry    = "Retry"
	finished = "done"
	asking   = "needs_decision"
	nudge    = "hq restarted. If you were waiting on the user's answer, give the same result again and change nothing. Otherwise finish the task and give your result."

	workerRules = "You are a worker for hq, the user's task list. Do only what the task asks, inside this directory. " +
		"When the task is finished, commit your work on the current branch, then return status " + finished + " with a short report of what you changed and how you checked it. " +
		"Never push, merge or switch branches. " +
		"If you need a decision only the user can make, return status " + asking + " with the question in report and two to four options."
	workerSchema = `{"type":"object","properties":{"status":{"type":"string","enum":["` + finished + `","` + asking + `"]},"report":{"type":"string"},"options":{"type":"array","items":{"type":"string"}}},"required":["status","report","options"]}`
)

// workerFlags keep a worker to its worktree and these commands. It still runs as the user, so they guard against slips, not attacks.
var workerFlags = []string{
	"--restricted", "--tools", "Read,Edit,Write,Glob,Grep,Bash", "--permission-mode", "acceptEdits",
	"--allowedTools", "Bash(go test:*)", "Bash(go vet:*)", "Bash(gofmt:*)", "Bash(git add:*)", "Bash(git commit:*)",
	"--append-system-prompt", workerRules,
}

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
	// Every way out of serve ends this context, which is what stops the workers and the held requests.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// With a key set, every worker would bill the API account instead of the signed-in Claude account.
	if os.Getenv("ANTHROPIC_API_KEY") != "" {
		return errors.New("ANTHROPIC_API_KEY is set: unset it, so workers use the signed-in Claude account")
	}
	// Worktrees are handed to git by path, which reads a relative one against the task's repository.
	store, err := filepath.Abs(store)
	if err != nil {
		return fmt.Errorf("find store: %w", err)
	}
	asks, tasks, chat := filepath.Join(store, "asks"), filepath.Join(store, "tasks"), filepath.Join(store, "chat")
	for _, dir := range []string{asks, tasks, chat} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create store: %w", err)
		}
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
		tasks:        tasks,
		chat:         chat,
		trees:        filepath.Join(store, "work"),
		ctx:          ctx,
		slots:        make(chan struct{}, workers),
		cancels:      map[string]context.CancelFunc{},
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
	// Cards live in memory, so every open task's worker is asked again for where it stands.
	stored, err := answered(tasks)
	if err != nil {
		return fmt.Errorf("load tasks: %w", err)
	}
	for _, task := range stored {
		if task.Answered.IsZero() {
			site.start(task)
		}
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
		grace, release := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer release()
		if web.Shutdown(grace) != nil {
			_ = web.Close()
		}
		close(stopped)
	}()
	failed := web.Serve(listener)
	cancel()
	<-stopped
	// A worker left running would keep writing into the store after hq has gone.
	site.workers.Wait()
	if !errors.Is(failed, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", failed)
	}
	return nil
}

// start runs a worker for an open task. The task is registered before the worker runs, so a cancel never misses it.
func (s *server) start(task entry) {
	ctx, cancel := context.WithCancel(s.ctx)
	s.cancels[task.ID] = cancel
	s.workers.Go(func() { s.work(ctx, task) })
}

// work runs a task's worker one turn at a time and files a card after each, until the task is settled or hq stops.
func (s *server) work(ctx context.Context, task entry) {
	tree, turn := filepath.Join(s.trees, task.ID), nudge
	for {
		select {
		case s.slots <- struct{}{}:
		case <-ctx.Done():
			return
		}
		var result struct {
			Status  string   `json:"status"`
			Report  string   `json:"report"`
			Options []string `json:"options"`
		}
		var err error
		if _, missing := os.Stat(tree); missing != nil {
			var said []byte
			// Not stopped half way: a tree cut off in the making would pass for a whole one at the next start.
			if said, err = exec.CommandContext(context.WithoutCancel(ctx), "git", "-C", task.Dir, "worktree", "add", "-b", "hq/"+task.ID, tree).CombinedOutput(); err != nil {
				err = fmt.Errorf("git worktree: %w: %s", err, strings.TrimSpace(string(said)))
			}
		}
		if err == nil {
			// A session that does not exist cannot be resumed; the same id then starts one, with the task itself.
			if err = claude(ctx, tree, turn, workerSchema, &result, slices.Concat(workerFlags, []string{"--resume", task.ID})...); err != nil {
				if started := claude(ctx, tree, task.Subject, workerSchema, &result, slices.Concat(workerFlags, []string{"--session-id", task.ID})...); started == nil {
					err = nil
				} else {
					err = errors.Join(err, started)
				}
			}
		}
		<-s.slots
		kind, said, options := review, result.Report, []option{{Label: accept}}
		switch {
		case err != nil:
			kind, said, options = failure, err.Error(), []option{{Label: retry}}
		case result.Status == asking:
			kind, options = decision, nil
			for _, label := range result.Options {
				options = append(options, option{Label: label})
			}
		// Accept is offered only for work the worker itself calls finished.
		case result.Status != finished:
			kind, said, options = failure, fmt.Sprintf("the worker returned status %q: %s", result.Status, result.Report), []option{{Label: retry}}
		}
		title, _, _ := strings.Cut(task.Subject, "\n")
		card := &held{
			entry: entry{
				ID:      uuid.New().String(),
				Kind:    kind,
				Session: task.ID,
				Dir:     task.Dir,
				Created: time.Now().UTC(),
				Subject: "Task: " + title + "\n\n" + said,
			},
			Choices: []choice{{Question: "Reply to the worker", Options: options}},
			done:    make(chan string, 1),
		}
		s.mu.Lock()
		// Checked under the lock that settle holds, so a canceled task never gains a card.
		if ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		s.open = append(s.open, card)
		s.mu.Unlock()
		// Nobody sits at a worker's terminal, so the push goes at once. One that fails still leaves the card on the queue.
		_ = s.push(ctx, card.entry)
		select {
		case reply, answered := <-card.done:
			if !answered {
				return
			}
			if kind == review && reply == accept {
				// A close that cannot be stored leaves the task open; its worker is asked again at the next start.
				_ = s.settle(task.ID, accept)
				return
			}
			// Retry sends the turn that failed again: the user's last answer may never have reached the session.
			if kind != failure || reply != retry {
				turn = reply
			}
		case <-ctx.Done():
			// The card goes with its worker, so a tap while hq stops is refused instead of logged and lost.
			s.release(func(h *held) bool { return h == card })
			return
		}
	}
}

// claude runs one headless Claude Code turn in dir, with the prompt on stdin, and decodes its typed result.
func claude(ctx context.Context, dir, prompt, schema string, result any, flags ...string) error {
	// Without --strict-mcp-config every turn would load the account's MCP tool schemas, hundreds of thousands of tokens.
	command := exec.CommandContext(ctx, "claude", slices.Concat([]string{
		"-p", "--strict-mcp-config", "--permission-prompts", "none", "--output-format", "json", "--json-schema", schema,
	}, flags)...)
	command.Dir, command.Stdin = dir, strings.NewReader(prompt)
	// The whole process group is stopped: a tool the turn started would outlive it and hold the output pipe open.
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGTERM) }
	command.WaitDelay = time.Second
	printed, err := command.Output()
	if ctx.Err() != nil && command.Process != nil {
		// A tool that ignored the request to stop is still in the group.
		_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return fmt.Errorf("claude: %w: %s", err, strings.TrimSpace(string(exit.Stderr)))
		}
		return fmt.Errorf("claude: %w", err)
	}
	var turn struct {
		Failed bool            `json:"is_error"`
		Text   string          `json:"result"`
		Typed  json.RawMessage `json:"structured_output"`
	}
	if err := json.Unmarshal(printed, &turn); err != nil {
		return fmt.Errorf("read claude output: %w", err)
	}
	if turn.Failed || len(turn.Typed) == 0 || string(turn.Typed) == "null" {
		return fmt.Errorf("claude gave no typed result: %s", turn.Text)
	}
	if err := json.Unmarshal(turn.Typed, result); err != nil {
		return fmt.Errorf("read claude result: %w", err)
	}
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
