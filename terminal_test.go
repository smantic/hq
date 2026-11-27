package hq_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"hq"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	enter = "\r"
	down  = "\x1b[B"
)

// screen is what the terminal UI has drawn so far, safe to read while it draws.
type screen struct {
	mu   sync.Mutex
	seen bytes.Buffer
}

func (s *screen) Write(drawn []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen.Write(drawn)
}

func (s *screen) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seen.String()
}

// shows waits until the terminal UI has drawn want, after the last time it drew since, when since is given.
func (s *screen) shows(t *testing.T, want string, since ...string) {
	t.Helper()
	require.Eventually(t, func() bool {
		drawn := s.String()
		for _, earlier := range since {
			drawn = drawn[strings.LastIndex(drawn, earlier)+1:]
		}
		return strings.Contains(drawn, want)
	}, patience, tick)
}

// console is a terminal UI that runs against hq: keys typed into it, and what it draws.
type console struct {
	keys   io.Writer
	screen *screen
	cookie string
}

// terminal pairs a terminal UI with the started hq through the printed pairing link, from a home of its own, and runs it.
func terminal(t *testing.T, started site) console {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	// Handed over as a file, the pipe would be polled by a reader that races its own close when the UI quits.
	input, keys, err := os.Pipe()
	require.NoError(t, err)
	drawn := &screen{}
	ctx, cancel := context.WithCancel(context.Background())
	exit := make(chan int, 1)
	code := strings.TrimPrefix(started.notice, pairPrefix+"/pair?code=")
	go func() {
		exit <- hq.Terminal(ctx, []string{"-pair", code, started.url}, hq.Options{Stdin: struct{ io.Reader }{input}, Stdout: drawn, Stderr: drawn})
	}()
	t.Cleanup(func() {
		cancel()
		assert.Equal(t, 0, <-exit)
		_ = keys.Close()
	})
	drawn.shows(t, "waiting on you")
	stored, err := os.ReadFile(filepath.Join(home, ".config", "hq-tui"))
	require.NoError(t, err)
	_, cookie, _ := strings.Cut(strings.TrimSpace(string(stored)), " ")
	return console{keys, drawn, "hq=" + cookie}
}

func (c console) press(t *testing.T, keys ...string) {
	t.Helper()
	for _, key := range keys {
		_, err := io.WriteString(c.keys, key)
		require.NoError(t, err)
	}
}

func TestTerminalRejectsBadArguments(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	worker := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(worker, ".hq"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(worker, ".hq", "token"), []byte("secret\n"), 0o600))

	for _, test := range []struct {
		name    string
		home    string
		args    []string
		wantErr string
	}{
		{name: "no address", home: t.TempDir(), args: nil, wantErr: "usage: hq-tui"},
		{name: "two addresses", home: t.TempDir(), args: []string{started.url, started.url}, wantErr: "usage: hq-tui"},
		{name: "never paired", home: t.TempDir(), args: []string{started.url}, wantErr: "this terminal is not paired with " + started.url},
		{name: "a wrong pairing code", home: t.TempDir(), args: []string{"-pair", "WRONG", started.url}, wantErr: "pairing failed: this pairing link is not valid"},
		{name: "a machine hq's workers run on", home: worker, args: []string{"-pair", "WRONG", started.url}, wantErr: "a worker could read the terminal UI's device cookie"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("HOME", test.home)
			t.Setenv("XDG_CONFIG_HOME", "")
			var errors bytes.Buffer
			code := hq.Terminal(context.Background(), test.args, hq.Options{Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: &errors})
			assert.NotEqual(t, 0, code)
			assert.Contains(t, errors.String(), test.wantErr)
		})
	}
	_, err := os.Stat(filepath.Join(worker, ".config", "hq-tui"))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestTerminalAnswersACard(t *testing.T) {
	for _, test := range []struct {
		name string
		keys []string
		want string
	}{
		{name: "an option", keys: []string{enter, down, enter}, want: "<i>Leave</i> it"},
		{name: "a typed answer", keys: []string{enter, down, down, "Ask me next week", enter}, want: "Ask me next week"},
	} {
		t.Run(test.name, func(t *testing.T) {
			started := start(t, t.TempDir(), t.TempDir())
			held := ask(started, outsideAsk)
			console := terminal(t, started)
			console.screen.shows(t, "Move the media stack to lime?")

			console.press(t, test.keys...)

			answered := await(t, held)
			require.NoError(t, answered.err)
			assert.Equal(t, test.want, answered.body)
			console.screen.shows(t, "Answered.")
		})
	}
}

func TestTerminalFollowsTheQueueLive(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	console := terminal(t, started)
	console.screen.shows(t, "Nothing is waiting on you.")

	held := ask(started, outsideAsk)
	console.screen.shows(t, "Move the media stack to lime?")

	// Answered on another device, the card leaves the terminal's list too.
	id := waitForCard(t, started, console.cookie, "Move the media stack to lime?")
	require.Equal(t, http.StatusSeeOther, tap(started, console.cookie, map[string][]string{"id": {id}, "q0": {"Move it"}}).status)
	assert.Equal(t, "Move it", await(t, held).body)
	console.screen.shows(t, "Nothing is waiting on you.", "Move the media stack to lime?")
}

func TestTerminalAddsATask(t *testing.T) {
	agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo)
	console := terminal(t, started)

	// The repository box starts on the first repository the Tasks page offers.
	console.press(t, "n")
	console.screen.shows(t, repo)
	console.press(t, "Say hello from the terminal", enter, enter)

	console.screen.shows(t, "Task added.")
	assert.Contains(t, page(started, console.cookie, "/tasks").body, "Say hello from the terminal")
}
