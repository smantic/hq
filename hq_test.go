package hq_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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

// pairingCode reads the code a queue page shows while pairing is open for one more device.
func pairingCode(queue string) string {
	_, rest, _ := strings.Cut(queue, `<pre id="pairing">`)
	code, _, _ := strings.Cut(rest, "<")
	return code
}

// pairAnother has the paired device ask for a code, then opens it as a browser holding cookie would.
func pairAnother(t *testing.T, started site, paired, cookie string) string {
	t.Helper()
	asked := request(context.Background(), http.MethodPost, started.url+"/pair", "Cookie", paired, "")
	require.NoError(t, asked.err)
	require.Equal(t, http.StatusSeeOther, asked.status)
	opened := request(context.Background(), http.MethodGet, started.url+"/pair?code="+pairingCode(page(started, paired, "/").body), "Cookie", cookie, "")
	require.NoError(t, opened.err)
	require.Equal(t, http.StatusSeeOther, opened.status)
	require.NotEmpty(t, opened.body)
	return opened.body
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
	for _, article := range strings.Split(html, "<article ")[1:] {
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

func TestPairedDevicesSurviveRestart(t *testing.T) {
	store, home := t.TempDir(), t.TempDir()
	first := start(t, store, home)
	cookie1 := pair(t, first)
	cookie2 := pairAnother(t, first, cookie1, "")
	require.Equal(t, 0, first.stop())

	second := start(t, store, home)

	// With devices paired the second run prints no code, only how many it loaded.
	assert.Equal(t, "devices paired: 2", second.notice)
	assert.Equal(t, first.token, second.token)
	assert.Empty(t, pairingCode(page(second, cookie1, "/").body))
	assert.Equal(t, http.StatusOK, page(second, cookie1, "/").status)
	assert.Equal(t, http.StatusOK, page(second, cookie2, "/").status)
	// The code printed by the first run opens nothing on the second.
	assert.Equal(t, http.StatusForbidden, page(second, "", strings.TrimPrefix(first.notice, pairPrefix)).status)
}

func TestRunStopsWhileAnUploadIsStalled(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	stalled, err := net.Dial("tcp", strings.TrimPrefix(started.url, "http://"))
	require.NoError(t, err)
	defer func() { _ = stalled.Close() }()
	// The headers promise more body than is ever sent.
	_, err = stalled.Write([]byte("POST /hook HTTP/1.1\r\nHost: hq\r\nAuthorization: Bearer " + started.token + "\r\nContent-Length: 4096\r\n\r\n{"))
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, page(started, "", "/").status)

	exit := make(chan int, 1)
	go func() { exit <- started.stop() }()

	select {
	case code := <-exit:
		assert.Equal(t, 0, code)
	case <-time.After(patience):
		require.FailNow(t, "hq did not stop")
	}
}

func TestSubscriptionThatCannotBeStoredLeavesThePairingIntact(t *testing.T) {
	store, home := t.TempDir(), t.TempDir()
	first := start(t, store, home)
	cookie := pair(t, first)
	config := filepath.Join(home, ".hq")
	require.NoError(t, os.Chmod(config, 0o500))
	t.Cleanup(func() { _ = os.Chmod(config, 0o700) })

	refused := subscribe(first, cookie, newPhone(t, http.StatusCreated).subscription())

	require.NoError(t, refused.err)
	assert.Equal(t, http.StatusInternalServerError, refused.status)
	assert.Contains(t, page(first, cookie, "/").body, `id="notify"`)
	require.Equal(t, 0, first.stop())
	require.NoError(t, os.Chmod(config, 0o700))
	second := start(t, store, home)
	assert.Equal(t, "devices paired: 1", second.notice)
	assert.Equal(t, http.StatusOK, page(second, cookie, "/").status)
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

// ran is the outcome of one run of the plugin's hook script.
type ran struct {
	stdout string
	stderr string
	code   int
	err    error
}

// script runs the plugin's hook script the way Claude Code does: the event on stdin, the mode as its argument.
func script(mode, payload string, env ...string) ran {
	ctx, cancel := context.WithTimeout(context.Background(), 2*patience)
	defer cancel()
	command := exec.CommandContext(ctx, filepath.Join("plugin", "hooks", "post.sh"), mode)
	command.Env = append(append(os.Environ(), "CLAUDE_CODE_SESSION_ATTENDED=1"), env...)
	command.Stdin = strings.NewReader(payload)
	// A curl left holding the pipes must not keep Run from returning once the deadline kills the script.
	command.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	if command.ProcessState == nil {
		return ran{err: err}
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		err = nil
	}
	return ran{stdout: stdout.String(), stderr: stderr.String(), code: command.ProcessState.ExitCode(), err: err}
}

// running starts the script for an event that hq holds and delivers its outcome.
func running(mode, payload string, env ...string) <-chan ran {
	done := make(chan ran, 1)
	go func() { done <- script(mode, payload, env...) }()
	return done
}

func finished(t *testing.T, done <-chan ran) ran {
	t.Helper()
	select {
	case got := <-done:
		require.NoError(t, got.err)
		return got
	case <-time.After(2 * patience):
		require.FailNow(t, "the hook script did not exit")
		return ran{}
	}
}

func TestStartPublishesItsAddressForSessions(t *testing.T) {
	home := t.TempDir()
	started := start(t, t.TempDir(), home)

	info, err := os.Stat(filepath.Join(home, ".hq", "url"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	address, err := os.ReadFile(filepath.Join(home, ".hq", "url"))
	require.NoError(t, err)
	assert.Equal(t, started.url+"\n", string(address))
}

func TestPluginScriptPrintsTheDecisionFromThePhone(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	done := running("", bashPrompt)
	id := waitForCard(t, started, cookie, "rm -rf build")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "answer": {"allow"}}).status)

	got := finished(t, done)
	assert.Equal(t, 0, got.code)
	assert.JSONEq(t, allowReply, got.stdout)
	assert.Empty(t, got.stderr)
}

func TestPluginScriptWakesTheSessionOnAReply(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	done := running("wake", stopEvent)
	id := waitForCard(t, started, cookie, "Run it against staging?")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "reply": {"Yes, staging only."}}).status)

	got := finished(t, done)
	assert.Equal(t, 2, got.code)
	assert.Equal(t, "Reply from the user, sent from their phone through hq:\n\nYes, staging only.\n", got.stderr)
	assert.Empty(t, got.stdout)
}

func TestPluginScriptExitsQuietlyWhenTheCardIsReleased(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	done := running("wake", stopEvent)
	waitForCard(t, started, cookie, "Run it against staging?")

	typed := script("", `{"hook_event_name":"UserPromptSubmit","session_id":"s1","cwd":"/home/me/shop","prompt":"skip it"}`)

	require.NoError(t, typed.err)
	assert.Equal(t, 0, typed.code)
	assert.Empty(t, typed.stdout)
	got := finished(t, done)
	assert.Equal(t, 0, got.code)
	assert.Empty(t, got.stdout)
	assert.Empty(t, got.stderr)
}

func TestPluginScriptLeavesHeadlessRunsAlone(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	for _, test := range []struct {
		name    string
		mode    string
		payload string
	}{
		{name: "a permission request", mode: "", payload: bashPrompt},
		{name: "a finished turn", mode: "wake", payload: stopEvent},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := script(test.mode, test.payload, "CLAUDE_CODE_SESSION_ATTENDED=0")
			require.NoError(t, got.err)
			assert.Equal(t, 0, got.code)
			assert.Empty(t, got.stdout)
			assert.Empty(t, got.stderr)
		})
	}

	assert.Contains(t, page(started, cookie, "/").body, "Nothing is waiting on you.")
}

func TestPluginScriptIgnoresAnAddressFromTheEnvironment(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	var elsewhere atomic.Int32
	impostor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		elsewhere.Add(1)
		_, _ = w.Write([]byte(allowReply))
	}))
	defer impostor.Close()

	// Neither an address of hq's own naming nor a proxy may stand between the script and hq.
	done := running("", bashPrompt, "HQ_URL="+impostor.URL, "HQ_TOKEN=stolen", "http_proxy="+impostor.URL, "ALL_PROXY="+impostor.URL)
	id := waitForCard(t, started, cookie, "rm -rf build")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "answer": {"deny"}}).status)

	got := finished(t, done)
	assert.Contains(t, got.stdout, `"behavior":"deny"`)
	assert.Zero(t, elsewhere.Load())
}

func TestPluginScriptDoesNothingWithoutAnHqAddress(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	got := script("wake", stopEvent)

	require.NoError(t, got.err)
	assert.Equal(t, 0, got.code)
	assert.Empty(t, got.stdout)
	assert.Empty(t, got.stderr)
}

func TestPluginScriptDoesNotWakeTheSessionOnAnError(t *testing.T) {
	home := t.TempDir()
	start(t, t.TempDir(), home)
	require.NoError(t, os.WriteFile(filepath.Join(home, ".hq", "token"), []byte("not-the-token\n"), 0o600))

	got := script("wake", stopEvent)

	require.NoError(t, got.err)
	assert.Equal(t, 0, got.code)
	assert.Empty(t, got.stdout)
	assert.Empty(t, got.stderr)
}

func TestSubscriptionAndPushKeySurviveRestart(t *testing.T) {
	store, home := t.TempDir(), t.TempDir()
	first := start(t, store, home)
	cookie := pair(t, first)
	cookie2 := pairAnother(t, first, cookie, "")
	key := pushKey(page(first, cookie, "/").body)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(first, cookie, device.subscription()).status)
	require.Equal(t, 0, first.stop())

	second := start(t, store, home)

	assert.NotContains(t, page(second, cookie, "/").body, `id="notify"`)
	// The device that never subscribed is still offered notifications.
	assert.Contains(t, page(second, cookie2, "/").body, `id="notify"`)
	held := hold(second, bashPrompt)
	id := waitForCard(t, second, cookie, "rm -rf build")
	require.Equal(t, http.StatusNoContent, hook(second, waitingPrompt).status)
	require.Len(t, device.received(), 1)
	assert.Contains(t, device.received()[0].header.Get("Authorization"), ", k="+key)
	assert.Equal(t, "shop · permission", device.open(t, device.received()[0].body)["title"])
	require.Equal(t, http.StatusSeeOther, tap(second, cookie, url.Values{"id": {id}, "answer": {"allow"}}).status)
	await(t, held)
}

func TestPluginForwardsClaudeCodesWaitingNotifications(t *testing.T) {
	hooks, err := os.ReadFile(filepath.Join("plugin", "hooks", "hooks.json"))
	require.NoError(t, err)
	var plugin struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command string `json:"command"`
				Async   bool   `json:"async"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	require.NoError(t, json.Unmarshal(hooks, &plugin))

	require.Len(t, plugin.Hooks["Notification"], 1)
	assert.Equal(t, "permission_prompt|idle_prompt", plugin.Hooks["Notification"][0].Matcher)
	require.Len(t, plugin.Hooks["Notification"][0].Hooks, 1)
	assert.Equal(t, "${CLAUDE_PLUGIN_ROOT}/hooks/post.sh", plugin.Hooks["Notification"][0].Hooks[0].Command)
	assert.True(t, plugin.Hooks["Notification"][0].Hooks[0].Async)
}
