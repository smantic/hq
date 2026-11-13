package hq_test

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"hq"
)

const (
	pairPrefix = "pair a device at "
	patience   = 5 * time.Second
	tick       = 5 * time.Millisecond
)

// site is a running hq as a caller sees it: its address, its second start-up line and its session token.
type site struct {
	url    string
	notice string
	token  string
	store  string
	stop   func() int
}

type reply struct {
	status int
	body   string
	err    error
}

var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// start runs hq on a free port and reads the two lines it prints.
func start(t *testing.T, store, home string) site {
	t.Helper()
	t.Setenv("HOME", home)
	ctx, cancel := context.WithCancel(context.Background())
	reader, writer := io.Pipe()
	exit := make(chan int, 1)
	go func() {
		exit <- hq.Run(ctx, []string{"-port", "0", store}, hq.Options{Stdout: writer, Stderr: io.Discard})
		_ = writer.Close()
	}()
	var once sync.Once
	code := 0
	stop := func() int {
		once.Do(func() {
			cancel()
			code = <-exit
		})
		return code
	}
	t.Cleanup(func() { stop() })
	lines := bufio.NewReader(reader)
	listening, err := lines.ReadString('\n')
	require.NoError(t, err)
	notice, err := lines.ReadString('\n')
	require.NoError(t, err)
	token, err := os.ReadFile(filepath.Join(home, ".hq", "token"))
	require.NoError(t, err)
	return site{
		url:    strings.TrimSpace(strings.TrimPrefix(listening, "listening on ")),
		notice: strings.TrimSpace(notice),
		token:  strings.TrimSpace(string(token)),
		store:  store,
		stop:   stop,
	}
}

// pair opens the printed pairing link and returns the Cookie header the device then sends.
func pair(t *testing.T, started site) string {
	t.Helper()
	paired := request(context.Background(), http.MethodGet, started.url+strings.TrimPrefix(started.notice, pairPrefix), "", "", "")
	require.NoError(t, paired.err)
	require.Equal(t, http.StatusSeeOther, paired.status)
	require.NotEmpty(t, paired.body)
	return paired.body
}

// request makes one call and never asserts, so goroutines can use it. A Set-Cookie reply is returned as the body.
func request(ctx context.Context, method, target, header, value, body string) reply {
	call, err := http.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
	if err != nil {
		return reply{err: err}
	}
	if header != "" {
		call.Header.Set(header, value)
	}
	if method == http.MethodPost && !strings.HasPrefix(body, "{") {
		call.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	response, err := client.Do(call)
	if err != nil {
		return reply{err: err}
	}
	defer func() { _ = response.Body.Close() }()
	text, err := io.ReadAll(response.Body)
	if len(response.Cookies()) == 1 {
		return reply{status: response.StatusCode, body: response.Cookies()[0].Name + "=" + response.Cookies()[0].Value, err: err}
	}
	return reply{status: response.StatusCode, body: string(text), err: err}
}

// hook posts one event the way the plugin's script does.
func hook(started site, payload string) reply {
	return request(context.Background(), http.MethodPost, started.url+"/hook", "Authorization", "Bearer "+started.token, payload)
}

// hold posts an event that hq keeps open and delivers the eventual reply.
func hold(started site, payload string) <-chan reply {
	held := make(chan reply, 1)
	go func() { held <- hook(started, payload) }()
	return held
}

// await returns the reply to a held event, failing the test if none arrives.
func await(t *testing.T, held <-chan reply) reply {
	t.Helper()
	select {
	case got := <-held:
		require.NoError(t, got.err)
		return got
	case <-time.After(patience):
		require.FailNow(t, "the held hook request did not end")
		return reply{}
	}
}

func page(started site, cookie, path string) reply {
	return request(context.Background(), http.MethodGet, started.url+path, "Cookie", cookie, "")
}

// tap submits a card's form as the paired phone.
func tap(started site, cookie string, form url.Values) reply {
	return request(context.Background(), http.MethodPost, started.url+"/answer", "Cookie", cookie, form.Encode())
}

// card returns the id of the queue card whose text contains want, or "" when there is none.
func card(html, want string) string {
	for _, article := range strings.Split(html, "<article>")[1:] {
		if strings.Contains(article, want) {
			_, rest, _ := strings.Cut(article, `name="id" value="`)
			id, _, _ := strings.Cut(rest, `"`)
			return id
		}
	}
	return ""
}

// waitForCard returns the id of a card once hq is holding the request behind it.
func waitForCard(t *testing.T, started site, cookie, want string) string {
	t.Helper()
	var id string
	require.Eventually(t, func() bool {
		id = card(page(started, cookie, "/").body, want)
		return id != ""
	}, patience, tick)
	return id
}

func TestRunRejectsBadArguments(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = taken.Close() }()
	_, port, err := net.SplitHostPort(taken.Addr().String())
	require.NoError(t, err)

	for _, test := range []struct {
		name     string
		args     []string
		wantCode int
		wantErr  string
	}{
		{name: "no store", args: nil, wantCode: 2, wantErr: "usage: hq [-port 8700] <store>"},
		{name: "two stores", args: []string{"one", "two"}, wantCode: 2, wantErr: "usage: hq [-port 8700] <store>"},
		{name: "unknown flag", args: []string{"-nope", "store"}, wantCode: 2, wantErr: "flag provided but not defined"},
		{name: "store under a file", args: []string{file}, wantCode: 1, wantErr: "create store"},
		{name: "port in use", args: []string{"-port", port, t.TempDir()}, wantCode: 1, wantErr: "listen"},
	} {
		t.Run(test.name, func(t *testing.T) {
			// A run that wrongly starts serving ends at the deadline instead of hanging the suite.
			ctx, cancel := context.WithTimeout(context.Background(), patience)
			defer cancel()
			var stderr bytes.Buffer
			code := hq.Run(ctx, test.args, hq.Options{Stdout: io.Discard, Stderr: &stderr})
			assert.Equal(t, test.wantCode, code)
			assert.Contains(t, stderr.String(), test.wantErr)
		})
	}
}

func TestEmptyTokenFileIsRefused(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".hq"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".hq", "token"), []byte("\n"), 0o600))

	ctx, cancel := context.WithTimeout(context.Background(), patience)
	defer cancel()
	var stderr bytes.Buffer
	code := hq.Run(ctx, []string{"-port", "0", t.TempDir()}, hq.Options{Stdout: io.Discard, Stderr: &stderr})

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), "token is empty")
}

func TestStartCreatesAPrivateToken(t *testing.T) {
	home := t.TempDir()
	started := start(t, t.TempDir(), home)

	info, err := os.Stat(filepath.Join(home, ".hq", "token"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	assert.GreaterOrEqual(t, len(started.token), 26)
}

func TestPairedDeviceSurvivesRestart(t *testing.T) {
	store, home := t.TempDir(), t.TempDir()
	first := start(t, store, home)
	cookie := pair(t, first)
	require.Equal(t, 0, first.stop())

	second := start(t, store, home)

	assert.Equal(t, "a device is paired", second.notice)
	assert.Equal(t, first.token, second.token)
	assert.Equal(t, http.StatusOK, page(second, cookie, "/").status)
	// The code printed by the first run opens nothing on the second.
	assert.Equal(t, http.StatusForbidden, page(second, "", strings.TrimPrefix(first.notice, pairPrefix)).status)
}

func TestRunStopsWhileAHookIsHeld(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := hold(started, `{"hook_event_name":"Stop","session_id":"s1","cwd":"/home/me/shop","last_assistant_message":"Done with the import."}`)
	waitForCard(t, started, cookie, "Done with the import.")

	exit := make(chan int, 1)
	go func() { exit <- started.stop() }()

	select {
	case code := <-exit:
		assert.Equal(t, 0, code)
	case <-time.After(patience):
		require.FailNow(t, "hq did not stop")
	}
	<-held
}
