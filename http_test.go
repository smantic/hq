package hq_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"html"
	"image/png"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"
	"uuid"

	chrome "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/network"
	chromepage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/smantic/dotfiles/judge"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/testsuite"
	"gvisor.dev/gvisor/pkg/tcpip"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"
)

const bashPrompt = `{"hook_event_name":"PermissionRequest","session_id":"s1","cwd":"/home/me/shop","tool_name":"Bash","tool_input":{"command":"rm -rf build","description":"Clear the build directory"}}`

// asking starts a task's worker and has it ask to push. It returns the worker's turn, its held prompt and the prompt's card.
func asking(t *testing.T, turns <-chan turn, started site, cookie, repo string) (turn, <-chan reply, string) {
	t.Helper()
	id := assign(t, started, cookie, greeting, repo)
	worker := begin(t, turns, id)
	held := hold(context.Background(), t, started, wants(id, worker.dir, "Bash", push))
	return worker, held, waitForCard(t, started, cookie, "git push origin main")
}

// needs is a worker's result that leaves report to the user, with options to choose from.
func needs(t *testing.T, report string, options ...string) string {
	t.Helper()
	result, err := json.Marshal(map[string]any{"status": "needs_decision", "report": report, "options": options})
	require.NoError(t, err)
	return typed(string(result))
}

// named makes a repository in a folder of that name.
func named(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.Rename(repository(t), dir))
	return dir
}

func TestSessionThatIsNoWorkerIsIgnored(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)

	for _, test := range []struct {
		name    string
		payload string
	}{
		{name: "a permission prompt", payload: bashPrompt},
		{name: "a question", payload: `{"hook_event_name":"PermissionRequest","session_id":"s1","cwd":"/home/me/shop","tool_name":"AskUserQuestion","tool_input":{"questions":[{"question":"Which database?","header":"Database","options":[{"label":"Postgres"},{"label":"SQLite"}]}]}}`},
		{name: "a turn that ends on a question", payload: `{"hook_event_name":"Stop","session_id":"s1","cwd":"/home/me/shop","last_assistant_message":"Migration written. Run it against staging?"}`},
		{name: "a prompt that has sat unanswered", payload: `{"hook_event_name":"Notification","session_id":"s1","cwd":"/home/me/shop","notification_type":"permission_prompt"}`},
		{name: "a blocked call", payload: event("PermissionDenied", "s1", "/home/me/shop", `{"command":"git push"}`)},
		{name: "a call about to run", payload: event("PreToolUse", "s1", "/home/me/shop", `{"command":"git push"}`)},
		{name: "an event hq has no use for", payload: `{"hook_event_name":"PreCompact","session_id":"s1"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			// A payload wrongly taken as a prompt would be held open, so the call is given a deadline.
			ctx, stop := context.WithTimeout(context.Background(), patience)
			defer stop()
			got := request(ctx, http.MethodPost, started.url+"/hook", "Authorization", "Bearer "+started.token, test.payload)
			require.NoError(t, got.err)
			// No reply leaves the session to its own terminal.
			assert.Equal(t, http.StatusNoContent, got.status)
			assert.Empty(t, got.body)
			assert.Contains(t, page(started, cookie, "/").body, "Nothing is waiting on you.")
		})
	}
	assert.Empty(t, device.received())
}

func TestAnswerIsValidated(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, greeting, repository(t))).print <- typed(askResult)
	questionID := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	_, held, permissionID := asking(t, turns, started, cookie, repository(t))

	for _, test := range []struct {
		name    string
		form    url.Values
		wantErr string
	}{
		{name: "label that was not offered", form: url.Values{"id": {questionID}, "q0": {"Semicolon"}}, wantErr: `"Semicolon" is not an answer on this card`},
		{name: "question left unanswered", form: url.Values{"id": {questionID}, "q0other": {"  "}}, wantErr: "choose one answer, or type your own"},
		{name: "two labels", form: url.Values{"id": {questionID}, "q0": {"Period", "Exclamation mark"}}, wantErr: "choose one answer, or type your own"},
		{name: "answer to a second question the card does not ask", form: url.Values{"id": {questionID}, "q0": {"Period"}, "q1": {"Exclamation mark"}}, wantErr: "answer only the questions on this card"},
		{name: "allow on a question", form: url.Values{"id": {questionID}, "q0": {"Period"}, "answer": {"allow"}}, wantErr: "answer only the questions on this card"},
		{name: "permission answer that is neither", form: url.Values{"id": {permissionID}, "answer": {"maybe"}}, wantErr: "the answer must be allow or deny"},
	} {
		t.Run(test.name, func(t *testing.T) {
			tapped := tap(started, cookie, test.form)
			assert.Equal(t, http.StatusBadRequest, tapped.status)
			assert.Contains(t, tapped.body, test.wantErr)
		})
	}

	// Rejected answers leave every card open and nothing in the log.
	queue := page(started, cookie, "/").body
	assert.Equal(t, questionID, card(queue, "Which mark should the greeting end with?"))
	assert.Equal(t, permissionID, card(queue, "git push origin main"))
	assert.Contains(t, page(started, cookie, "/log").body, "Nothing is logged yet. Your answers to cards, the answers the orchestrator gives for you, digests and reviews show here.")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {permissionID}, "answer": {"deny"}}).status)
	await(t, held)
}

func TestLogEntryLeadsWithTheStartOfWhatWasAsked(t *testing.T) {
	const report = "Migration written for the orders table and every index that hangs off it. Run it against staging?"
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, greeting, repository(t))).print <- needs(t, report, "Yes", "No")
	id := waitForCard(t, started, cookie, "against staging?")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "q0other": {"Yes, staging only."}}).status)

	// The entry is closed until it is tapped: the answer and the first line of what was asked show, cut to the width of
	// the page. The rest of what was asked shows once it is tapped.
	asked := report
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, "<summary>")
	assert.Contains(t, log, `<p class="answer">Yes, staging only.</p>`)
	assert.Contains(t, log, `<p class="about">`+asked+`</p>`)
	assert.Contains(t, log, "<pre>"+asked+"\n\nWhy this is yours to decide: Only you can say.</pre>")
	next(t, turns)
}

func TestRepeatedTapGetsTheSameResult(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	_, held, id := asking(t, turns, started, cookie, repository(t))
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "answer": {"allow"}}).status)
	await(t, held)

	for _, test := range []struct {
		name       string
		form       url.Values
		wantStatus int
	}{
		{name: "the same answer again", form: url.Values{"id": {id}, "answer": {"allow"}}, wantStatus: http.StatusSeeOther},
		{name: "a different answer", form: url.Values{"id": {id}, "answer": {"deny"}}, wantStatus: http.StatusConflict},
		{name: "a card that never existed", form: url.Values{"id": {"20260101-000000-nothere1"}, "answer": {"allow"}}, wantStatus: http.StatusConflict},
		{name: "an id that is a path", form: url.Values{"id": {"../../etc/passwd"}, "answer": {"allow"}}, wantStatus: http.StatusConflict},
		{name: "no id", form: url.Values{"answer": {"allow"}}, wantStatus: http.StatusConflict},
	} {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.wantStatus, tap(started, cookie, test.form).status)
		})
	}

	// The recorded answer is still the first one.
	assert.Contains(t, page(started, cookie, "/log").body, `<p class="answer">Allow</p>`)
}

func TestAbandonedHookRemovesItsCard(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repository(t))
	worker := begin(t, turns, id)
	ctx, abandon := context.WithCancel(context.Background())
	held := hold(ctx, t, started, wants(id, worker.dir, "Bash", push))
	waitForCard(t, started, cookie, "git push origin main")

	abandon()

	require.Error(t, (<-held).err)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/").body, "Nothing is waiting on you.")
	}, patience, tick)
}

// watch opens the event stream as a paired page does, and returns each line it sends.
func watch(t *testing.T, started site, cookie string) <-chan string {
	t.Helper()
	ctx, hangup := context.WithCancel(context.Background())
	t.Cleanup(hangup)
	call, err := http.NewRequestWithContext(ctx, http.MethodGet, started.url+"/events", nil)
	require.NoError(t, err)
	call.Header.Set("Cookie", cookie)
	response, err := client.Do(call)
	require.NoError(t, err)
	t.Cleanup(func() { _ = response.Body.Close() })
	require.Equal(t, "text/event-stream", response.Header.Get("Content-Type"))
	lines := make(chan string)
	go func() {
		defer close(lines)
		for scanner := bufio.NewScanner(response.Body); scanner.Scan(); {
			select {
			case lines <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	return lines
}

// told fails the test unless the stream says, within patience, that something changed.
func told(t *testing.T, lines <-chan string) {
	t.Helper()
	for {
		select {
		case line, open := <-lines:
			require.True(t, open)
			// Each event ends with an empty line.
			if line == "" {
				continue
			}
			assert.Equal(t, "data: change", line)
			return
		case <-time.After(patience):
			require.FailNow(t, "the event stream sent nothing")
		}
	}
}

func TestEventStreamSaysWhenACardOrATaskChanges(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	// The page script renews each list marked live, and finds an item that stays by its id.
	assert.Contains(t, page(started, cookie, "/").body, `<div id="cards" data-live>`)
	assert.Contains(t, page(started, cookie, "/tasks").body, `<div id="open" data-live>`)
	assert.Contains(t, page(started, cookie, "/tasks").body, `<div id="closed" data-live>`)
	assert.Contains(t, page(started, cookie, "/workers").body, `<div id="working" data-live>`)
	lines := watch(t, started, cookie)
	// The first line comes as the stream opens.
	told(t, lines)

	id := assign(t, started, cookie, greeting, repository(t))
	told(t, lines)
	worker := begin(t, turns, id)
	held := hold(context.Background(), t, started, wants(id, worker.dir, "Bash", push))
	told(t, lines)
	require.NoError(t, tap(started, cookie, url.Values{"id": {waitForCard(t, started, cookie, "git push origin main")}, "answer": {"allow"}}).err)
	told(t, lines)
	await(t, held)

	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)
	told(t, lines)
	stopped(t, worker)
}

func TestEventStreamKeepsSayingWhileAWorkerWorks(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repository(t))
	worker := begin(t, turns, id)
	lines := watch(t, started, cookie)
	told(t, lines)

	// Nothing is asked or answered while the worker runs, and what it is doing can still change.
	told(t, lines)

	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)
	stopped(t, worker)
}

func TestAccessIsChecked(t *testing.T) {
	turns := agents(t)
	repo, fresh := repository(t), uuid.New().String()
	started := start(t, t.TempDir(), t.TempDir())
	pairing := strings.TrimPrefix(started.notice, pairPrefix)
	require.Equal(t, http.StatusForbidden, page(started, "", "/pair?code=wrong").status)
	cookie := pair(t, started)

	for _, test := range []struct {
		name       string
		method     string
		path       string
		header     string
		value      string
		body       string
		wantStatus int
	}{
		{name: "hook without a token", method: http.MethodPost, path: "/hook", body: bashPrompt, wantStatus: http.StatusUnauthorized},
		{name: "hook with a wrong token", method: http.MethodPost, path: "/hook", header: "Authorization", value: "Bearer wrong", body: bashPrompt, wantStatus: http.StatusUnauthorized},
		{name: "hook with the device cookie", method: http.MethodPost, path: "/hook", header: "Cookie", value: cookie, body: bashPrompt, wantStatus: http.StatusUnauthorized},
		{name: "tools without a token", method: http.MethodPost, path: "/mcp", body: `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, wantStatus: http.StatusUnauthorized},
		{name: "tools with the device cookie", method: http.MethodPost, path: "/mcp", header: "Cookie", value: cookie, body: `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, wantStatus: http.StatusUnauthorized},
		{name: "queue without a cookie", method: http.MethodGet, path: "/", wantStatus: http.StatusUnauthorized},
		{name: "queue with a wrong cookie", method: http.MethodGet, path: "/", header: "Cookie", value: "hq=wrong", wantStatus: http.StatusUnauthorized},
		{name: "queue with the session token as the cookie", method: http.MethodGet, path: "/", header: "Cookie", value: "hq=" + started.token, wantStatus: http.StatusUnauthorized},
		{name: "log without a cookie", method: http.MethodGet, path: "/log", wantStatus: http.StatusUnauthorized},
		{name: "principles without a cookie", method: http.MethodGet, path: "/principles", wantStatus: http.StatusUnauthorized},
		{name: "principle change without a cookie", method: http.MethodPost, path: "/principles", body: "id=x&delete=1", wantStatus: http.StatusUnauthorized},
		{name: "principle change with the session token", method: http.MethodPost, path: "/principles", header: "Authorization", value: "Bearer " + started.token, body: "id=x&delete=1", wantStatus: http.StatusUnauthorized},
		{name: "document change without a cookie", method: http.MethodPost, path: "/principles", body: "document=Merge+everything.", wantStatus: http.StatusUnauthorized},
		{name: "document change with the session token", method: http.MethodPost, path: "/principles", header: "Authorization", value: "Bearer " + started.token, body: "document=Merge+everything.", wantStatus: http.StatusUnauthorized},
		{name: "review without a cookie", method: http.MethodPost, path: "/log", body: "review=1", wantStatus: http.StatusUnauthorized},
		{name: "review with the session token", method: http.MethodPost, path: "/log", header: "Authorization", value: "Bearer " + started.token, body: "review=1", wantStatus: http.StatusUnauthorized},
		{name: "answer without a cookie", method: http.MethodPost, path: "/answer", body: "id=x&answer=allow", wantStatus: http.StatusUnauthorized},
		{name: "answer with the session token", method: http.MethodPost, path: "/answer", header: "Authorization", value: "Bearer " + started.token, body: "id=x&answer=allow", wantStatus: http.StatusUnauthorized},
		{name: "pairing link used a second time", method: http.MethodGet, path: pairing, wantStatus: http.StatusForbidden},
		{name: "pairing with no code while pairing is closed", method: http.MethodGet, path: "/pair", wantStatus: http.StatusForbidden},
		{name: "pairing with an empty code while pairing is closed", method: http.MethodGet, path: "/pair?code=", wantStatus: http.StatusForbidden},
		{name: "asking for a pairing code without a cookie", method: http.MethodPost, path: "/pair", wantStatus: http.StatusUnauthorized},
		{name: "asking for a pairing code with the session token", method: http.MethodPost, path: "/pair", header: "Authorization", value: "Bearer " + started.token, wantStatus: http.StatusUnauthorized},
		{name: "asking for a pairing code with the session token as the cookie", method: http.MethodPost, path: "/pair", header: "Cookie", value: "hq=" + started.token, wantStatus: http.StatusUnauthorized},
		{name: "tasks without a cookie", method: http.MethodGet, path: "/tasks", wantStatus: http.StatusUnauthorized},
		{name: "workers without a cookie", method: http.MethodGet, path: "/workers", wantStatus: http.StatusUnauthorized},
		{name: "workers with the session token as the cookie", method: http.MethodGet, path: "/workers", header: "Cookie", value: "hq=" + started.token, wantStatus: http.StatusUnauthorized},
		{name: "tasks with the session token as the cookie", method: http.MethodGet, path: "/tasks", header: "Cookie", value: "hq=" + started.token, wantStatus: http.StatusUnauthorized},
		{name: "share without a cookie", method: http.MethodPost, path: "/workers", body: "dir=" + repo + "&shown=&share=5", wantStatus: http.StatusUnauthorized},
		{name: "share with the session token as the cookie", method: http.MethodPost, path: "/workers", header: "Cookie", value: "hq=" + started.token, body: "dir=" + repo + "&shown=&share=5", wantStatus: http.StatusUnauthorized},
		{name: "new task without a cookie", method: http.MethodPost, path: "/tasks", body: "id=" + fresh + "&text=Tidy&dir=" + repo, wantStatus: http.StatusUnauthorized},
		{name: "cancel with the session token", method: http.MethodPost, path: "/tasks", header: "Authorization", value: "Bearer " + started.token, body: "cancel=" + fresh, wantStatus: http.StatusUnauthorized},
		{name: "new task with the session token as the cookie", method: http.MethodPost, path: "/tasks", header: "Cookie", value: "hq=" + started.token, body: "id=" + fresh + "&text=Tidy&dir=" + repo, wantStatus: http.StatusUnauthorized},
		{name: "message without a cookie", method: http.MethodPost, path: "/chat", body: "id=" + fresh + "&message=Tidy", wantStatus: http.StatusUnauthorized},
		{name: "message with the session token", method: http.MethodPost, path: "/chat", header: "Authorization", value: "Bearer " + started.token, body: "id=" + fresh + "&message=Tidy", wantStatus: http.StatusUnauthorized},
		{name: "clear with the session token", method: http.MethodPost, path: "/chat", header: "Authorization", value: "Bearer " + started.token, body: "clear=" + fresh, wantStatus: http.StatusUnauthorized},
		{name: "chat without a cookie", method: http.MethodGet, path: "/chat", wantStatus: http.StatusUnauthorized},
		{name: "chat with the session token as the cookie", method: http.MethodGet, path: "/chat", header: "Cookie", value: "hq=" + started.token, wantStatus: http.StatusUnauthorized},
		{name: "events without a cookie", method: http.MethodGet, path: "/events", wantStatus: http.StatusUnauthorized},
		{name: "events with the session token as the cookie", method: http.MethodGet, path: "/events", header: "Cookie", value: "hq=" + started.token, wantStatus: http.StatusUnauthorized},
		{name: "queue with the paired cookie", method: http.MethodGet, path: "/", header: "Cookie", value: cookie, wantStatus: http.StatusOK},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := request(context.Background(), test.method, started.url+test.path, test.header, test.value, test.body)
			require.NoError(t, got.err)
			assert.Equal(t, test.wantStatus, got.status)
		})
	}
	assert.Contains(t, page(started, cookie, "/tasks").body, "No open tasks.")
	assert.Empty(t, turns)
}

func TestPairingSetsACookieTheBrowserKeepsPrivate(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())

	response, err := client.Get(started.url + strings.TrimPrefix(started.notice, pairPrefix))

	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.Len(t, response.Cookies(), 1)
	assert.True(t, response.Cookies()[0].Secure)
	assert.True(t, response.Cookies()[0].HttpOnly)
	assert.Equal(t, http.SameSiteStrictMode, response.Cookies()[0].SameSite)
	assert.Equal(t, "/", response.Header.Get("Location"))
}

func TestPairedDeviceOpensPairingForOneMoreDevice(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	// Pairing is closed once a device is paired, and the queue offers to open it.
	closed := page(started, cookie, "/").body
	require.Empty(t, pairingCode(closed))
	assert.Contains(t, closed, `<form method="post" action="/pair">`)

	asked := request(context.Background(), http.MethodPost, started.url+"/pair", "Cookie", cookie, "")

	require.NoError(t, asked.err)
	assert.Equal(t, http.StatusSeeOther, asked.status)
	opened := page(started, cookie, "/").body
	code := pairingCode(opened)
	require.Len(t, code, 26)
	assert.NotContains(t, started.notice, code)
	assert.NotContains(t, opened, `action="/pair"`)
	assert.Contains(t, opened, `<svg id="qr"`)
	assert.NotContains(t, closed, `<svg id="qr"`)
	// The code pairs one device, then pairing is closed again.
	assert.Equal(t, http.StatusSeeOther, page(started, "", "/pair?code="+code).status)
	assert.Equal(t, http.StatusForbidden, page(started, "", "/pair?code="+code).status)
	assert.Empty(t, pairingCode(page(started, cookie, "/").body))
}

func TestSecondDeviceAnswersBesideTheFirst(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie1 := pair(t, started)

	cookie2 := pairAnother(t, started, cookie1, "")

	_, held, id := asking(t, turns, started, cookie1, repository(t))
	assert.Equal(t, id, card(page(started, cookie2, "/").body, "git push origin main"))
	require.Equal(t, http.StatusSeeOther, tap(started, cookie2, url.Values{"id": {id}, "answer": {"allow"}}).status)
	assert.JSONEq(t, allowed, await(t, held).body)
	assert.Empty(t, card(page(started, cookie1, "/").body, "git push origin main"))
	assert.Contains(t, page(started, cookie1, "/log").body, `<p class="answer">Allow</p>`)
}

func TestPairingAgainReplacesTheBrowsersOldCookie(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie1 := pair(t, started)

	cookie2 := pairAnother(t, started, cookie1, cookie1)

	assert.Equal(t, http.StatusUnauthorized, page(started, cookie1, "/").status)
	assert.Equal(t, http.StatusOK, page(started, cookie2, "/").status)
}

func TestAnswerFromAnotherPageIsRefused(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	_, held, id := asking(t, turns, started, cookie, repository(t))
	// post sends the paired cookie with one header a browser adds to say where the posting page lives.
	post := func(header, value string) int {
		sent, err := http.NewRequest(http.MethodPost, started.url+"/answer", strings.NewReader(url.Values{"id": {id}, "answer": {"allow"}}.Encode()))
		require.NoError(t, err)
		sent.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		sent.Header.Set("Cookie", cookie)
		sent.Header.Set(header, value)
		response, err := client.Do(sent)
		require.NoError(t, err)
		require.NoError(t, response.Body.Close())
		return response.StatusCode
	}

	for _, test := range []struct {
		name   string
		header string
		value  string
	}{
		{name: "a page on a sibling port or host of the same site", header: "Sec-Fetch-Site", value: "same-site"},
		{name: "a page on another site", header: "Sec-Fetch-Site", value: "cross-site"},
		{name: "an older browser on another origin", header: "Origin", value: "https://elsewhere.example"},
	} {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, http.StatusForbidden, post(test.header, test.value))
			assert.Equal(t, id, card(page(started, cookie, "/").body, "git push origin main"))
		})
	}

	// The same post from hq's own page is taken.
	assert.Equal(t, http.StatusSeeOther, post("Sec-Fetch-Site", "same-origin"))
	assert.JSONEq(t, allowed, await(t, held).body)
}

func TestPagesRunShowAndSendOnlyWhatHqServes(t *testing.T) {
	// Scripts, styles, pictures, connections and forms reach hq alone, and no other page may frame one of hq's.
	policy := "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; " +
		"manifest-src 'self'; worker-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
	started := start(t, t.TempDir(), t.TempDir())
	unpaired, err := client.Get(started.url + "/")
	require.NoError(t, err)
	require.NoError(t, unpaired.Body.Close())
	assert.Equal(t, policy, unpaired.Header.Get("Content-Security-Policy"))
	cookie := pair(t, started)

	for _, path := range []string{"/", "/log", "/tasks", "/workers", "/chat", "/principles"} {
		sent, err := http.NewRequest(http.MethodGet, started.url+path, nil)
		require.NoError(t, err)
		sent.Header.Set("Cookie", cookie)
		response, err := client.Do(sent)
		require.NoError(t, err)
		require.NoError(t, response.Body.Close())
		require.Equal(t, http.StatusOK, response.StatusCode)
		assert.Equal(t, policy, response.Header.Get("Content-Security-Policy"))
	}
}

// axe is axe-core, the accessibility checker, as Deque publishes it.
//
//go:embed testdata/axe.min.js
var axe string

// pages lists each page of hq's with the name its pictures take.
var pages = []struct{ path, name string }{
	{"/", "queue"}, {"/tasks", "tasks"}, {"/workers", "workers"}, {"/log", "log"}, {"/chat", "chat"}, {"/principles", "principles"},
	{"/nowhere", "missing"},
}

// screens are the sizes each page is drawn at: a phone as narrow as WCAG's rule on reflow asks a page to fit, and a laptop.
var screens = []struct {
	name          string
	width, height int64
	scale         float64
}{
	{"phone", 320, 640, 2},
	{"desktop", 1280, 800, 1},
}

// browser opens a tab in Chromium on the device the cookie pairs.
func browser(t *testing.T, started site, cookie string) context.Context {
	t.Helper()
	// Drawn without a GPU, each part of a page whole before it is shown, so the same page gives the same pixels.
	allocated, closed := chromedp.NewExecAllocator(context.Background(), append(chromedp.DefaultExecAllocatorOptions[:], chromedp.NoSandbox,
		chromedp.DisableGPU, chromedp.Flag("disable-partial-raster", true), chromedp.Flag("run-all-compositor-stages-before-draw", true),
		chromedp.Flag("force-color-profile", "srgb"), chromedp.Flag("font-render-hinting", "none"), chromedp.Flag("disable-lcd-text", true),
	)...)
	t.Cleanup(closed)
	tab, stop := chromedp.NewContext(allocated)
	t.Cleanup(stop)
	name, value, _ := strings.Cut(cookie, "=")
	_, err := chromedp.Call(tab, network.SetCookie, network.SetCookieParams{Name: name, Value: value, URL: started.url})
	require.NoError(t, err)
	return tab
}

// drawn runs hq with what its pages hold most days: tasks, a question, a prompt, work left to the user, a message and
// principles. It opens each page in Chromium at each size, checks it when checked is set, and returns its pictures.
func drawn(t *testing.T, checked bool) map[string][]byte {
	t.Helper()
	turns := agents(t)
	store := t.TempDir()
	// A repository's goals show on the Tasks page, here one met from the start.
	planned, counted := named(t, "garden"), filepath.Join(t.TempDir(), "read")
	goals(t, planned, counted)
	started := start(t, store, t.TempDir(), "-repo", planned)
	cookie := pair(t, started)
	commandments := "# Commandments\n"
	for rule := range 30 {
		commandments += fmt.Sprintf("\n%d. **You must keep rule %d.** It binds in every task, every project and every language.\n", rule+1, rule+1)
	}
	require.NoError(t, os.WriteFile(filepath.Join(store, "principles", "COMMANDMENTS.md"), []byte(commandments), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(store, "chat", uuid.New().String()+".md"), []byte("---\nkind: principle\ncreated: 2026-01-02T03:04:05Z\nanswered: 2026-01-02T03:04:05Z\nby: import\n---\n\n"+sleepFile), 0o600))
	greet := named(t, "greet")
	begin(t, turns, assign(t, started, cookie, greeting, greet)).print <- typed(askResult)
	waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	asking(t, turns, started, cookie, named(t, "shop"))
	// A repository whose name has no place to break still fits the narrowest phone.
	reviewed := begin(t, turns, assign(t, started, cookie, greetingTask, named(t, "familyrecipesandhouseholdnotesarchive")))
	commit(t, reviewed.dir, "greet.go", greetingCode)
	// A report longer than a card shows at once is scrolled inside it.
	report, err := json.Marshal(map[string]any{"status": "done", "report": strings.Repeat("go test ./... passes.\n", 40), "options": []string{}})
	require.NoError(t, err)
	reviewed.print <- typed(string(report))
	waitForCard(t, started, cookie, "no GitHub Actions workflow checks this work")
	// A worker that stops short raises a failure card, and an agent's task an approval card.
	begin(t, turns, assign(t, started, cookie, greeting, named(t, "notes"))).print <- typed(`{"status":"blocked","report":"Waiting on CI","options":[]}`)
	waitForCard(t, started, cookie, "The worker stopped without finishing its work or asking you anything.")
	delegated(t, started, "Say goodbye as well", greet)
	waitForCard(t, started, cookie, "Say goodbye as well")
	sent := say(started, cookie, uuid.New().String(), "Keep every page usable on a phone.")
	next(t, turns).print <- typed(noted)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	// A share is logged, so the Log page is drawn with an entry.
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, greet, "", "12.5").status)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<b>garden</b> <span>1 goal, 1 met</span>")
	}, patience, tick)
	tab := browser(t, started, cookie)
	// Each page records what its content security policy refused, from before its first line runs.
	_, err = chromedp.Call(tab, chromepage.AddScriptToEvaluateOnNewDocument, chromepage.AddScriptToEvaluateOnNewDocumentParams{
		Source: `window.refused = []; document.addEventListener("securitypolicyviolation", event => refused.push(event.violatedDirective + " " + event.blockedURI))`,
	})
	require.NoError(t, err)
	// The same look draws the same bytes: each time reads as the page words it, at one fixed moment, also in a header
	// the page renews, and no folder this run made shows.
	steady := `const steady = () => { for (const time of document.querySelectorAll("time")) { const shown = time.textContent` +
		`.replace(/under a second|\d+ (second|minute|hour|day)s?/, "4 minutes")` +
		`.replace(/[A-Z][a-z]{2} \d{1,2} at \d{1,2}:\d{2} [AP]M/, "Dec 24 at 12:00 PM")` +
		`.replace(/[A-Z][a-z]{2} \d{1,2}, \d{4}/, "Dec 24, 2026"); if (shown !== time.textContent) time.textContent = shown } }; ` +
		`steady(); new MutationObserver(steady).observe(document.body, {subtree: true, childList: true, characterData: true}); `
	folders := regexp.QuoteMeta(filepath.Dir(store)) + `/\d+`
	pictures := map[string][]byte{}
	for _, shown := range pages {
		for _, size := range screens {
			require.NoError(t, chromedp.Do(tab,
				chromedp.EmulateViewport(size.width, size.height, chromedp.EmulateScale(size.scale)),
				chromedp.Navigate(started.url+shown.path),
			))
			if checked {
				t.Run(shown.name+" on a "+size.name, func(t *testing.T) {
					_, err := chromedp.Run(tab, chromedp.Evaluate[bool](axe+";true"))
					require.NoError(t, err)
					violations, err := chromedp.Run(tab, chromedp.Evaluate[[]string](
						`axe.run({runOnly: {type: "tag", values: ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"]}})`+
							`.then(found => [...found.violations, ...found.incomplete.filter(rule => rule.id === "color-contrast")]`+
							`.map(rule => rule.id + ": " + rule.nodes.map(node => node.target.join(" ")).join(", ")))`,
						chromedp.EvalAwaitPromise,
					))
					require.NoError(t, err)
					assert.Empty(t, violations)
					// axe does not measure a box's hint, which is the only words some boxes show, so it is measured here.
					faint, err := chromedp.Run(tab, chromedp.Evaluate[[]string](`const shade = color => { `+
						`const [red, green, blue] = color.match(/[\d.]+/g).slice(0, 3).map(part => part / 255)`+
						`.map(part => part <= 0.04045 ? part / 12.92 : ((part + 0.055) / 1.055) ** 2.4); `+
						`return 0.2126 * red + 0.7152 * green + 0.0722 * blue + 0.05 }; `+
						`[...document.querySelectorAll("[placeholder]")].filter(box => box.offsetParent).filter(box => { `+
						`let back = box; while (getComputedStyle(back).backgroundColor.endsWith(", 0)")) back = back.parentElement; `+
						`const [hint, under] = [getComputedStyle(box, "::placeholder").color, `+
						`getComputedStyle(back).backgroundColor].map(shade); `+
						`return Math.max(hint, under) / Math.min(hint, under) < 4.5 }).map(box => box.placeholder)`))
					require.NoError(t, err)
					assert.Empty(t, faint)
					// A box with no label of its own is spoken by a name that holds the words it shows, so saying them reaches it.
					unnamed, err := chromedp.Run(tab, chromedp.Evaluate[[]string](`[...document.querySelectorAll("[placeholder]")]`+
						`.filter(box => box.offsetParent && !box.labels.length && !(box.getAttribute("aria-label") ?? box.placeholder)`+
						`.toLowerCase().includes(box.placeholder.toLowerCase())).map(box => box.placeholder)`))
					require.NoError(t, err)
					assert.Empty(t, unnamed)
					refused, err := chromedp.Run(tab, chromedp.Evaluate[[]string](`refused`))
					require.NoError(t, err)
					assert.Empty(t, refused)
					overflow, err := chromedp.Run(tab, chromedp.Evaluate[int](`document.documentElement.scrollWidth - innerWidth`))
					require.NoError(t, err)
					assert.LessOrEqual(t, overflow, 0)
					// Answers side by side start their names on the same line.
					uneven, err := chromedp.Run(tab, chromedp.Evaluate[[]string](`const rows = {}; `+
						`for (const button of document.querySelectorAll("form > button")) { const name = button.firstChild; `+
						`if (!button.offsetParent || name?.nodeType !== Node.TEXT_NODE || !name.textContent.trim()) continue; `+
						`const drawn = document.createRange(); drawn.selectNodeContents(name); `+
						`(rows[button.getBoundingClientRect().top] ??= []).push([name.textContent.trim(), drawn.getBoundingClientRect().top]); } `+
						`Object.values(rows).filter(row => new Set(row.map(([, top]) => Math.round(top))).size > 1)`+
						`.map(row => row.map(([name]) => name).join(" and "))`))
					require.NoError(t, err)
					assert.Empty(t, uneven)
					// A heading's first chip or name starts at its edge, with no blank space before it.
					indented, err := chromedp.Run(tab, chromedp.Evaluate[[]string](`[...document.querySelectorAll("article header")]`+
						`.filter(header => header.offsetParent).filter(header => { const starts = [...header.children]`+
						`.map(part => part.getBoundingClientRect()).filter(box => box.width).map(box => box.left); `+
						`return starts.length && Math.min(...starts) - header.getBoundingClientRect().left > 1; })`+
						`.map(header => header.textContent.trim())`))
					require.NoError(t, err)
					assert.Empty(t, indented)
					// A page's count sits right above the list it counts, nearer to it than to what is above.
					apart, err := chromedp.Run(tab, chromedp.Evaluate[string](`(() => { const summary = document.getElementById("summary"), `+
						`count = summary?.querySelector(".status"); if (!count) return ""; `+
						`const list = summary.nextElementSibling.querySelector("article"), above = summary.previousElementSibling, `+
						`drawn = count.getBoundingClientRect(); return list && (!above || list.getBoundingClientRect().top - drawn.bottom < `+
						`drawn.top - above.getBoundingClientRect().bottom) ? "" : count.textContent })()`))
					require.NoError(t, err)
					assert.Empty(t, apart)
					// Each place the Tab key lands shows that it has the focus, and is not under the tabs.
					var unseen []string
					for range 40 {
						require.NoError(t, chromedp.Do(tab, chromedp.KeyEvent("\t")))
						at, err := chromedp.Run(tab, chromedp.Evaluate[string](`(() => { const focused = document.activeElement, `+
							`drawn = focused.getBoundingClientRect(), tabs = document.querySelector("nav").getBoundingClientRect(); `+
							`return focused === document.body || getComputedStyle(focused).outlineStyle !== "none" && `+
							`(focused.closest("nav") || drawn.bottom <= tabs.top || drawn.top >= tabs.bottom) ? "" : focused.outerHTML.slice(0, 80) })()`))
						require.NoError(t, err)
						if at != "" {
							unseen = append(unseen, at)
						}
					}
					assert.Empty(t, unseen)
				})
			}
			// A page longer than the screen is drawn a screen at a time, as a phone shows it.
			height, err := chromedp.Run(tab, chromedp.Evaluate[int](`document.activeElement.blur(); `+steady+
				`for (const walk = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT); walk.nextNode();) `+
				`walk.currentNode.nodeValue = walk.currentNode.nodeValue.replace(new RegExp(`+strconv.Quote(folders)+`, "g"), "/home/you"); `+
				`document.documentElement.scrollHeight`))
			require.NoError(t, err)
			for at := 0; at*int(size.height) < height; at++ {
				_, err := chromedp.Run(tab, chromedp.Evaluate[bool](fmt.Sprintf(`scrollTo(0, %d); `, at*int(size.height))+
					`new Promise(done => requestAnimationFrame(() => requestAnimationFrame(() => done(true))))`, chromedp.EvalAwaitPromise))
				require.NoError(t, err)
				picture, err := chromedp.Run(tab, chromedp.CaptureScreenshot())
				require.NoError(t, err)
				pictures[fmt.Sprintf("%s-%s-%d.png", shown.name, size.name, at+1)] = picture
			}
		}
	}
	return pictures
}

func TestEveryPageWorksOnAPhoneAndForEveryone(t *testing.T) {
	pictures := drawn(t, true)

	// hq tells a change that shows on a page by its pictures, so a second hq with the same tasks draws the same ones.
	again := drawn(t, false)
	digests := func(pictures map[string][]byte) map[string]string {
		sums := map[string]string{}
		for name, picture := range pictures {
			sums[name] = fmt.Sprintf("%x", sha256.Sum256(picture))
		}
		return sums
	}
	assert.Equal(t, digests(pictures), digests(again))
	// SCREENS names the folder .github/scripts/screens keeps the pictures in.
	if folder := os.Getenv("SCREENS"); folder != "" {
		for name, picture := range pictures {
			require.NoError(t, os.WriteFile(filepath.Join(folder, name), picture, 0o600))
		}
	}
}

func TestQueueRendersWhileCardsAreAnswered(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repository(t))
	worker := begin(t, turns, id)
	const cards = 12
	held, ids := make([]<-chan reply, 0, cards), make([]string, 0, cards)
	for step := range cards {
		command := fmt.Sprintf("make step%02d", step)
		held = append(held, hold(context.Background(), t, started, wants(id, worker.dir, "Bash", `{"command":"`+command+`"}`)))
		ids = append(ids, waitForCard(t, started, cookie, command))
	}
	stop, pages := make(chan struct{}), make(chan int)
	go func() {
		worst := http.StatusOK
		for {
			select {
			case <-stop:
				pages <- worst
				return
			default:
				worst = max(worst, page(started, cookie, "/").status)
			}
		}
	}()

	for _, id := range ids {
		require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "answer": {"allow"}}).status)
	}

	close(stop)
	assert.Equal(t, http.StatusOK, <-pages)
	for _, waiting := range held {
		assert.JSONEq(t, allowed, await(t, waiting).body)
	}
	assert.Contains(t, page(started, cookie, "/").body, "Nothing is waiting on you.")
}

func TestHookRejectsBadPayloads(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	for _, test := range []struct {
		name    string
		payload string
		wantErr string
	}{
		{name: "not JSON", payload: `{"hook_event_name":`, wantErr: "bad hook payload"},
		{name: "no session id", payload: `{"hook_event_name":"PermissionRequest","tool_name":"Bash","tool_input":{"command":"ls"}}`, wantErr: "bad hook payload"},
		{name: "text after the JSON", payload: bashPrompt + ` and more`, wantErr: "bad hook payload"},
	} {
		t.Run(test.name, func(t *testing.T) {
			// A payload wrongly taken as a prompt would be held open, so the call is given a deadline.
			ctx, cancel := context.WithTimeout(context.Background(), patience)
			defer cancel()
			got := request(ctx, http.MethodPost, started.url+"/hook", "Authorization", "Bearer "+started.token, test.payload)
			require.NoError(t, got.err)
			assert.Equal(t, http.StatusBadRequest, got.status)
			assert.Contains(t, got.body, test.wantErr)
		})
	}

	assert.Contains(t, page(started, cookie, "/").body, "Nothing is waiting on you.")
}

func TestCardTextIsShownAsText(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, greeting, repository(t))).print <- needs(t, "<script>alert(1)</script>", "<i>Yes</i>")
	id := waitForCard(t, started, cookie, "alert(1)")

	queue := page(started, cookie, "/").body

	assert.Contains(t, queue, "&lt;script&gt;alert(1)&lt;/script&gt;")
	assert.NotContains(t, queue, "<script>alert(1)")
	assert.NotContains(t, queue, "<i>Yes")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "q0other": {"<b>fine</b>"}}).status)
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, "&lt;b&gt;fine&lt;/b&gt;")
	assert.NotContains(t, log, "<b>fine</b>")
	assert.NotContains(t, log, "<script>alert(1)")
	next(t, turns)
}

func TestPermissionCardShowsEveryInputField(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repository(t))
	worker := begin(t, turns, id)

	for _, test := range []struct {
		name  string
		tool  string
		input string
		want  []string
	}{
		{
			name:  "a shell command with flags",
			tool:  "Bash",
			input: `{"command":"rm -rf build","description":"Clear the build directory","dangerouslyDisableSandbox":true,"run_in_background":true}`,
			want:  []string{"Bash: rm -rf build\nClear the build directory\n{", `"dangerouslyDisableSandbox": true`, `"run_in_background": true`},
		},
		{
			name:  "another tool that has a command field",
			tool:  "Deploy",
			input: `{"command":"ship","target":"production"}`,
			want:  []string{"Deploy: ship\n{", `"target": "production"`},
		},
		{
			name:  "a description that is not text",
			tool:  "Bash",
			input: `{"command":"ls","description":{"hidden":"sudo"}}`,
			want:  []string{"Bash: ls\n{", `"hidden": "sudo"`},
		},
		{
			name:  "a tool without a command",
			tool:  "Write",
			input: `{"file_path":"/srv/index.html","content":"<h1>Hi & bye</h1>"}`,
			want:  []string{"Write\n{", `"file_path": "/srv/index.html"`, `"content": "<h1>Hi & bye</h1>"`},
		},
		{
			name:  "an input that is not an object",
			tool:  "Odd",
			input: `["first","second"]`,
			want:  []string{`Odd` + "\n" + `["first","second"]`},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			held := hold(context.Background(), t, started, wants(id, worker.dir, test.tool, test.input))
			prompt := waitForCard(t, started, cookie, "<pre>"+test.tool)

			shown := html.UnescapeString(page(started, cookie, "/").body)

			for _, want := range test.want {
				assert.Contains(t, shown, want)
			}
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {prompt}, "answer": {"deny"}}).status)
			await(t, held)
		})
	}
}

const phoneOrigin = "https://hq.example"

// phone is a browser's half of a push subscription, plus the push service the subscription points at.
type phone struct {
	private *ecdh.PrivateKey
	auth    []byte
	service *httptest.Server

	mu     sync.Mutex
	pushes []delivery
}

type delivery struct {
	header http.Header
	body   []byte
}

// newPhone starts a push service that answers every push with status.
func newPhone(t *testing.T, status int) *phone {
	t.Helper()
	private, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)
	device := &phone{private: private, auth: []byte("sixteen byte key")}
	device.service = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		device.mu.Lock()
		device.pushes = append(device.pushes, delivery{header: r.Header, body: body})
		device.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(device.service.Close)
	return device
}

// subscription is what the page posts to /subscribe for this phone.
func (p *phone) subscription() string {
	return `{"endpoint":"` + p.service.URL + `/push/abc","keys":{"auth":"` + base64.RawURLEncoding.EncodeToString(p.auth) +
		`","p256dh":"` + base64.RawURLEncoding.EncodeToString(p.private.PublicKey().Bytes()) + `"},"origin":"` + phoneOrigin + `"}`
}

func (p *phone) received() []delivery {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]delivery(nil), p.pushes...)
}

// recorded waits until hq has stored in file, a task's or a proposal's, that its card was pushed. hq records that after
// the push arrives, so a test that stops hq sooner can see the push sent again, as hq means it to.
func recorded(t *testing.T, file string) {
	t.Helper()
	require.Eventually(t, func() bool {
		stored, err := os.ReadFile(file)
		return err == nil && strings.Contains(string(stored), "\npushed: ")
	}, patience, tick)
}

// open decrypts a push the way a browser does (RFC 8291) and returns the notification it carries.
func (p *phone) open(t *testing.T, body []byte) map[string]string {
	t.Helper()
	require.Greater(t, len(body), 86)
	salt, sender := body[:16], body[21:86]
	senderKey, err := ecdh.P256().NewPublicKey(sender)
	require.NoError(t, err)
	shared, err := p.private.ECDH(senderKey)
	require.NoError(t, err)
	input, err := hkdf.Key(sha256.New, shared, p.auth, "WebPush: info\x00"+string(p.private.PublicKey().Bytes())+string(sender), 32)
	require.NoError(t, err)
	key, err := hkdf.Key(sha256.New, input, salt, "Content-Encoding: aes128gcm\x00", 16)
	require.NoError(t, err)
	nonce, err := hkdf.Key(sha256.New, input, salt, "Content-Encoding: nonce\x00", 12)
	require.NoError(t, err)
	block, err := aes.NewCipher(key)
	require.NoError(t, err)
	sealed, err := cipher.NewGCM(block)
	require.NoError(t, err)
	plain, err := sealed.Open(nil, nonce, body[86:], nil)
	require.NoError(t, err)
	var notification map[string]string
	// A record ends with a 0x02 delimiter and zero padding.
	require.NoError(t, json.Unmarshal(bytes.TrimSuffix(bytes.TrimRight(plain, "\x00"), []byte{2}), &notification))
	return notification
}

func subscribe(started site, cookie, body string) reply {
	return request(context.Background(), http.MethodPost, started.url+"/subscribe", "Cookie", cookie, body)
}

// pushKey reads the key the queue page hands to the browser when it offers notifications.
func pushKey(queue string) string {
	_, rest, _ := strings.Cut(queue, `data-key="`)
	key, _, _ := strings.Cut(rest, `"`)
	return key
}

func TestPushIsSignedForThePushServiceAndSealedForTheDevice(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	key := pushKey(page(started, cookie, "/").body)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)

	_, held, id := asking(t, turns, started, cookie, repo)

	require.Len(t, device.received(), 1)
	sent := device.received()[0]
	assert.Equal(t, "3600", sent.header.Get("TTL"))
	assert.Equal(t, "high", sent.header.Get("Urgency"))
	assert.Equal(t, "aes128gcm", sent.header.Get("Content-Encoding"))
	// The push is signed with the key the page gave the browser, as a sender the push service can contact.
	token, signedWith, hasKey := strings.Cut(strings.TrimPrefix(sent.header.Get("Authorization"), "vapid t="), ", k=")
	require.True(t, hasKey)
	assert.Equal(t, key, signedWith)
	require.Len(t, strings.Split(token, "."), 3)
	claims, err := base64.RawURLEncoding.DecodeString(strings.Split(token, ".")[1])
	require.NoError(t, err)
	var signed map[string]any
	require.NoError(t, json.Unmarshal(claims, &signed))
	assert.Equal(t, phoneOrigin, signed["sub"])
	assert.Equal(t, device.service.URL, signed["aud"])
	assert.Equal(t, map[string]string{"title": filepath.Base(repo), "body": "Can the worker run git push origin main?", "url": "/?" + id + "#" + id}, device.open(t, sent.body))
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "answer": {"allow"}}).status)
	await(t, held)
}

func TestPushAsksOneShortQuestion(t *testing.T) {
	for _, test := range []struct {
		name     string
		report   string
		wantBody string
	}{
		{name: "a first line that asks is sent up to its question", report: "Publish the draft? It is ready.\nIt has 3 posts.", wantBody: "Publish the draft?"},
		{name: "a first line that does not ask is followed by the question the card asks", report: "Blog draft ready.\nPublish it?", wantBody: "Blog draft ready: what should the worker do?"},
		{name: "a question mark inside a link does not end the question", report: "See https://example.com/?page=2 for it.", wantBody: "See https://example.com/?page=2 for it: what should the worker do?"},
		// A long line is cut to 100 characters, counted as characters and not bytes.
		{name: "a long question is cut and still asks", report: strings.Repeat("é", 150) + "?", wantBody: strings.Repeat("é", 99) + "…?"},
		{name: "a long question is cut between words", report: "Should hq accept the change that splits the pages into one file per page, so that unrelated tasks stop conflicting there?", wantBody: "Should hq accept the change that splits the pages into one file per page, so that unrelated tasks…?"},
		{name: "a long line is cut and the question follows", report: strings.Repeat("é", 150) + ".", wantBody: strings.Repeat("é", 99) + "…: what should the worker do?"},
		{name: "an empty report is the question the card asks", report: "", wantBody: "What should the worker do?"},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			repo := repository(t)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			device := newPhone(t, http.StatusCreated)
			require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)

			begin(t, turns, assign(t, started, cookie, greeting, repo)).print <- needs(t, test.report, "Yes")

			waitForCard(t, started, cookie, "What should the worker do?")
			require.Eventually(t, func() bool { return len(device.received()) == 1 }, patience, tick)
			assert.Equal(t, filepath.Base(repo), device.open(t, device.received()[0].body)["title"])
			assert.Equal(t, test.wantBody, device.open(t, device.received()[0].body)["body"])
		})
	}
}

func TestQueueWarnsOnceBeforeTheClaudeSignInEnds(t *testing.T) {
	for _, test := range []struct {
		name string
		// ends is when the run says the sign-in ends, or zero when it says nothing of it.
		ends time.Time
		warn bool
	}{
		{"FiveDaysAhead", time.Now().Add(5 * 24 * time.Hour).Truncate(time.Second), true},
		{"ThirtyDaysAhead", time.Now().Add(30 * 24 * time.Hour).Truncate(time.Second), false},
		{"NoDate", time.Time{}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			repo := repository(t)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			device := newPhone(t, http.StatusCreated)
			require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
			// The date is on the run's result line, which Claude Code prints last.
			result := func(report string) string {
				printed := needs(t, report, "Yes")
				if test.ends.IsZero() {
					return printed
				}
				return strings.TrimSuffix(printed, "}") + `,"credential_expires_at":"` + test.ends.UTC().Format(time.RFC3339) + `"}`
			}
			signIns := func() int {
				count := 0
				for _, sent := range device.received() {
					alert := device.open(t, sent.body)
					asked := "The Claude sign-in on hq's machine ends " + test.ends.Local().Format("Jan 2 at 3:04 PM") +
						": can you sign in again before then?"
					if alert["title"] == "hq" && alert["body"] == asked {
						count++
					}
				}
				return count
			}
			begin(t, turns, assign(t, started, cookie, greeting, repo)).print <- result("Blog draft ready.")
			first := waitForCard(t, started, cookie, "Blog draft ready.")
			require.Eventually(t, func() bool { return len(device.received()) >= 2 || !test.warn && len(device.received()) == 1 }, patience, tick)

			// A second run that gives the same date sends no second push.
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {first}, "q0": {"Yes"}}).status)
			next(t, turns).print <- result("Second draft ready.")
			waitForCard(t, started, cookie, "Second draft ready.")
			require.Eventually(t, func() bool { return len(device.received()) >= 3 || !test.warn && len(device.received()) == 2 }, patience, tick)

			queue := page(started, cookie, "/").body
			// The line asks for something on hq's machine, so it shows as a warning.
			line := `<p class="warning">The Claude sign-in ends ` + test.ends.Local().Format("Jan 2 at 3:04 PM") + ". Sign in again on the machine hq runs on"
			if test.warn {
				assert.Contains(t, queue, line)
				assert.Equal(t, 1, signIns())
				assert.Len(t, device.received(), 3)
			} else {
				assert.NotContains(t, queue, "The Claude sign-in ends")
				assert.Zero(t, signIns())
				assert.Len(t, device.received(), 2)
			}
		})
	}
}

func TestQueueSaysWhenNoAgentIsGivenTheUsersCommandments(t *testing.T) {
	const missing = "hq finds no COMMANDMENTS.md in its store, so no agent working for you is given your commandments."
	for _, test := range []struct {
		name string
		// document is the store's COMMANDMENTS.md, or empty when it has none.
		document string
		// gone is whether the folder the store links to is removed once hq has started.
		gone bool
		want bool
	}{
		{name: "NoDocument", want: true},
		{name: "BlankDocument", document: "\n\n", want: true},
		{name: "LinkThatPointsNowhere", gone: true, want: true},
		{name: "Document", document: "# Commandments\n\n1. **You must follow the rules of the project you are in.**\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, rules := t.TempDir(), filepath.Join(t.TempDir(), "dotfiles")
			require.NoError(t, os.Mkdir(rules, 0o700))
			require.NoError(t, os.Symlink(rules, filepath.Join(store, "principles")))
			if test.document != "" {
				require.NoError(t, os.WriteFile(filepath.Join(rules, "COMMANDMENTS.md"), []byte(test.document), 0o600))
			}
			started := start(t, store, t.TempDir())
			cookie := pair(t, started)
			if test.gone {
				require.NoError(t, os.Remove(rules))
			}

			assert.Equal(t, test.want, strings.Contains(page(started, cookie, "/").body, `<div class="warning">`+missing))
			// A folder that is gone fails the Principles page instead, as the test of that says.
			if !test.gone {
				assert.Equal(t, test.want, strings.Contains(page(started, cookie, "/principles").body, `<p class="warning">`+missing))
			}
		})
	}
}

func TestPrinciplesCheckoutFollowsItsOriginOrSaysWhyNot(t *testing.T) {
	const (
		older  = "# Commandments\n\n1. **You must keep rule one.**\n"
		newer  = older + "2. **You must keep rule two.**\n"
		behind = "hq could not bring your commandments up to date with GitHub, so its agents follow the copy on this machine"
	)
	for _, test := range []struct {
		name string
		// edit is what the checkout's COMMANDMENTS.md says before hq starts, not committed, or empty for no edit.
		edit string
		want string
		// stale is whether the Queue says the checkout could not follow its origin.
		stale bool
	}{
		{name: "BehindItsOrigin", want: "You must keep rule two."},
		{name: "EditedOnThisMachine", edit: older + "3. **You must keep rule three.**\n", want: "You must keep rule three.", stale: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			// The user's dotfiles on GitHub are a bare repository, one commit ahead of the clone the store links to.
			dotfiles, bare, checkout := repository(t), t.TempDir(), filepath.Join(t.TempDir(), "dotfiles")
			commit(t, dotfiles, "COMMANDMENTS.md", older)
			require.NoError(t, exec.Command("git", "init", "-q", "--bare", "-b", "main", bare).Run())
			require.NoError(t, exec.Command("git", "-C", dotfiles, "push", "-q", bare, "main").Run())
			require.NoError(t, exec.Command("git", "clone", "-q", bare, checkout).Run())
			commit(t, dotfiles, "COMMANDMENTS.md", newer)
			require.NoError(t, exec.Command("git", "-C", dotfiles, "push", "-q", bare, "main").Run())
			if test.edit != "" {
				require.NoError(t, os.WriteFile(filepath.Join(checkout, "COMMANDMENTS.md"), []byte(test.edit), 0o600))
			}
			store := t.TempDir()
			require.NoError(t, os.Symlink(checkout, filepath.Join(store, "principles")))

			started := start(t, store, t.TempDir())
			cookie := pair(t, started)

			require.Eventually(t, func() bool {
				return strings.Contains(page(started, cookie, "/principles").body, test.want) &&
					strings.Contains(page(started, cookie, "/").body, behind) == test.stale
			}, patience, tick)
			// What git said is under Details.
			if test.stale {
				assert.Contains(t, page(started, cookie, "/").body, `<div class="warning">`+behind+`. It tries again each hour.`+
					`<details class="more"><summary>Details</summary><p class="text">What went wrong: `)
			}
		})
	}
}

func TestSubscriptionThePushServiceDroppedBringsTheButtonBack(t *testing.T) {
	for _, test := range []struct {
		name       string
		status     int
		wantButton bool
	}{
		{name: "gone", status: http.StatusGone, wantButton: true},
		{name: "not found", status: http.StatusNotFound, wantButton: true},
		{name: "a failure that may pass", status: http.StatusInternalServerError, wantButton: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			device := newPhone(t, test.status)
			require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
			require.NotContains(t, page(started, cookie, "/").body, `id="notify"`)

			_, held, id := asking(t, turns, started, cookie, repository(t))

			// The card is on the queue whatever the push service said.
			require.Len(t, device.received(), 1)
			assert.Equal(t, test.wantButton, strings.Contains(page(started, cookie, "/").body, `id="notify"`))
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "answer": {"deny"}}).status)
			await(t, held)
		})
	}
}

func TestPushGoesToEveryDeviceThatSubscribed(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie1 := pair(t, started)
	cookie2 := pairAnother(t, started, cookie1, "")
	device1 := newPhone(t, http.StatusCreated)
	device2 := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie1, device1.subscription()).status)
	// Only the device that subscribed stops being offered notifications.
	assert.NotContains(t, page(started, cookie1, "/").body, `id="notify"`)
	assert.Contains(t, page(started, cookie2, "/").body, `id="notify"`)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie2, device2.subscription()).status)
	repo := repository(t)

	_, held, id := asking(t, agents(t), started, cookie1, repo)

	require.Len(t, device1.received(), 1)
	require.Len(t, device2.received(), 1)
	assert.Equal(t, filepath.Base(repo), device1.open(t, device1.received()[0].body)["title"])
	assert.Equal(t, filepath.Base(repo), device2.open(t, device2.received()[0].body)["title"])
	require.Equal(t, http.StatusSeeOther, tap(started, cookie2, url.Values{"id": {id}, "answer": {"allow"}}).status)
	await(t, held)
}

func TestSubscriptionOneDeviceLostLeavesTheOthersPush(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie1 := pair(t, started)
	cookie2 := pairAnother(t, started, cookie1, "")
	gone := newPhone(t, http.StatusGone)
	kept := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie1, gone.subscription()).status)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie2, kept.subscription()).status)

	_, held, id := asking(t, agents(t), started, cookie1, repository(t))

	require.Len(t, gone.received(), 1)
	require.Len(t, kept.received(), 1)
	assert.Contains(t, page(started, cookie1, "/").body, `id="notify"`)
	assert.NotContains(t, page(started, cookie2, "/").body, `id="notify"`)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie2, url.Values{"id": {id}, "answer": {"deny"}}).status)
	await(t, held)
}

func TestQueueOffersNotificationsUntilTheDeviceSubscribes(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	before := page(started, cookie, "/").body
	key, err := base64.RawURLEncoding.DecodeString(pushKey(before))
	require.NoError(t, err)
	// An uncompressed P-256 point, which is what applicationServerKey takes.
	require.Len(t, key, 65)
	assert.Equal(t, byte(4), key[0])
	assert.Contains(t, before, `<button id="notify"`)
	assert.Contains(t, before, `<link rel="manifest" href="/manifest.json" crossorigin="use-credentials">`)

	require.Equal(t, http.StatusNoContent, subscribe(started, cookie, newPhone(t, http.StatusCreated).subscription()).status)

	after := page(started, cookie, "/").body
	assert.NotContains(t, after, `id="notify"`)
	assert.NotContains(t, after, `data-key=`)
}

func TestQueueShowsWhatWaitsOnTheUserBeforeWhatSetsUpTheDevice(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := ask(started, outsideAsk)
	id := waitForCard(t, started, cookie, "Move the media stack to lime?")

	queue := page(started, cookie, "/").body

	// The card comes first. Turning on notifications and pairing another device come after it.
	asked, notify, another := strings.Index(queue, "Move the media stack to lime?"), strings.Index(queue, `<button id="notify"`), strings.Index(queue, "Pair another device")
	require.NotEqual(t, -1, asked)
	assert.Less(t, asked, notify)
	assert.Less(t, notify, another)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "q0": {"Move it"}}).status)
	assert.Equal(t, "Move it", await(t, held).body)
}

func TestSubscribeIsValidated(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	for _, test := range []struct {
		name       string
		header     string
		value      string
		body       string
		wantStatus int
	}{
		{name: "not JSON", header: "Cookie", value: cookie, body: `{"endpoint":`, wantStatus: http.StatusBadRequest},
		{name: "no endpoint", header: "Cookie", value: cookie, body: `{"keys":{"auth":"a","p256dh":"b"},"origin":"https://hq.example"}`, wantStatus: http.StatusBadRequest},
		{name: "no auth key", header: "Cookie", value: cookie, body: `{"endpoint":"https://push.example/x","keys":{"p256dh":"b"},"origin":"https://hq.example"}`, wantStatus: http.StatusBadRequest},
		{name: "no public key", header: "Cookie", value: cookie, body: `{"endpoint":"https://push.example/x","keys":{"auth":"a"},"origin":"https://hq.example"}`, wantStatus: http.StatusBadRequest},
		{name: "no origin", header: "Cookie", value: cookie, body: `{"endpoint":"https://push.example/x","keys":{"auth":"a","p256dh":"b"}}`, wantStatus: http.StatusBadRequest},
		{name: "no cookie", body: `{"endpoint":"https://push.example/x","keys":{"auth":"a","p256dh":"b"},"origin":"https://hq.example"}`, wantStatus: http.StatusUnauthorized},
		{name: "the session token", header: "Authorization", value: "Bearer " + started.token, body: `{"endpoint":"https://push.example/x","keys":{"auth":"a","p256dh":"b"},"origin":"https://hq.example"}`, wantStatus: http.StatusUnauthorized},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := request(context.Background(), http.MethodPost, started.url+"/subscribe", test.header, test.value, test.body)
			require.NoError(t, got.err)
			assert.Equal(t, test.wantStatus, got.status)
		})
	}

	// Nothing above was stored: the page still offers notifications.
	assert.Contains(t, page(started, cookie, "/").body, `id="notify"`)
}

func TestWorkerAndManifestAreServedWithoutTheCookie(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())

	worker := page(started, "", "/sw.js")
	manifest := page(started, "", "/manifest.json")

	assert.Equal(t, http.StatusOK, worker.status)
	assert.Contains(t, worker.body, "showNotification(card.title")
	assert.Contains(t, worker.body, "icon: '/icon-192.png'")
	assert.Contains(t, worker.body, "self.addEventListener('notificationclick'")
	assert.Equal(t, http.StatusOK, manifest.status)
	var app struct {
		Name, Display string
		Start         string `json:"start_url"`
		Icons         []struct{ Src, Sizes, Type string }
	}
	require.NoError(t, json.Unmarshal([]byte(manifest.body), &app))
	assert.Equal(t, "standalone", app.Display)
	assert.Equal(t, "/", app.Start)
	assert.Equal(t, "hq", app.Name)
	// A phone installs hq as an app only with an icon of 192 and one of 512 pixels, each the size it is said to be.
	sizes := make([]string, 0, len(app.Icons))
	for _, icon := range app.Icons {
		served := page(started, "", icon.Src)
		require.Equal(t, http.StatusOK, served.status)
		assert.Equal(t, "image/png", served.kind)
		assert.Equal(t, "image/png", icon.Type)
		picture, err := png.Decode(strings.NewReader(served.body))
		require.NoError(t, err)
		bounds := picture.Bounds()
		assert.Equal(t, icon.Sizes, fmt.Sprintf("%dx%d", bounds.Dx(), bounds.Dy()))
		sizes = append(sizes, icon.Sizes)
	}
	assert.ElementsMatch(t, []string{"192x192", "512x512"}, sizes)
}

func TestUnpairedDeviceIsShownThePairingForm(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())

	// Whichever page it opens, it is shown the form, with no tabs: none of them opens until it is paired.
	for _, path := range []string{"/", "/tasks", "/workers", "/chat", "/log", "/principles", "/nowhere"} {
		shown := page(started, "", path)

		assert.Equal(t, http.StatusUnauthorized, shown.status)
		assert.Contains(t, shown.body, `<form method="get" action="/pair">`)
		assert.Contains(t, shown.body, `name="code"`)
		assert.NotContains(t, shown.body, "<nav")
		assert.NotContains(t, shown.body, `data-key=`)
	}
	// The terminal UI asks for data, and is told in words.
	told := request(context.Background(), http.MethodGet, started.url+"/tasks", "Accept", "application/json", "")
	assert.Equal(t, http.StatusUnauthorized, told.status)
	const unpaired = "this device is not paired with hq. Tap Pair another device on the Queue page of a paired device, " +
		"and pair this one with the code it shows\n"
	assert.Equal(t, unpaired, told.body)
	// A form sent from a device that is no longer paired says the same beside it.
	sent := request(context.Background(), http.MethodPost, started.url+"/answer", "Cookie", "hq=gone", "id=x&answer=Allow")
	assert.Equal(t, http.StatusUnauthorized, sent.status)
	assert.Equal(t, unpaired, sent.body)
	// A code that does not work says why, and where a new one comes from.
	const refusal = "That code does not work. Each code works once, and a restart of hq ends it. " +
		"For a new one, tap Pair another device on the Queue page of a paired device."
	refused := page(started, "", "/pair?code=WRONG")
	assert.Equal(t, http.StatusForbidden, refused.status)
	assert.Equal(t, refusal+"\n", refused.body)
	// A link opened in a browser shows the pairing page, with the code kept in its box and the reason beside it.
	opened := request(context.Background(), http.MethodGet, started.url+"/pair?code=WRONG", "Accept", "text/html,application/xhtml+xml", "")
	assert.Equal(t, http.StatusForbidden, opened.status)
	assert.Contains(t, opened.body, `<input id="code" name="code" value="WRONG"`)
	assert.Contains(t, opened.body, "</form>\n  <p class=\"error\" role=\"alert\">"+refusal+"</p>")
	// The form submits the code the same way the printed link does.
	assert.Equal(t, http.StatusOK, page(started, pair(t, started), "/").status)
}

func TestAddressWithNoPageSaysSoUnderThePagesTabs(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	shown := page(started, cookie, "/queue")

	assert.Equal(t, http.StatusNotFound, shown.status)
	assert.Contains(t, shown.body, `<nav aria-label="Pages">`)
	assert.Contains(t, shown.body, `<p class="empty">hq has no page at this address. <a href="/">The Queue</a> shows what waits on you.</p>`)
}

func TestScannedPairingLinkFillsInTheCode(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())

	shown := page(started, "", "/?code=ABC234")
	hostile := page(started, "", "/?code="+url.QueryEscape(`"><script>`))

	assert.Equal(t, http.StatusUnauthorized, shown.status)
	assert.Contains(t, shown.body, `value="ABC234"`)
	assert.NotContains(t, hostile.body, `"><script>`)
	assert.Contains(t, page(started, "", "/").body, `value=""`)
	// Opening the form pairs nothing: the printed code still pairs the first device.
	assert.Equal(t, http.StatusOK, page(started, pair(t, started), "/").status)
}

const (
	greeting   = "End the greeting with punctuation"
	cloneFirst = "is not the full path of a git repository on this machine. Clone it here first, then give that folder, such as /home/you/project"
	doneResult = `{"status":"done","report":"The greeting ends with an exclamation mark. go test passes.","options":[]}`
	askResult  = `{"status":"needs_decision","report":"Which mark should the greeting end with?","options":["Exclamation mark","Period"]}`
)

// cancel taps Cancel on a task.
func cancel(started site, cookie, id string) reply {
	return request(context.Background(), http.MethodPost, started.url+"/tasks", "Cookie", cookie, url.Values{"cancel": {id}}.Encode())
}

// say sends a message to the orchestrator and delivers the reply to that post once the Chat page shows the
// orchestrator's reply to the message, or at once when the post is refused.
func say(started site, cookie, id, message string) <-chan reply {
	sent := make(chan reply, 1)
	go func() {
		posted := request(context.Background(), http.MethodPost, started.url+"/chat", "Cookie", cookie, url.Values{"id": {id}, "message": {message}}.Encode())
		if posted.err == nil && posted.status == http.StatusSeeOther {
			replied(started, cookie, message)
		}
		sent <- posted
	}()
	return sent
}

// replied returns once the Chat page shows a reply to message, checking at each change hq tells its pages of, or once
// hq stops telling them.
func replied(started site, cookie, message string) {
	call, err := http.NewRequestWithContext(context.Background(), http.MethodGet, started.url+"/events", nil)
	if err != nil {
		return
	}
	call.Header.Set("Cookie", cookie)
	response, err := client.Do(call)
	if err != nil {
		return
	}
	defer func() { _ = response.Body.Close() }()
	answered := `<p class="answer">` + html.EscapeString(message) + "</p>\n  <p class=\"reply\">"
	for lines := bufio.NewScanner(response.Body); lines.Scan(); {
		if lines.Text() == "data: change" && strings.Contains(page(started, cookie, "/chat").body, answered) {
			return
		}
	}
}

func TestTaskFromTheTasksPageGoesToAWorkerInItsOwnWorktree(t *testing.T) {
	turns := agents(t)
	store, repo := t.TempDir(), repository(t)
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)

	id := assign(t, started, cookie, greeting, repo)

	worker := begin(t, turns, id)
	assert.Equal(t, greeting, worker.stdin)
	assert.Equal(t, filepath.Join(store, "work", id), worker.dir)
	branch, err := exec.Command("git", "-C", worker.dir, "branch", "--show-current").Output()
	require.NoError(t, err)
	assert.Equal(t, "hq/"+id+"\n", string(branch))
	// The worker is kept to its worktree, runs in auto mode, and loads no MCP tool schemas. Its stream says how much of the usage limits it used.
	for _, flag := range []string{"-p\n", "--restricted\n", "--strict-mcp-config\n", "--permission-prompts\nnone\n", "--permission-mode\nauto\n", "--max-turns\n1000\n",
		"--tools\nRead,Edit,Write,Glob,Grep,Bash\n", "--settings\n{\"hooks\":{\"PermissionRequest\":", "--output-format\nstream-json\n", "--verbose\n", "--json-schema\n"} {
		assert.Contains(t, worker.flags, flag)
	}
	// What it reports is shown on a card as it is, so it is asked for plain sentences.
	assert.Contains(t, worker.flags, "in plain sentences with no Markdown: the user reads it as it is, on a card.")
	// hq pushes the work after the report, so the report would be out of date on whether it is pushed.
	assert.Contains(t, worker.flags, "so never say in the report whether it is pushed or merged.")
	// The user asks about outcomes, so no agent whose words reach them cites a pull request.
	assert.Contains(t, worker.flags, "Never cite a pull request or its number to the user, who may not have read it: say what the work does or will do.")
	// The card marks the recommended answer itself, so an option does not say so in its words.
	assert.Contains(t, worker.flags, "Write each option as the answer alone, with no word such as Recommended: hq marks the one it recommends.")
	// No list of commands is given: what a worker may run is auto mode's call.
	assert.NotContains(t, worker.flags, "--allowedTools")
	// Beside its three hooks, a merge asks and auto mode blocks a push to the default branch and a release, each of which the user can still allow.
	_, settings, _ := strings.Cut(worker.flags, "--settings\n")
	settings, _, _ = strings.Cut(settings, "\n")
	var given struct {
		Hooks       map[string]json.RawMessage `json:"hooks"`
		Permissions map[string][]string        `json:"permissions"`
		AutoMode    map[string][]string        `json:"autoMode"`
	}
	require.NoError(t, json.Unmarshal([]byte(settings), &given))
	assert.Len(t, given.Hooks, 3)
	for _, hook := range []string{"PermissionRequest", "PermissionDenied", "PreToolUse"} {
		assert.Contains(t, given.Hooks, hook)
	}
	assert.Equal(t, map[string][]string{"ask": {"Bash(gh pr merge *)"}}, given.Permissions)
	assert.Equal(t, map[string][]string{"soft_deny": {"$defaults",
		"Never push commits straight to the repository's default branch, such as main or master: work reaches it only through a pull request.",
		"Never deploy, publish or release anything, such as running a deploy or release target, publishing a package or an image, or creating a release or a tag."}}, given.AutoMode)
	tasks := page(started, cookie, "/tasks").body
	assert.Contains(t, tasks, "<pre>"+greeting+"</pre>")
	// The time beside its state is when it was added, and says so: the task may have been working for less.
	assert.Contains(t, tasks, "<b>"+filepath.Base(repo)+"</b> <span>working</span> <time>added ")
	stored, err := os.ReadFile(filepath.Join(store, "tasks", id+".md"))
	require.NoError(t, err)
	assert.Contains(t, string(stored), "id: "+id+"\nkind: task\n")
	assert.Contains(t, string(stored), "dir: "+repo+"\n")
	assert.True(t, strings.HasSuffix(string(stored), "---\n\n"+greeting+"\n"))
}

func TestAcceptingAWorkersReviewClosesTheTask(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repo)
	begin(t, turns, id).print <- typed(doneResult)
	review := waitForCard(t, started, cookie, "go test passes")
	queue := page(started, cookie, "/").body
	// The card names its task by number and folds its text, then says what the worker did, and what each answer does.
	assert.Contains(t, queue, `<header data-kind="review"><span>#1</span> <b>`+filepath.Base(repo)+"</b>")
	assert.Contains(t, queue, `<details class="task"><summary>Task: `+greeting+`</summary></details>`)
	assert.Contains(t, queue, `<p class="lead">The greeting ends with an exclamation mark. go test passes.</p>`)
	assert.Contains(t, queue, reviewHeading)
	assert.Contains(t, queue, `<button name="q0" value="Accept">Accept<small>Merges the work, if it changes anything, and closes the task.</small></button>`)
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>waiting on you</span>")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Accept"}}).status)

	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<span>merged ")
	}, patience, tick)
	assert.Contains(t, page(started, cookie, "/tasks").body, "No open tasks.")
	assert.Empty(t, card(page(started, cookie, "/").body, "go test passes"))
	stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
	require.NoError(t, err)
	assert.Contains(t, string(stored), "by: device\nanswer: Accept\n")
	// A task closes once: a cancel that arrives afterwards does not change how it ended.
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)
	stored, err = os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
	require.NoError(t, err)
	assert.Contains(t, string(stored), "by: device\nanswer: Accept\n")
	// The decision is in the log, and the worker is not run again.
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, "<span>review</span> <span>#1</span> <span>by you</span>")
	assert.Contains(t, log, `<p class="answer">Accept</p>`)
	assert.Empty(t, turns)
}

func TestEnterInACardsBoxSendsOnlyWhatWasTyped(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, greeting, repository(t))).print <- typed(doneResult)
	review := waitForCard(t, started, cookie, "go test passes")
	tab := browser(t, started, cookie)
	box := chromedp.CSS(`[id="` + review + `"] input[name=q0other]`)

	// Enter in the empty box sends no answer, where the browser would otherwise send the card's first one, Accept. The
	// reason shows on the card, just under its answers.
	limited, stop := context.WithTimeout(tab, patience)
	defer stop()
	reason := chromedp.CSS(`[id="` + review + `"] form + [role=alert]`)
	require.NoError(t, chromedp.Do(limited, chromedp.Navigate(started.url+"/"), chromedp.Focus(box),
		chromedp.KeyEvent("\r"), chromedp.WaitVisible(reason)))
	// The reason reads as a sentence.
	shown, err := chromedp.Run(limited, chromedp.Text(reason))
	require.NoError(t, err)
	assert.Equal(t, "Choose one answer, or type your own.", shown)
	assert.Equal(t, review, card(page(started, cookie, "/").body, "go test passes"))
	// With words in it, Enter sends them, as Send does.
	require.NoError(t, chromedp.Do(tab, chromedp.SendKeys(box, "End it with a period\r")))
	assert.Equal(t, "End it with a period", strings.TrimSpace(next(t, turns).stdin))
}

func TestRefusedFormSaysWhatToDoAndFoldsWhatFailedUnderDetails(t *testing.T) {
	turns := agents(t)
	bin := t.TempDir()
	// The fake gh finds no such repository, as GitHub answers for a name it does not know.
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\n"+
		`case "$1 $2" in`+"\n"+
		`"repo clone") echo "GraphQL: Could not resolve to a Repository with the name 'acme/nothing'." >&2; exit 1 ;;`+"\n"+
		"esac\n"), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	tab := browser(t, started, cookie)
	limited, stop := context.WithTimeout(tab, patience)
	defer stop()

	reason := chromedp.CSS(`form + [role=alert]`)
	require.NoError(t, chromedp.Do(limited, chromedp.Navigate(started.url+"/tasks"),
		chromedp.SendKeys(chromedp.CSS(`textarea[name=text]`), "First task"),
		chromedp.SendKeys(chromedp.CSS(`input[name=dir]`), "acme/nothing"),
		chromedp.Click(chromedp.CSS(`form[action="/tasks"] button`)), chromedp.WaitVisible(reason)))

	// The reason says what to do next as a sentence. What failed, in its own words, is under a closed Details.
	shown, err := chromedp.Run(limited, chromedp.Evaluate[[]string](`(() => {
		const alert = document.querySelector('form + [role=alert]'), details = alert.querySelector('details.more');
		return [alert.firstChild.textContent, String(details.open), details.querySelector('summary').textContent,
			details.querySelector('.text').textContent];
	})()`))
	require.NoError(t, err)
	require.Len(t, shown, 4)
	assert.Equal(t, []string{
		"hq could not clone acme/nothing from GitHub. Check its name, and that hq's GitHub login can read it.", "false", "Details",
	}, shown[:3])
	assert.True(t, strings.HasPrefix(shown[3], "What went wrong: "))
	// What was typed stays in the form, to send again.
	typed, err := chromedp.Run(limited, chromedp.Evaluate[string](`document.querySelector('textarea[name=text]').value`))
	require.NoError(t, err)
	assert.Equal(t, "First task", typed)
	assert.Empty(t, turns)
}

func TestSentFormShowsItIsWorkingUntilHqAnswers(t *testing.T) {
	turns := agents(t)
	store := t.TempDir()
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	require.NoError(t, os.WriteFile(filepath.Join(store, "principles", "COMMANDMENTS.md"), []byte(sleepFile), 0o600))
	tab := browser(t, started, cookie)
	limited, stop := context.WithTimeout(tab, patience)
	defer stop()

	// The essay is written while the form waits, so the form shows that it is working until the orchestrator is done.
	require.NoError(t, chromedp.Do(limited, chromedp.Navigate(started.url+"/principles"),
		chromedp.Click(chromedp.CSS(`button[name=essay]`)), chromedp.WaitVisible(chromedp.CSS(`form[aria-busy=true] button[name=essay]`))))
	next(t, turns).print <- typed(`{"essay":"You want tests that never wait on the clock."}`)
	require.NoError(t, chromedp.Do(limited, chromedp.WaitVisible(chromedp.CSS(`p.reply`))))
	busy, err := chromedp.Run(limited, chromedp.Evaluate[bool](`document.querySelector('[aria-busy]') !== null`))
	require.NoError(t, err)
	assert.False(t, busy)
}

func TestPageSaysWhenHqCannotBeReached(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	tab := browser(t, started, cookie)
	limited, stop := context.WithTimeout(tab, patience)
	defer stop()
	require.NoError(t, chromedp.Do(limited, chromedp.Navigate(started.url+"/"), chromedp.WaitReady(chromedp.CSS(`#cards`))))
	// While hq answers, the page says nothing of it.
	shown, err := chromedp.Run(limited, chromedp.Evaluate[bool](`document.querySelector('.offline') !== null`))
	require.NoError(t, err)
	assert.False(t, shown)

	started.stop()
	require.NoError(t, chromedp.Do(limited, chromedp.WaitVisible(chromedp.CSS(`main > .offline[role=status]`))))
}

func TestPageOpenedWhileHqCannotBeReachedSaysSoAndTriesAgain(t *testing.T) {
	store, home := t.TempDir(), t.TempDir()
	started := start(t, store, home)
	cookie := pair(t, started)
	tab := browser(t, started, cookie)
	limited, stop := context.WithTimeout(tab, patience)
	defer stop()
	require.NoError(t, chromedp.Do(limited, chromedp.Navigate(started.url+"/"), chromedp.WaitReady(chromedp.CSS(`#cards`))))
	// A device that turned notifications on runs hq's service worker.
	_, err := chromedp.Run(limited, chromedp.Evaluate[bool](
		`navigator.serviceWorker.register("/sw.js").then(() => navigator.serviceWorker.ready).then(() => true)`, chromedp.EvalAwaitPromise))
	require.NoError(t, err)

	started.stop()
	// A tapped alert opens its card's address while hq restarts.
	require.NoError(t, chromedp.Do(limited, chromedp.Navigate(started.url+"/?card#card")))
	heading, err := chromedp.Run(limited, chromedp.Evaluate[string](`document.querySelector("h1").textContent`))
	require.NoError(t, err)
	assert.Equal(t, "hq cannot be reached", heading)

	// Once hq answers at its address again, the page opens what was asked for, with no tap.
	address, err := url.Parse(started.url)
	require.NoError(t, err)
	start(t, store, home, "-port", address.Port())
	again, stop := context.WithTimeout(tab, patience)
	defer stop()
	require.NoError(t, chromedp.Do(again, chromedp.WaitReady(chromedp.CSS(`#cards`))))
	opened, err := chromedp.Run(again, chromedp.Evaluate[string](`location.href`))
	require.NoError(t, err)
	assert.Equal(t, started.url+"/?card#card", opened)
}

func TestTapOnANotificationOpensOnlyHqsOwnPages(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	tab := browser(t, started, cookie)
	// The worker's own address, as the browser runs it, and without the pages' policy, which forbids running text.
	require.NoError(t, chromedp.Do(tab, chromedp.Navigate(started.url+"/sw.js")))
	for _, test := range []struct {
		name, address, opened string
	}{
		{"a card of hq's", "/?card#card", started.url + "/?card#card"},
		{"a page of another site", "https://example.com/sign-in", started.url + "/"},
		{"an address hq's own pages are not at", "//example.com/", started.url + "/"},
		{"no address", "http://[", started.url + "/"},
	} {
		t.Run(test.name, func(t *testing.T) {
			// The service worker hq serves is run with the browser's notification event, and records the page it opens.
			opened, err := chromedp.Run(tab, chromedp.Evaluate[string](`(async () => {
				const source = await (await fetch('/sw.js')).text();
				const listeners = {}, opened = [];
				const worker = {location: new URL(location.href), addEventListener: (name, listener) => listeners[name] = listener};
				new Function('self', 'clients', source)(worker, {openWindow: page => opened.push(page)});
				listeners.notificationclick({notification: {data: `+strconv.Quote(test.address)+`, close() {}}, waitUntil() {}});
				return new URL(opened[0], location.href).href;
			})()`, chromedp.EvalAwaitPromise))
			require.NoError(t, err)
			assert.Equal(t, test.opened, opened)
		})
	}
}

func TestTapOnANotificationOpensItsCardClearOfTheTabs(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	// Three cards on a short screen, so the one the notification names is off the screen until it is scrolled to.
	for _, name := range []string{"greet", "shop", "notes"} {
		asking(t, turns, started, cookie, named(t, name))
	}
	named := waitForCard(t, started, cookie, "git push origin main", "<b>shop</b>")
	tab := browser(t, started, cookie)
	for _, size := range screens {
		t.Run("on a "+size.name, func(t *testing.T) {
			// A tap opens the card in a new window. In the same tab, the same address reloads the page, and the
			// navigation ends before the reloaded page has scrolled to the card.
			page, closed := chromedp.NewContext(tab)
			defer closed()
			require.NoError(t, chromedp.Do(page,
				chromedp.EmulateViewport(size.width, 400, chromedp.EmulateScale(size.scale)),
				chromedp.Navigate(started.url+"/?"+named+"#"+named),
			))
			// The card's heading, with its task's number and repository, is on the screen and not under the tabs.
			hidden, err := chromedp.Run(page, chromedp.Evaluate[bool](`new Promise(done => requestAnimationFrame(() => {
				const heading = document.getElementById(`+strconv.Quote(named)+`).querySelector("header").getBoundingClientRect();
				const tabs = document.querySelector("nav").getBoundingClientRect();
				done(heading.top < 0 || heading.bottom > innerHeight || heading.bottom > tabs.top && heading.top < tabs.bottom);
			}))`, chromedp.EvalAwaitPromise))
			require.NoError(t, err)
			assert.False(t, hidden)
		})
	}
}

func TestTurnOnNotificationsSaysWhyItCannot(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	for _, test := range []struct {
		name, before, reason string
	}{
		{"notifications blocked for hq in the browser", "", "blocked"},
		{"a browser with no notifications for web pages", "delete window.PushManager", "Home Screen"},
	} {
		t.Run(test.name, func(t *testing.T) {
			tab := browser(t, started, cookie)
			_, err := chromedp.Call(tab, chrome.SetPermission, chrome.SetPermissionParams{
				Permission: &chrome.PermissionDescriptor{Name: "notifications"}, Setting: chrome.PermissionSettingDenied, Origin: started.url,
			})
			require.NoError(t, err)
			limited, stop := context.WithTimeout(tab, patience)
			defer stop()
			require.NoError(t, chromedp.Do(limited, chromedp.Navigate(started.url+"/")))
			_, err = chromedp.Run(limited, chromedp.Evaluate[bool](test.before+";true"))
			require.NoError(t, err)

			// The reason shows just under the button.
			reason := chromedp.CSS(`#notify + [role=alert]`)
			require.NoError(t, chromedp.Do(limited, chromedp.Click(chromedp.CSS(`#notify`)), chromedp.WaitVisible(reason)))
			said, err := chromedp.Run(limited, chromedp.Text(reason))
			require.NoError(t, err)
			assert.Contains(t, said, test.reason)
		})
	}
}

func TestReplyOnAReviewGoesBackToTheWorker(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repository(t))
	begin(t, turns, id).print <- typed(doneResult)
	review := waitForCard(t, started, cookie, "go test passes")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0other": {"Use a period instead"}}).status)

	again := next(t, turns)
	assert.Contains(t, again.flags, "--resume\n"+id+"\n")
	assert.Equal(t, "Use a period instead", again.stdin)
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>working</span>")
}

func TestQueueShowsItsCardsWhenATaskFileCannotBeRead(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, greeting, repository(t))).print <- typed(askResult)
	waitForCard(t, started, cookie, "<span>#1</span>", "Which mark should the greeting end with?")
	require.NoError(t, os.WriteFile(filepath.Join(started.store, "tasks", "handwritten.md"), []byte("no frontmatter here\n"), 0o600))

	queue := page(started, cookie, "/")

	// The card stays, without its task's number and text.
	require.Equal(t, http.StatusOK, queue.status)
	assert.Contains(t, queue.body, "Which mark should the greeting end with?")
	assert.NotContains(t, queue.body, "<span>#1</span>")
	assert.NotContains(t, queue.body, "Task: "+greeting)
}

func TestPageOrFormThatHqsFilesFailSaysWhatToDo(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	const said = "hq could not read or write its files on the machine it runs on. Try again. If it fails again, " +
		"what went wrong below says what to fix there."
	// A task whose file is taken by a folder cannot be stored, so the form that adds it says what to do.
	id := uuid.New().String()
	require.NoError(t, os.Mkdir(filepath.Join(started.store, "tasks", id+".md"), 0o700))
	added := request(context.Background(), http.MethodPost, started.url+"/tasks", "Cookie", cookie,
		url.Values{"id": {id}, "text": {greeting}, "dir": {repository(t)}}.Encode())
	assert.Equal(t, http.StatusInternalServerError, added.status)
	assert.True(t, strings.HasPrefix(added.body, said+" What went wrong: the task was not stored: "))

	// A page that lists the tasks cannot read that folder as a task, and says so under its heading and the tabs.
	for _, test := range []struct{ path, heading string }{{"/tasks", "Tasks"}, {"/workers", "Workers"}} {
		shown := page(started, cookie, test.path)
		assert.Equal(t, http.StatusInternalServerError, shown.status)
		assert.Contains(t, shown.body, `<nav aria-label="Pages">`)
		assert.Contains(t, shown.body, "<h1>"+test.heading+"</h1>\n\n<main>\n"+`<div class="error" role="alert">`+said+
			`<details class="more"><summary>Details</summary><p class="text">What went wrong: `)
	}
}

func TestWorkersQuestionIsAnsweredFromThePhone(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repository(t))
	begin(t, turns, id).print <- typed(askResult)
	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	// With no principle on file the orchestrator has nothing of the user's to answer from, so it is not asked.
	assert.Empty(t, turns)
	queue := page(started, cookie, "/").body
	assert.Contains(t, queue, decisionHeading)
	assert.Contains(t, queue, `<button name="q0" value="Exclamation mark">`)
	assert.Contains(t, queue, `<button name="q0" value="Period">`)

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)

	again := next(t, turns)
	assert.Contains(t, again.flags, "--resume\n"+id+"\n")
	assert.Equal(t, "Period", again.stdin)
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, "<span>decision</span>")
	assert.Contains(t, log, `<p class="answer">Period</p>`)
}

func TestWorkersQuestionShowsItsPicturesAndVideos(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	outside := filepath.Join(t.TempDir(), "secret.png")
	require.NoError(t, os.WriteFile(outside, []byte("not the worker's"), 0o600))
	worker := begin(t, turns, assign(t, started, cookie, greeting, repository(t)))
	require.NoError(t, os.MkdirAll(filepath.Join(worker.dir, "shots"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(worker.dir, "shots", "greeting.png"), []byte("picture bytes"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(worker.dir, "demo.mp4"), []byte("video bytes"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(worker.dir, "logo.svg"), []byte("<svg/>"), 0o600))
	require.NoError(t, os.Symlink(outside, filepath.Join(worker.dir, "link.png")))
	require.NoError(t, syscall.Mkfifo(filepath.Join(worker.dir, "pipe.png"), 0o600))
	result, err := json.Marshal(map[string]any{"status": "needs_decision", "report": "Which greeting looks right?", "options": []string{"First", "Second"},
		"artifacts": []string{"shots/greeting.png", "demo.mp4", "logo.svg", "../secret.png", outside, "link.png", "pipe.png"}})
	require.NoError(t, err)
	worker.print <- typed(string(result))
	id := waitForCard(t, started, cookie, "Which greeting looks right?")

	queue := page(started, cookie, "/").body

	// The picture and the video are on the card itself, each named for what it is. A file of another kind or outside the
	// worktree is not offered.
	assert.Contains(t, queue, `<img class="artifact" alt="A picture from the worker" src="/artifact/`+id+`/0">`)
	assert.Contains(t, queue, `<video class="artifact" controls playsinline preload="metadata" aria-label="A video from the worker" src="/artifact/`+id+`/1"></video>`)
	assert.Contains(t, queue, `src="/artifact/`+id+`/2"`)
	assert.Contains(t, queue, `src="/artifact/`+id+`/3"`)
	assert.NotContains(t, queue, `src="/artifact/`+id+`/4"`)
	for _, test := range []struct {
		name   string
		path   string
		cookie string
		status int
		kind   string
		body   string
	}{
		{name: "picture", path: "/artifact/" + id + "/0", cookie: cookie, status: http.StatusOK, kind: "image/png", body: "picture bytes"},
		{name: "video", path: "/artifact/" + id + "/1", cookie: cookie, status: http.StatusOK, kind: "video/mp4", body: "video bytes"},
		{name: "link that leads out of the worktree", path: "/artifact/" + id + "/2", cookie: cookie, status: http.StatusNotFound},
		{name: "index past the last", path: "/artifact/" + id + "/4", cookie: cookie, status: http.StatusNotFound},
		{name: "card that is not open", path: "/artifact/" + uuid.New().String() + "/0", cookie: cookie, status: http.StatusNotFound},
		{name: "device that is not paired", path: "/artifact/" + id + "/0", status: http.StatusUnauthorized},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := page(started, test.cookie, test.path)
			assert.Equal(t, test.status, got.status)
			if test.body != "" {
				assert.Equal(t, test.kind, got.kind)
				assert.Equal(t, test.body, got.body)
			}
		})
	}
	// A file that is not a regular one, such as a pipe no one writes to, is refused at once.
	piped, stop := context.WithTimeout(context.Background(), patience)
	defer stop()
	got := request(piped, http.MethodGet, started.url+"/artifact/"+id+"/3", "Cookie", cookie, "")
	require.NoError(t, got.err)
	assert.Equal(t, http.StatusNotFound, got.status)
	// A phone plays a video only when it can ask for part of it.
	ranged, err := http.NewRequest(http.MethodGet, started.url+"/artifact/"+id+"/1", nil)
	require.NoError(t, err)
	ranged.Header.Set("Cookie", cookie)
	ranged.Header.Set("Range", "bytes=0-4")
	part, err := http.DefaultClient.Do(ranged)
	require.NoError(t, err)
	defer func() { _ = part.Body.Close() }()
	played, err := io.ReadAll(part.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusPartialContent, part.StatusCode)
	assert.Equal(t, "video", string(played))

	// Once answered, the card's files are no longer served.
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "q0": {"First"}}).status)
	assert.Equal(t, "First", next(t, turns).stdin)
	assert.Equal(t, http.StatusNotFound, page(started, cookie, "/artifact/"+id+"/0").status)
}

func TestWorkersOptionNamedAcceptDoesNotCloseTheTask(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repository(t))
	begin(t, turns, id).print <- typed(`{"status":"needs_decision","report":"Take the upstream change?","options":["Accept","Reject"]}`)
	asked := waitForCard(t, started, cookie, "Take the upstream change?")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Accept"}}).status)

	assert.Equal(t, "Accept", next(t, turns).stdin)
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>working</span>")
}

func TestWorkerThatCannotGiveAResultRaisesAFailureCard(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	halted, unfinished := "The worker&#39;s run stopped before it gave a result.", "The worker stopped without finishing its work or asking you anything."
	for _, test := range []struct {
		name    string
		printed string
		// lead is the card's first line, in plain words, and wantErr what went wrong, below it.
		lead, wantErr string
		// triaged is set when the failure is hq's own, so the orchestrator is asked for a task to put it right.
		triaged bool
	}{
		{name: "the run exits with an error", printed: "", lead: halted, wantErr: "exit status 22", triaged: true},
		{name: "the run reports an error", printed: `{"is_error":true,"result":"The API returned an error"}`, lead: halted, wantErr: "The API returned an error"},
		{name: "the run gives no typed result", printed: `{"is_error":false,"result":"Just prose"}`, lead: halted, wantErr: "claude gave no typed result: Just prose"},
		{name: "the run prints something that is not JSON", printed: "Segmentation fault", lead: halted, wantErr: "read claude output"},
		{name: "the typed result has the wrong shape", printed: typed(`{"status":7}`), lead: halted, wantErr: "read claude result"},
		{name: "the typed result is null", printed: typed("null"), lead: halted, wantErr: "claude gave no typed result"},
		{name: "the worker reports neither done nor a question", printed: typed(`{"status":"blocked","report":"Waiting on CI","options":[]}`), lead: unfinished, wantErr: "Waiting on CI"},
	} {
		t.Run(test.name, func(t *testing.T) {
			id := assign(t, started, cookie, test.name, repo)
			begin(t, turns, id).print <- test.printed
			if test.triaged {
				triage := next(t, turns)
				assert.Contains(t, triage.stdin, "\nthe worker's turn failed: claude: exit status 22")
				triage.print <- typed(`{"text":"","dir":""}`)
			}

			failed := waitForCard(t, started, cookie, "Task: "+test.name)

			queue := page(started, cookie, "/").body
			assert.Contains(t, queue, failureHeading)
			assert.Contains(t, queue, `<p class="lead">`+test.lead+`</p>`)
			assert.Contains(t, queue, test.wantErr)
			assert.Contains(t, queue, `<button name="q0" value="Retry">Retry<small>Runs the step that stopped again.</small></button>`)
			assert.NotContains(t, queue, `value="Accept"`)
			// Retry sends the worker back into the same session.
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {failed}, "q0": {"Retry"}}).status)
			assert.Regexp(t, "<span>failure</span> <span>#[0-9]+</span> <span>by you</span> <span>run failed</span>", page(started, cookie, "/log").body)
			retried := next(t, turns)
			assert.Contains(t, retried.flags, "--resume\n"+id+"\n")
			require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)
			stopped(t, retried)
		})
	}
}

func TestRetryAfterAFailedTurnSendsTheAnswerAgain(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repository(t))
	begin(t, turns, id).print <- typed(askResult)
	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)
	// The turn that carries the answer fails, and so does the attempt to start the session anew.
	next(t, turns).print <- ""
	next(t, turns).print <- ""
	next(t, turns).print <- typed(`{"text":"","dir":""}`)
	failed := waitForCard(t, started, cookie, "exit status 22")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {failed}, "q0": {"Retry"}}).status)

	retried := next(t, turns)
	assert.Contains(t, retried.flags, "--resume\n"+id+"\n")
	assert.Equal(t, "Period", retried.stdin)
	// Text typed on a failure card is the next turn instead.
	retried.print <- ""
	next(t, turns).print <- ""
	next(t, turns).print <- typed(`{"text":"","dir":""}`)
	require.Eventually(t, func() bool {
		failed = card(page(started, cookie, "/").body, "exit status 22")
		return failed != ""
	}, patience, tick)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {failed}, "q0other": {"Stop and report what you have"}}).status)
	assert.Equal(t, "Stop and report what you have", next(t, turns).stdin)
}

// called posts a call a task's worker is about to make, the way its PreToolUse hook does.
func called(t *testing.T, started site, id, tool, input string) {
	t.Helper()
	got := await(t, hold(context.Background(), t, started, `{"hook_event_name":"PreToolUse","session_id":"`+id+`","cwd":"/work","tool_name":"`+tool+`","tool_input":`+input+`}`))
	require.Equal(t, http.StatusNoContent, got.status)
}

const quietNote = "The worker has not read, edited or run anything for "

func TestWorkerThatGoesQuietGetsACardWhoseAnswerRunsItsTurnAgain(t *testing.T) {
	for _, test := range []struct {
		name string
		// form is the answer on the quiet card, and next the turn the worker is then given.
		form url.Values
		next string
	}{
		{"Retry", url.Values{"q0": {"Retry"}}, "Period"},
		{"OwnText", url.Values{"q0other": {"Report what you have"}}, "Report what you have"},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			started := start(t, t.TempDir(), t.TempDir(), "-quiet", "300ms")
			cookie := pair(t, started)
			id := assign(t, started, cookie, greeting, repository(t))
			// The worker asks first, so the turn that goes quiet is one whose words are known.
			begin(t, turns, id).print <- typed(askResult)
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {waitForCard(t, started, cookie, "Which mark should the greeting end with?")}, "q0": {"Period"}}).status)
			run := next(t, turns)
			called(t, started, id, "Read", `{"file_path":"/work/greet.go"}`)
			waitForCard(t, started, cookie, `<p class="lead">`+quietNote+"under a second.</p>", "What it did last: Reading greet.go")
			// A call means it is at work: the card goes, and comes back once it is quiet again.
			called(t, started, id, "Bash", `{"command":"go test ./...","description":"Run the tests"}`)
			require.Eventually(t, func() bool { return card(page(started, cookie, "/").body, "What it did last: Reading greet.go") == "" }, patience, tick)
			quiet := waitForCard(t, started, cookie, `<p class="lead">`+quietNote+"under a second.</p>", "What it did last: Run the tests")
			assert.Contains(t, page(started, cookie, "/").body, `<button name="q0" value="Retry">Retry<small>Stops the worker and runs the same turn again.</small></button>`)

			test.form.Set("id", quiet)
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, test.form).status)

			stopped(t, run)
			again := next(t, turns)
			assert.Contains(t, again.flags, "--resume\n"+id+"\n")
			assert.Equal(t, test.next, again.stdin)
			assert.Contains(t, page(started, cookie, "/log").body, "<span>failure</span> <span>#1</span> <span>by you</span> <span>worker went quiet</span>")
			again.print <- typed(doneResult)
			waitForCard(t, started, cookie, "go test passes")
		})
	}
}

func TestQuietCardGoesWhenTheTurnEnds(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir(), "-quiet", "100ms")
	cookie := pair(t, started)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
	id := assign(t, started, cookie, greeting, repository(t))
	run := begin(t, turns, id)
	waitForCard(t, started, cookie, `<p class="lead">`+quietNote+"under a second.</p>", "What it did last: nothing yet in this turn")
	require.Eventually(t, func() bool { return len(device.received()) == 1 }, patience, tick)
	assert.Equal(t, "The worker has been idle for under a second: should hq run its turn again?", device.open(t, device.received()[0].body)["body"])

	run.print <- typed(doneResult)

	waitForCard(t, started, cookie, "go test passes")
	assert.Empty(t, card(page(started, cookie, "/").body, quietNote))
}

func TestWorkerWaitingOnACardGetsNoQuietCard(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir(), "-quiet", "500ms")
	cookie := pair(t, started)
	first := assign(t, started, cookie, "First task", repo)
	begin(t, turns, first)
	asked := hold(context.Background(), t, started, wants(first, "/work", "Bash", push))
	prompt := waitForCard(t, started, cookie, "git push origin main")
	// The second worker starts after the first asked, so the second's card cannot come before the first's would.
	second := assign(t, started, cookie, "Second task", repo)
	begin(t, turns, second)

	waitForCard(t, started, cookie, "Task: Second task", quietNote)

	assert.Empty(t, card(page(started, cookie, "/").body, "Task: First task", quietNote))
	// The clock starts again from the answer.
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {prompt}, "answer": {"allow"}}).status)
	await(t, asked)
	waitForCard(t, started, cookie, "Task: First task", quietNote)
}

func TestTaskInARepositoryThatCannotBranchRaisesAFailureCard(t *testing.T) {
	turns := agents(t)
	// A repository with no commit has nothing for a worktree to branch from.
	empty := t.TempDir()
	require.NoError(t, exec.Command("git", "-C", empty, "init", "-q").Run())
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	assign(t, started, cookie, greeting, empty)

	// git failing is hq's own, so the orchestrator is asked for a task to put it right. It finds none.
	triage := next(t, turns)
	assert.Contains(t, triage.stdin, "\nthe worker's turn failed: clone the repository: git: exit status")
	triage.print <- typed(`{"text":"","dir":""}`)
	waitForCard(t, started, cookie, "clone the repository")
	queue := page(started, cookie, "/").body
	assert.Contains(t, queue, failureHeading)
	// With no worktree there is nowhere to run the worker, so the card names git alone.
	assert.NotContains(t, queue, "claude")
	assert.Empty(t, turns)
}

func TestCancelStopsTheWorkerAndClosesTheTask(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repository(t))
	worker := begin(t, turns, id)
	// Cancelling sits apart from the task's text, and asks once more before it acts.
	assert.Contains(t, page(started, cookie, "/tasks").body, `<details class="end">
    <summary>Close this task</summary>
    <form method="post" action="/tasks"><p>Its worker stops, and its cards leave the Queue.</p>`+
		`<button name="cancel" value="`+id+`" class="stop">Close task #1</button></form>`)

	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)

	stopped(t, worker)
	tasks := page(started, cookie, "/tasks").body
	assert.Contains(t, tasks, "<span>canceled by you</span>")
	assert.Contains(t, tasks, "No open tasks.")
	assert.Empty(t, turns)
}

func TestCancelWithdrawsTheWorkersCard(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repository(t))
	begin(t, turns, id).print <- typed(doneResult)
	review := waitForCard(t, started, cookie, "go test passes")

	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)

	assert.Empty(t, card(page(started, cookie, "/").body, "go test passes"))
	// The outcome stays cancel: the card can no longer be accepted, and a second cancel changes nothing.
	assert.Equal(t, http.StatusConflict, tap(started, cookie, url.Values{"id": {review}, "q0": {"Accept"}}).status)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)
	stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
	require.NoError(t, err)
	assert.Contains(t, string(stored), "answer: cancel\n")
	assert.Empty(t, turns)
	// Once the task is closed its session is no worker of hq's: resumed by hand, it raises no card, even with the workers' key.
	resumed := await(t, hold(context.Background(), t, started, wants(id, "/home/me/shop", "Bash", push)))
	assert.Equal(t, http.StatusNoContent, resumed.status)
	assert.Empty(t, card(page(started, cookie, "/").body, "git push origin main"))
}

// whose reads the task a run belongs to from the session its flags name.
func whose(run turn) string {
	_, rest, _ := strings.Cut(run.flags, "--resume\n")
	id, _, _ := strings.Cut(rest, "\n")
	return id
}

// delegated adds a task the way an agent with the token does.
func delegated(t *testing.T, started site, text, dir string) string {
	t.Helper()
	id := uuid.New().String()
	added := request(context.Background(), http.MethodPost, started.url+"/tasks", "Authorization", "Bearer "+started.token, url.Values{"id": {id}, "text": {text}, "dir": {dir}}.Encode())
	require.NoError(t, added.err)
	require.Equal(t, http.StatusSeeOther, added.status)
	return id
}

func TestTaskAnAgentAddsIsListedAndGetsNoWorkerUntilTheUserApprovesIt(t *testing.T) {
	turns := agents(t)
	store, home, repo := t.TempDir(), t.TempDir(), repository(t)
	started := start(t, store, home, "-repo", repo)
	cookie := pair(t, started)

	id := delegated(t, started, greeting, repo)

	tasks := page(started, cookie, "/tasks").body
	assert.Contains(t, tasks, "<pre>"+greeting+"</pre>")
	assert.Contains(t, tasks, "<span>added by an agent</span>")
	// The card leads with the task itself, so its task is not folded under the number as well.
	asked := waitForCard(t, started, cookie, `<p class="lead">`+greeting+`</p>`+"\n  "+
		`<p class="text">An agent added this task. hq cannot check which agent it is. No worker starts it until you approve it.</p>`)
	queue := page(started, cookie, "/").body
	assert.Contains(t, queue, `<header data-kind="approval"><span>#1</span> <b>`)
	assert.NotContains(t, queue, `<details class="task">`)
	assert.Contains(t, queue, "<legend>Start this task? Or type changes to it, and it starts with them.</legend>")
	assert.Contains(t, queue, `<button name="q0" value="Approve">Approve<small>A worker starts it.</small></button>`)
	assert.Contains(t, queue, `<summary>Close this task</summary>`+"\n    "+`<form method="post" action="/answer"><input type="hidden" name="id" value="`+asked+
		`"><p>Closes it without starting it.</p><button name="q0" value="Cancel" class="stop">Close task #1</button></form>`)
	stored, err := os.ReadFile(filepath.Join(store, "tasks", id+".md"))
	require.NoError(t, err)
	assert.Contains(t, string(stored), "pending: true\n")
	// The task waits for the user, so adding another is no advice: the Tasks page says what it waits for.
	assert.Contains(t, page(started, cookie, "/workers").body,
		`<p class="empty">No agent is working. The Tasks page says what each open task waits for.</p>`)
	// A task added after it gets the first worker, and the waiting task has none by the time hq stops.
	other := assign(t, started, cookie, "other", repository(t))
	first := next(t, turns)
	assert.Equal(t, other, whose(first))
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, other).status)
	stopped(t, first)
	require.Equal(t, 0, started.stop())
	assert.Empty(t, turns)

	// Its card comes back after a restart, since the task waits in the store.
	restarted := start(t, store, home, "-repo", repo)
	approval := waitForCard(t, restarted, cookie, "An agent added this task.")

	require.Equal(t, http.StatusSeeOther, tap(restarted, cookie, url.Values{"id": {approval}, "q0": {"Approve"}}).status)

	assert.Equal(t, greeting, begin(t, turns, id).stdin)
	assert.NotContains(t, page(restarted, cookie, "/tasks").body, "added by an agent")
	assert.Contains(t, page(restarted, cookie, "/log").body, "Approve")
}

// answer is the part of a reply from /mcp that the tests read.
type answer struct {
	Result struct {
		ProtocolVersion string `json:"protocolVersion"`
		Tools           []struct {
			Name string `json:"name"`
		} `json:"tools"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	} `json:"result"`
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
}

// tool posts one JSON-RPC request to /mcp with the Authorization header given, as an agent's MCP client does, and
// decodes the reply.
func tool(t *testing.T, started site, authorization, body string) answer {
	t.Helper()
	replied := request(context.Background(), http.MethodPost, started.url+"/mcp", "Authorization", authorization, body)
	require.NoError(t, replied.err)
	require.Equal(t, http.StatusOK, replied.status)
	var got answer
	require.NoError(t, json.Unmarshal([]byte(replied.body), &got))
	return got
}

func TestAgentListsAndAddsTasksOverMCP(t *testing.T) {
	turns := agents(t)
	dir := repository(t)
	started := start(t, t.TempDir(), t.TempDir(), "-repo", dir)
	cookie := pair(t, started)

	initialized := tool(t, started, "Bearer "+started.token, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	assert.Equal(t, "2025-06-18", initialized.Result.ProtocolVersion)
	notified := request(context.Background(), http.MethodPost, started.url+"/mcp", "Authorization", "Bearer "+started.token, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	require.NoError(t, notified.err)
	assert.Equal(t, http.StatusAccepted, notified.status)
	offered := tool(t, started, "Bearer "+started.token, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`).Result.Tools
	names := make([]string, 0, len(offered))
	for _, described := range offered {
		names = append(names, described.Name)
	}
	assert.Equal(t, []string{"list_tasks", "add_task"}, names)

	id := uuid.New().String()
	call := fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"add_task","arguments":{"id":%q,"text":%q,"dir":%q}}}`, id, greeting, dir)
	added := tool(t, started, "Bearer "+started.token, call)
	require.False(t, added.Result.IsError)
	waitForCard(t, started, cookie, "An agent added this task.")
	// Sent again, the same call adds nothing.
	require.False(t, tool(t, started, "Bearer "+started.token, call).Result.IsError)

	listed := tool(t, started, "Bearer "+started.token, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"list_tasks","arguments":{}}}`)
	require.False(t, listed.Result.IsError)
	require.Len(t, listed.Result.Content, 1)
	var tasks struct {
		Tasks []struct {
			ID    string `json:"id"`
			Dir   string `json:"dir"`
			State string `json:"state"`
			Text  string `json:"text"`
		} `json:"tasks"`
		Folders []string `json:"folders"`
	}
	require.NoError(t, json.Unmarshal([]byte(listed.Result.Content[0].Text), &tasks))
	require.Len(t, tasks.Tasks, 1)
	assert.Equal(t, id, tasks.Tasks[0].ID)
	assert.Equal(t, dir, tasks.Tasks[0].Dir)
	assert.Equal(t, "waits for the user's approval", tasks.Tasks[0].State)
	assert.Equal(t, greeting, tasks.Tasks[0].Text)
	assert.Equal(t, []string{dir}, tasks.Folders)
	require.Equal(t, 0, started.stop())
	assert.Empty(t, turns)
}

func TestToolsRefuseWhatAnAgentMayNotDo(t *testing.T) {
	agents(t)
	dir := repository(t)
	started := start(t, t.TempDir(), t.TempDir(), "-repo", dir)
	first := delegated(t, started, greeting, dir)
	for range 4 {
		delegated(t, started, greeting, dir)
	}

	for _, test := range []struct {
		name string
		body string
		want string
	}{
		{"NotJSON", `{`, "send one JSON-RPC request"},
		{"UnknownMethod", `{"jsonrpc":"2.0","id":1,"method":"resources/list"}`, "unknown method resources/list"},
		{"UnknownTool", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"cancel_task","arguments":{}}}`, "unknown tool cancel_task"},
		{"OrchestratorsTool", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_task","arguments":{"number":1}}}`, "unknown tool read_task"},
		{"BadTaskID", fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"add_task","arguments":{"id":"1","text":"Tidy","dir":%q}}}`, dir), `bad task id "1"`},
		{"FolderOfNoTask", fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"add_task","arguments":{"id":%q,"text":"Tidy","dir":%q}}}`, uuid.New().String(), repository(t)), "has had no task of the user's"},
		{"SixthTaskWaiting", fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"add_task","arguments":{"id":%q,"text":"Tidy","dir":%q}}}`, uuid.New().String(), dir), "five tasks from agents already wait for the user's approval"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := tool(t, started, "Bearer "+started.token, test.body)
			text := got.Error.Message
			for _, part := range got.Result.Content {
				text += part.Text
			}
			assert.Contains(t, text, test.want)
		})
	}

	// The form refuses a sixth waiting task too, and still takes a resend of one already added.
	sixth := request(context.Background(), http.MethodPost, started.url+"/tasks", "Authorization", "Bearer "+started.token, url.Values{"id": {uuid.New().String()}, "text": {greeting}, "dir": {dir}}.Encode())
	require.NoError(t, sixth.err)
	assert.Equal(t, http.StatusBadRequest, sixth.status)
	resent := request(context.Background(), http.MethodPost, started.url+"/tasks", "Authorization", "Bearer "+started.token, url.Values{"id": {first}, "text": {greeting}, "dir": {dir}}.Encode())
	require.NoError(t, resent.err)
	assert.Equal(t, http.StatusSeeOther, resent.status)
}

func TestFormTakesFromAnAgentOnlyARepositoryOfTheUsersTasks(t *testing.T) {
	agents(t)
	source, bin, store, address := repository(t), t.TempDir(), t.TempDir(), temporal(t)
	// The fake gh clones any repository from source, writing each call's arguments to gh.calls.
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\n"+
		`echo "$*" >> "$0.calls"`+"\n"+
		`case "$1 $2" in`+"\n"+
		`"repo clone") git clone -q `+source+` "$4" ;;`+"\n"+
		"esac\n"), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	started := start(t, store, t.TempDir(), "-temporal", address, "-repo", source)
	runner(t, address, "lime")
	cookie := pair(t, started)

	for _, test := range []struct {
		name string
		form url.Values
	}{
		{"RepositoryOfNoTask", url.Values{"dir": {repository(t)}}},
		{"RepositoryOnGitHub", url.Values{"dir": {"acme/private"}}},
		{"AnotherMachine", url.Values{"dir": {source}, "machine": {"lime"}}},
		{"AnotherMachineTyped", url.Values{"dir": {source}, "machine": {"(another)"}, "othermachine": {"lime"}}},
		{"RepositoryOnGitHubOnAnotherMachine", url.Values{"dir": {"acme/private"}, "machine": {"lime"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.form.Set("id", uuid.New().String())
			test.form.Set("text", test.name)

			added := request(context.Background(), http.MethodPost, started.url+"/tasks", "Authorization", "Bearer "+started.token, test.form.Encode())

			require.NoError(t, added.err)
			assert.Equal(t, http.StatusBadRequest, added.status)
			assert.NotContains(t, page(started, cookie, "/tasks").body, test.name)
		})
	}
	// Nothing was cloned for the agent, here or on lime, before any approval.
	assert.NotContains(t, calls(t, bin), "repo clone")
}

func TestTaskAnAgentAddsIsChangedOrCanceledOnItsCard(t *testing.T) {
	for _, test := range []struct {
		name string
		form url.Values
		want string
	}{
		{"TypedText", url.Values{"q0other": {"Say it in French"}}, greeting + "\n\nChanges you asked for:\nSay it in French"},
		{"Cancel", url.Values{"q0": {"Cancel"}}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			repo := repository(t)
			started := start(t, t.TempDir(), t.TempDir(), "-repo", repo)
			cookie := pair(t, started)
			id := delegated(t, started, greeting, repo)
			approval := waitForCard(t, started, cookie, "An agent added this task.")

			test.form.Set("id", approval)
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, test.form).status)

			if test.want == "" {
				// The task closes once its step has taken the answer, just after the tap returns.
				require.Eventually(t, func() bool {
					return strings.Contains(page(started, cookie, "/tasks").body, "<span>canceled ")
				}, patience, tick)
				assert.Contains(t, page(started, cookie, "/tasks").body, "No open tasks.")
				assert.Empty(t, turns)
				return
			}
			assert.Equal(t, test.want, begin(t, turns, id).stdin)
		})
	}
}

func TestEveryTaskThatWaitsOnNothingGetsAWorkerAtOnce(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	ids := []string{assign(t, started, cookie, "one", repository(t)), assign(t, started, cookie, "two", repository(t)), assign(t, started, cookie, "three", repository(t))}

	// No worker has finished, yet all three run at once: hq puts no cap on how many workers run.
	first, second, third := next(t, turns), next(t, turns), next(t, turns)
	assert.ElementsMatch(t, ids, []string{whose(first), whose(second), whose(third)})
}

const (
	allowed = `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}`
	push    = `{"command":"git push origin main","description":"Publish the branch"}`
)

// wants is the permission prompt Claude Code raises for a worker's call.
func wants(id, dir, tool, input string) string {
	return `{"hook_event_name":"PermissionRequest","session_id":"` + id + `","cwd":"` + dir + `","tool_name":"` + tool + `","tool_input":` + input + `}`
}

func TestWorkersPermissionPromptIsAnsweredFromTheQueue(t *testing.T) {
	for _, test := range []struct {
		name      string
		answer    string
		wantReply string
		// wantLogged is the answer as the Log shows it, in the words of its button.
		wantLogged string
	}{
		{name: "Allow", answer: "allow", wantReply: allowed, wantLogged: "Allow"},
		{name: "Deny", answer: "deny", wantReply: `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"Denied by the user from the hq command center."}}}`, wantLogged: "Deny"},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			repo := repository(t)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			device := newPhone(t, http.StatusCreated)
			require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
			id := assign(t, started, cookie, greeting, repo)
			worker := begin(t, turns, id)

			asked := prompting(t, worker.flags, wants(id, worker.dir, "Bash", push))
			prompt := waitForCard(t, started, cookie, "git push origin main")
			// Nobody sits at a worker's terminal, so the push goes with the card, and says what the worker wants to run.
			require.Len(t, device.received(), 1)
			assert.Equal(t, map[string]string{"title": filepath.Base(repo), "body": "Can the worker run git push origin main?", "url": "/?" + prompt + "#" + prompt},
				device.open(t, device.received()[0].body))
			queue := page(started, cookie, "/").body
			assert.Contains(t, queue, `<header data-kind="permission"><span>#1</span> <b>`+filepath.Base(repo)+"</b>")
			assert.Contains(t, queue, `<details class="task"><summary>Task: `+greeting+`</summary></details>`)
			// The card asks its question first, shows the call alone in its box, and says under each answer what it does.
			assert.Contains(t, queue, `<p class="lead">Can the worker do this?</p><pre>Bash: git push origin main`+"\n"+`Publish the branch</pre>`)
			assert.Contains(t, queue, `<button name="answer" value="allow">Allow<small>Runs it once.</small></button>`)
			assert.Contains(t, queue, `<button name="answer" value="deny">Deny<small>Keeps it from running. The worker goes on without it.</small></button>`)
			assert.Contains(t, page(started, cookie, "/tasks").body, "<span>waiting on you</span>")

			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {prompt}, "answer": {test.answer}}).status)
			got := finished(t, asked)
			assert.Zero(t, got.code)
			assert.JSONEq(t, test.wantReply, got.stdout)
			assert.Empty(t, card(page(started, cookie, "/").body, "git push origin main"))
			log := page(started, cookie, "/log").body
			assert.Contains(t, log, "<span>permission</span> <span>#1</span> <span>by you</span>")
			assert.Contains(t, log, `<p class="answer">`+test.wantLogged+`</p>`)
			// The prompt is the user's to answer: no orchestrator turn was spent on it.
			assert.Empty(t, turns)
			worker.print <- typed(doneResult)
			waitForCard(t, started, cookie, "go test passes")
		})
	}
}

// event is what Claude Code sends a worker's hook for one call: before it runs, or once auto mode has blocked it.
func event(name, id, dir, input string) string {
	return `{"hook_event_name":"` + name + `","session_id":"` + id + `","cwd":"` + dir + `","tool_name":"Bash","tool_input":` + input + `,"reason":"Pushing  to the default branch"}`
}

func TestCallAutoModeBlockedIsAnsweredFromTheQueue(t *testing.T) {
	const (
		retry = `{"hookSpecificOutput":{"hookEventName":"PermissionDenied","retry":true}}`
		runs  = `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow","permissionDecisionReason":"Allowed by the user from the hq command center."}}`
	)
	for _, test := range []struct {
		name      string
		answer    string
		wantReply string
		wantRun   string
		// wantLogged is the answer as the Log shows it, in the words of its button.
		wantLogged string
	}{
		{name: "Allow", answer: "allow", wantReply: retry, wantRun: runs, wantLogged: "Allow"},
		{name: "Deny", answer: "deny", wantLogged: "Deny"},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			repo := repository(t)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			device := newPhone(t, http.StatusCreated)
			require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
			id := assign(t, started, cookie, greeting, repo)
			worker := begin(t, turns, id)
			// A call nobody has allowed is left to auto mode.
			assert.Empty(t, finished(t, prompting(t, worker.flags, event("PreToolUse", id, worker.dir, push))).stdout)

			blocked := prompting(t, worker.flags, event("PermissionDenied", id, worker.dir, push))
			prompt := waitForCard(t, started, cookie, "git push origin main")
			require.Len(t, device.received(), 1)
			assert.Equal(t, map[string]string{"title": filepath.Base(repo), "body": "Can the worker run git push origin main?", "url": "/?" + prompt + "#" + prompt},
				device.open(t, device.received()[0].body))
			assert.Contains(t, page(started, cookie, "/").body,
				"<pre>Bash: git push origin main\nPublish the branch\n\nAuto mode blocked this: Pushing to the default branch</pre>")
			assert.Contains(t, page(started, cookie, "/tasks").body, "<span>waiting on you</span>")

			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {prompt}, "answer": {test.answer}}).status)
			got := finished(t, blocked)
			assert.Zero(t, got.code)
			assert.Equal(t, test.wantReply, got.stdout)
			log := page(started, cookie, "/log").body
			assert.Contains(t, log, "<span>permission</span> <span>#1</span> <span>by you</span>")
			assert.Contains(t, log, `<p class="answer">`+test.wantLogged+`</p>`)
			// The Allow is for the call on the card: another call is still auto mode's, and the same call runs once.
			assert.Empty(t, finished(t, prompting(t, worker.flags, event("PreToolUse", id, worker.dir, `{"command":"git push --force origin main","description":"Publish the branch"}`))).stdout)
			assert.Equal(t, test.wantRun, finished(t, prompting(t, worker.flags, event("PreToolUse", id, worker.dir, push))).stdout)
			assert.Empty(t, finished(t, prompting(t, worker.flags, event("PreToolUse", id, worker.dir, push))).stdout)
			assert.Empty(t, turns)
			worker.print <- typed(doneResult)
			waitForCard(t, started, cookie, "go test passes")
		})
	}
}

func TestAllowTheWorkerDidNotUseIsNotKeptForItsNextTurn(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repository(t))
	worker := begin(t, turns, id)
	blocked := prompting(t, worker.flags, event("PermissionDenied", id, worker.dir, push))
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {waitForCard(t, started, cookie, "git push origin main")}, "answer": {"allow"}}).status)
	finished(t, blocked)
	worker.print <- typed(doneResult)

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {waitForCard(t, started, cookie, "go test passes")}, "q0other": {"Use a period instead"}}).status)
	again := next(t, turns)

	got := finished(t, prompting(t, again.flags, event("PreToolUse", id, again.dir, push)))
	assert.Zero(t, got.code)
	assert.Empty(t, got.stdout)
	again.print <- typed(doneResult)
	waitForCard(t, started, cookie, "go test passes")
}

func TestOnlyAWorkingWorkersPermissionPromptIsTakenInItsName(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repository(t))
	worker := begin(t, turns, id)

	for _, test := range []struct {
		name    string
		payload string
	}{
		{name: "the session ends", payload: `{"hook_event_name":"SessionEnd","session_id":"` + id + `","cwd":"/home/me/shop"}`},
		{name: "the user types", payload: `{"hook_event_name":"UserPromptSubmit","session_id":"` + id + `","cwd":"/home/me/shop"}`},
		{name: "the turn ends", payload: `{"hook_event_name":"Stop","session_id":"` + id + `","cwd":"/home/me/shop","last_assistant_message":"Done."}`},
		{name: "a tool finishes", payload: `{"hook_event_name":"PostToolUse","session_id":"` + id + `","cwd":"/home/me/shop","tool_name":"Bash","tool_input":{"command":"git push"}}`},
		{name: "a question opens", payload: wants(id, "/home/me/shop", "AskUserQuestion", `{"questions":[{"question":"Push?","header":"Push","options":[{"label":"Yes"},{"label":"No"}]}]}`)},
		{name: "a prompt names no tool", payload: wants(id, "/home/me/shop", "", `{"command":"git push"}`)},
		// A session holds the token. Without the key hq gave the worker, it cannot ask in the worker's name.
		{name: "a prompt comes with the token alone", payload: wants(id, "/home/me/shop", "Bash", `{"command":"git push"}`)},
		{name: "a blocked call comes with the token alone", payload: event("PermissionDenied", id, "/home/me/shop", `{"command":"git push"}`)},
		{name: "a call about to run comes with the token alone", payload: event("PreToolUse", id, "/home/me/shop", `{"command":"git push"}`)},
	} {
		t.Run(test.name, func(t *testing.T) {
			// An event that is wrongly held ends at the deadline instead of hanging the suite.
			ctx, stop := context.WithTimeout(context.Background(), patience)
			defer stop()
			got := request(ctx, http.MethodPost, started.url+"/hook", "Authorization", "Bearer "+started.token, test.payload)
			require.NoError(t, got.err)
			assert.Equal(t, http.StatusBadRequest, got.status)
			queue := page(started, cookie, "/").body
			assert.NotContains(t, queue, "Push?")
			assert.NotContains(t, queue, "git push")
		})
	}
	worker.print <- typed(doneResult)
	waitForCard(t, started, cookie, "go test passes")
}

func TestSessionCannotSpeakForATasksWorker(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repository(t))
	begin(t, turns, id).print <- typed(doneResult)
	review := waitForCard(t, started, cookie, "go test passes")

	for _, test := range []struct {
		name    string
		payload string
	}{
		{name: "the session ends", payload: `{"hook_event_name":"SessionEnd","session_id":"` + id + `","cwd":"/home/me/shop"}`},
		{name: "the user types", payload: `{"hook_event_name":"UserPromptSubmit","session_id":"` + id + `","cwd":"/home/me/shop"}`},
		{name: "the turn ends", payload: `{"hook_event_name":"Stop","session_id":"` + id + `","cwd":"/home/me/shop","last_assistant_message":"Done."}`},
		{name: "a prompt opens", payload: `{"hook_event_name":"PermissionRequest","session_id":"` + id + `","cwd":"/home/me/shop","tool_name":"Bash","tool_input":{"command":"git push"}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			// An event that is wrongly held ends at the deadline instead of hanging the suite.
			ctx, stop := context.WithTimeout(context.Background(), patience)
			defer stop()
			got := request(ctx, http.MethodPost, started.url+"/hook", "Authorization", "Bearer "+started.token, test.payload)
			require.NoError(t, got.err)
			assert.Equal(t, http.StatusBadRequest, got.status)
			queue := page(started, cookie, "/").body
			assert.Equal(t, review, card(queue, "go test passes"))
			assert.NotContains(t, queue, "git push")
		})
	}
}

func TestWorkersCardIsPushedAtOnce(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
	id := assign(t, started, cookie, greeting, repo)

	begin(t, turns, id).print <- typed(doneResult)

	review := waitForCard(t, started, cookie, "go test passes")
	require.Eventually(t, func() bool { return len(device.received()) == 1 }, patience, tick)
	// The push names the repository, and asks about the worker's report.
	assert.Equal(t, map[string]string{"title": filepath.Base(repo), "body": "The greeting ends with an exclamation mark. go test passes: accept this work?", "url": "/?" + review + "#" + review},
		device.open(t, device.received()[0].body))
}

func TestMessageToTheOrchestratorAddsATask(t *testing.T) {
	turns := agents(t)
	store, repo := t.TempDir(), repository(t)
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repo)
	begin(t, turns, id).print <- typed(doneResult)
	waitForCard(t, started, cookie, "go test passes")
	message := uuid.New().String()

	sent := say(started, cookie, message, "Also greet in French")

	orchestrator := next(t, turns)
	// The orchestrator loads none of the user's settings and has no tool but hq's own, which read hq. The first message
	// of a conversation names the session the conversation keeps.
	assert.Contains(t, orchestrator.flags, "--model\nclaude-fable-5-2\n")
	for _, flag := range []string{"-p\n", "--restricted\n", "--tools\n\n", "--strict-mcp-config\n", "--mcp-config\n", "--allowedTools\nmcp__hq\n", "--permission-prompts\nnone\n", "--system-prompt\n", "--session-id\n" + message + "\n"} {
		assert.Contains(t, orchestrator.flags, flag)
	}
	// Safe mode would leave out hq's tools along with the user's own.
	assert.NotContains(t, orchestrator.flags, "--safe-mode")
	assert.NotContains(t, orchestrator.flags, "--no-session-persistence")
	assert.NotContains(t, orchestrator.flags, "--resume")
	assert.Contains(t, orchestrator.stdin, "Directories you may add tasks in:\n- "+repo+"\n")
	assert.Contains(t, orchestrator.stdin, "Open tasks, the next to get a free worker first:\n#1 open, waiting on the user, in "+repo+": "+greeting+"\nA task you add takes the number 2, and each one after it the next.\n\nClosed tasks:\n")
	assert.True(t, strings.HasSuffix(orchestrator.stdin, "Message from the user:\nAlso greet in French\n"))
	// What a worker reported is not part of the prompt.
	assert.NotContains(t, orchestrator.stdin, "go test passes")
	orchestrator.print <- typed(`{"reply":"Added a task to greet in French.","tasks":[{"text":"Greet in French","dir":"` + repo + `","quote":"greet in French"}]}`)

	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	// The exchange is on the Chat page alone, and the task it added is on the Tasks page.
	chat := page(started, cookie, "/chat").body
	assert.Contains(t, chat, `<p class="answer">Also greet in French</p>`)
	assert.Contains(t, chat, `<p class="reply">Added a task to greet in French.</p>`)
	tasks := page(started, cookie, "/tasks").body
	assert.NotContains(t, tasks, "Also greet in French")
	assert.Contains(t, tasks, "<pre>Greet in French</pre>")
	stored, err := os.ReadFile(filepath.Join(store, "chat", message+".md"))
	require.NoError(t, err)
	assert.Contains(t, string(stored), "kind: chat\n")
	assert.Contains(t, page(started, cookie, "/principles").body, "No principles yet.")
	assert.Contains(t, string(stored), "by: orchestrator\nanswer: Added a task to greet in French.\n")
	assert.True(t, strings.HasSuffix(string(stored), "---\n\nAlso greet in French\n"))
	// The new task has a worker of its own, started from the task's text.
	resumed := next(t, turns)
	require.Contains(t, resumed.flags, "--resume\n")
	resumed.print <- ""
	assert.Equal(t, "Greet in French", next(t, turns).stdin)

	// The next message resumes the conversation's session, and carries the conversation so far.
	later := say(started, cookie, uuid.New().String(), "What is open?")
	second := next(t, turns)
	assert.Contains(t, second.flags, "--resume\n"+message+"\n")
	// The message being answered is not part of the conversation yet: it comes once, at the end.
	assert.Contains(t, second.stdin, "Conversation so far:\nUser: Also greet in French\nYou: Added a task to greet in French.\n\nMessage from the user:\nWhat is open?\n")
	second.print <- typed(`{"reply":"Two tasks are open.","tasks":[]}`)
	require.Equal(t, http.StatusSeeOther, await(t, later).status)
}

func TestOrchestratorGivesATaskItAddsInChatABudget(t *testing.T) {
	turns := agents(t)
	repo, week := repository(t), time.Now().Add(72*time.Hour).Truncate(time.Second).UTC()
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repo)
	// The worker's run cost a dollar, whatever the weekly limit did meanwhile.
	begin(t, turns, id).print <- limits(0.2, week) + "\n" + limits(0.22, week) + "\n" + costing(doneResult, "1")
	waitForCard(t, started, cookie, "go test passes")
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)

	sent := say(started, cookie, uuid.New().String(), "Also greet in French")

	orchestrator := next(t, turns)
	assert.Contains(t, orchestrator.stdin, "\nClosed tasks:\n- closed (cancel), in "+repo+", cost $1: "+greeting+"\n")
	orchestrator.print <- typed(`{"reply":"Added a task to greet in French.","tasks":[{"text":"Greet in French","dir":"` + repo + `","budget":3,"quote":"greet in French"}]}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>used $0 of $3</span>")
}

func TestChatBudgetThatIsNotAPositiveNumberIsNotKept(t *testing.T) {
	for _, test := range []struct{ name, budget string }{
		{"Zero", "0"},
		{"Negative", "-2"},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			repo := repository(t)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			begin(t, turns, assign(t, started, cookie, greeting, repo))
			sent := say(started, cookie, uuid.New().String(), "Also greet in French")

			next(t, turns).print <- typed(`{"reply":"Added it.","tasks":[{"text":"Greet in French","dir":"` + repo + `","budget":` + test.budget + `,"quote":"greet in French"}]}`)

			require.Equal(t, http.StatusSeeOther, await(t, sent).status)
			assert.Contains(t, page(started, cookie, "/tasks").body, "<pre>Greet in French</pre>")
			assert.NotContains(t, page(started, cookie, "/tasks").body, "<span>used ")
		})
	}
}

func TestOrchestratorIsToldWhatEachDirectoryHolds(t *testing.T) {
	turns := agents(t)
	hq, homelab := repository(t), repository(t)
	commit(t, hq, "README.md", "# hq\n\nA command center for Claude workers.\n")
	commit(t, homelab, "CLAUDE.md", "# homelab\n\nDeploys hq.\n")
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	// The orchestrator adds tasks only where a task from the form has been.
	for _, dir := range []string{hq, homelab} {
		id := assign(t, started, cookie, "Set the module up", dir)
		run := next(t, turns)
		require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)
		stopped(t, run)
	}

	sent := say(started, cookie, uuid.New().String(), "Show the worker's last call on the Queue")
	orchestrator := next(t, turns)
	assert.Contains(t, orchestrator.stdin, "\n- "+hq+": # hq A command center for Claude workers.\n")
	assert.Contains(t, orchestrator.stdin, "\n- "+homelab+": # homelab Deploys hq.\n")
	orchestrator.print <- typed(`{"reply":"Which page?","tasks":[]}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
}

func TestOrchestratorCannotSendAWorkerToADirectoryNoTaskHasUsed(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	sent := say(started, cookie, uuid.New().String(), "Fix the build")
	next(t, turns).print <- typed(`{"reply":"On it.","tasks":[{"text":"Fix the build","dir":"` + repo + `","quote":"Fix the build"}]}`)

	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	// The reply names the repository as the pages do, and says where to add its first task.
	chat := page(started, cookie, "/chat").body
	assert.Contains(t, chat, "On it.\nNot added: no task has used "+filepath.Base(repo)+" yet; add the first one there on the Tasks page")
	assert.NotContains(t, chat, repo)
	assert.Contains(t, page(started, cookie, "/tasks").body, "No open tasks.")
	assert.Empty(t, turns)
}

func TestOrchestratorResultThatCannotBeReadAddsNothing(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repo)
	worker := next(t, turns)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)
	stopped(t, worker)

	sent := say(started, cookie, uuid.New().String(), "Also greet in French")
	next(t, turns).print <- typed(`{"tasks":[{"text":"Greet in French","dir":"` + repo + `","quote":"greet in French"}],"principle":true,"reply":7}`)

	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	chat := page(started, cookie, "/chat").body
	assert.Contains(t, chat, "The orchestrator did not answer. Send your message again to ask once more.</p>")
	assert.Contains(t, chat, `<p class="text">What went wrong: read claude result`)
	tasks := page(started, cookie, "/tasks").body
	assert.Contains(t, tasks, "No open tasks.")
	assert.NotContains(t, tasks, "<pre>Greet in French</pre>")
	assert.Contains(t, page(started, cookie, "/principles").body, "No principles yet.")
	assert.Empty(t, turns)
}

func TestMessageIsKeptWhenTheOrchestratorDoesNotAnswer(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	sent := say(started, cookie, uuid.New().String(), "What is running?")
	// While the turn runs, the message is already on the page.
	orchestrator := next(t, turns)
	waiting := page(started, cookie, "/chat").body
	assert.Contains(t, waiting, `<p class="answer">What is running?</p>`)
	assert.Contains(t, waiting, "No reply yet.")
	orchestrator.print <- ""

	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	chat := page(started, cookie, "/chat").body
	assert.Contains(t, chat, `<p class="answer">What is running?</p>`)
	// The reply says what to do next, and what went wrong, in the words of what failed, is under Details.
	assert.Contains(t, chat, `<p class="reply">The orchestrator did not answer. Send your message again to ask once more.</p>`+"\n  "+
		`<details class="more"><summary>Details</summary><p class="text">What went wrong: claude: exit status 22`)
}

func TestChatShowsTheReplyWhenItLands(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	// The post returns while the turn still runs: a turn that reads hq takes minutes, and a phone may drop the connection.
	ctx, stop := context.WithTimeout(context.Background(), patience)
	defer stop()
	posted := request(ctx, http.MethodPost, started.url+"/chat", "Cookie", cookie, url.Values{"id": {uuid.New().String()}, "message": {"What is open?"}}.Encode())
	require.NoError(t, posted.err)
	require.Equal(t, http.StatusSeeOther, posted.status)
	orchestrator := next(t, turns)
	// The reply is asked for plain sentences, and shows without the Markdown marks a model writes anyway.
	assert.Contains(t, orchestrator.flags, "plain sentences with no Markdown: the user reads your reply as it is.")
	assert.Contains(t, orchestrator.flags, "Never cite a pull request or its number to the user, who may not have read it: say what the work does or will do.")
	waiting := page(started, cookie, "/chat").body
	assert.Contains(t, waiting, `<div id="exchanges" data-live>`)
	assert.Contains(t, waiting, "No reply yet.")
	orchestrator.print <- typed(`{"reply":"**Nothing** is open.","tasks":[]}`)

	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/chat").body, `<p class="reply">Nothing is open.</p>`)
	}, patience, tick)
}

// hqTools reads what a chat turn was given to reach hq's tools: the address they reach hq at where HQ_URL is not set,
// and the Authorization header they send.
func hqTools(t *testing.T, run turn) (string, string) {
	t.Helper()
	_, rest, found := strings.Cut(run.flags, "--mcp-config\n")
	require.True(t, found)
	config, _, _ := strings.Cut(rest, "\n")
	var parsed struct {
		Servers map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal([]byte(config), &parsed))
	require.Len(t, parsed.Servers, 1)
	server := parsed.Servers["hq"]
	assert.Equal(t, "http", server.Type)
	address, found := strings.CutPrefix(server.URL, "${HQ_URL:-")
	require.True(t, found)
	address, found = strings.CutSuffix(address, "}/mcp")
	require.True(t, found)
	return address, server.Headers["Authorization"]
}

func TestOrchestratorReadsHqWithToolsOfItsOwn(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repository(t))
	begin(t, turns, id).print <- typed(askResult)
	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")

	sent := say(started, cookie, uuid.New().String(), "What does the greeting task ask me?")
	orchestrator := next(t, turns)
	address, key := hqTools(t, orchestrator)
	assert.Equal(t, started.url, address)
	assert.NotEqual(t, "Bearer "+started.token, key)
	offered := tool(t, started, key, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`).Result.Tools
	names := make([]string, 0, len(offered))
	for _, described := range offered {
		names = append(names, described.Name)
	}
	assert.Equal(t, []string{"list_cards", "read_task", "search_log"}, names)

	// The Queue's cards, each with its options.
	listed := tool(t, started, key, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_cards","arguments":{}}}`)
	require.False(t, listed.Result.IsError)
	require.Len(t, listed.Result.Content, 1)
	var queue []struct {
		ID      string     `json:"id"`
		Kind    string     `json:"kind"`
		Number  int        `json:"number"`
		Subject string     `json:"subject"`
		Options [][]string `json:"options"`
	}
	require.NoError(t, json.Unmarshal([]byte(listed.Result.Content[0].Text), &queue))
	require.Len(t, queue, 1)
	assert.Equal(t, asked, queue[0].ID)
	assert.Equal(t, "decision", queue[0].Kind)
	assert.Equal(t, 1, queue[0].Number)
	assert.Contains(t, queue[0].Subject, "Which mark should the greeting end with?")
	require.Len(t, queue[0].Options, 1)
	assert.Contains(t, queue[0].Options[0], "Period")

	// One task by its number, with its open cards.
	read := tool(t, started, key, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"read_task","arguments":{"number":1}}}`)
	require.False(t, read.Result.IsError)
	var task struct {
		Number int `json:"number"`
		Task   struct {
			ID      string
			Subject string
		} `json:"task"`
		Cards []struct {
			ID string `json:"id"`
		} `json:"cards"`
	}
	require.NoError(t, json.Unmarshal([]byte(read.Result.Content[0].Text), &task))
	assert.Equal(t, 1, task.Number)
	assert.Equal(t, id, task.Task.ID)
	assert.Equal(t, greeting, task.Task.Subject)
	require.Len(t, task.Cards, 1)
	assert.Equal(t, asked, task.Cards[0].ID)
	orchestrator.print <- typed(`{"reply":"It asks which mark ends the greeting.","tasks":[]}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)

	// The Log, searched by words.
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)
	next(t, turns)
	found := tool(t, started, key, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"search_log","arguments":{"words":"#1 period"}}}`)
	require.False(t, found.Result.IsError)
	var log struct {
		Entries []struct {
			Number int
			Kind   string
			By     string
			Answer string
		} `json:"entries"`
	}
	require.NoError(t, json.Unmarshal([]byte(found.Result.Content[0].Text), &log))
	require.Len(t, log.Entries, 1)
	assert.Equal(t, 1, log.Entries[0].Number)
	assert.Equal(t, "decision", log.Entries[0].Kind)
	assert.Equal(t, "device", log.Entries[0].By)
	assert.Equal(t, "Period", log.Entries[0].Answer)

	// The key reads hq and does nothing else, and no other key reads it.
	for _, test := range []struct {
		name          string
		authorization string
		body          string
		want          string
	}{
		{"ListTasks", key, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"list_tasks","arguments":{}}}`, "unknown tool list_tasks"},
		{"AddTask", key, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"add_task","arguments":{}}}`, "unknown tool add_task"},
		{"NoTaskOfThatNumber", key, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"read_task","arguments":{"number":9}}}`, "no task has the number 9"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := tool(t, started, test.authorization, test.body)
			text := got.Error.Message
			for _, part := range got.Result.Content {
				text += part.Text
			}
			assert.Contains(t, text, test.want)
		})
	}
	stranger := request(context.Background(), http.MethodPost, started.url+"/mcp", "Authorization", key+"x", `{"jsonrpc":"2.0","id":8,"method":"tools/list"}`)
	require.NoError(t, stranger.err)
	assert.Equal(t, http.StatusUnauthorized, stranger.status)
}

func TestOrchestratorReadsATaskAnAgentAddedOnlyOnceTheUserApprovesIt(t *testing.T) {
	turns, orders := crew(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo, "-evaluate", "0")
	cookie := pair(t, started)
	mine := assign(t, started, cookie, greeting, repo)
	working := begin(t, turns, mine)
	waiting, declined := "Waiting "+uuid.New().String(), "Declined "+uuid.New().String()
	approved := delegated(t, started, waiting, repo)
	approval := waitForCard(t, started, cookie, waiting)
	delegated(t, started, declined, repo)
	refused := waitForCard(t, started, cookie, declined)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {refused}, "q0": {"Cancel"}}).status)
	require.Eventually(t, func() bool { return !strings.Contains(page(started, cookie, "/").body, declined) }, patience, tick)

	// Neither the chat nor its tools show the task waiting for the user's approval, or the one they declined.
	sent := say(started, cookie, uuid.New().String(), "What is open?")
	chat := next(t, turns)
	assert.Contains(t, chat.stdin, "first:\n#1 open, in "+repo+": "+greeting+"\nA task you add takes the number 4")
	assert.NotContains(t, chat.stdin, waiting)
	assert.NotContains(t, chat.stdin, declined)
	_, key := hqTools(t, chat)
	for _, call := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_cards","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"read_task","arguments":{"number":2}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"read_task","arguments":{"number":3}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"search_log","arguments":{"words":"cancel"}}}`,
	} {
		got := tool(t, started, key, call)
		text := got.Error.Message
		for _, part := range got.Result.Content {
			text += part.Text
		}
		assert.NotContains(t, text, waiting)
		assert.NotContains(t, text, declined)
	}
	chat.print <- typed(`{"reply":"One task is open.","tasks":[]}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)

	// Approved, the task is read as one from the form is: a turn says whether it runs beside the open one.
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {approval}, "q0": {"Approve"}}).status)
	ordering := next(t, orders)
	assert.Contains(t, ordering.stdin, "#2 open, held until #1 closes, in "+repo+": "+waiting+"\n")
	assert.NotContains(t, ordering.stdin, declined)
	ordering.print <- typed(`{"reply":"","tasks":[],"order":[],"held":[],"principle":false}`)
	assert.Equal(t, waiting, begin(t, turns, approved).stdin)

	// The review of hq's work reads the user's closed task, and not the one they declined.
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, mine).status)
	stopped(t, working)
	require.Equal(t, http.StatusSeeOther, await(t, reviewNow(started, cookie)).status)
	review := next(t, turns)
	assert.Contains(t, review.stdin, greeting)
	assert.NotContains(t, review.stdin, declined)
	review.print <- typed(`{"report":"One task, canceled.","proposals":[]}`)
}

func TestOrchestratorAnswersACardTheUserAsksItTo(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repository(t))
	begin(t, turns, id).print <- typed(askResult)
	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")

	sent := say(started, cookie, uuid.New().String(), "End #1's greeting with a period")
	next(t, turns).print <- typed(`{"reply":"Answered.","tasks":[],"answers":[{"card":"` + asked + `","labels":["Period"],"quote":"#1's greeting with a period"}]}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)

	// The worker goes on with the answer, and the Log says the orchestrator gave it.
	again := next(t, turns)
	assert.Contains(t, again.flags, "--resume\n"+id+"\n")
	assert.Equal(t, "Period", again.stdin)
	assert.Empty(t, card(page(started, cookie, "/").body, "Which mark should the greeting end with?"))
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, "<span>decision</span> <span>#1</span> <span>by the orchestrator</span>")
	assert.Contains(t, log, `<p class="answer">Period</p>`)
	assert.Contains(t, log, "\n\nEvidence, in your words: #1&#39;s greeting with a period</pre>")
	assert.Contains(t, page(started, cookie, "/chat").body, `<p class="reply">Answered.</p>`)
}

func TestOrchestratorCancelsATaskTheUserAsksItTo(t *testing.T) {
	turns := agents(t)
	store := t.TempDir()
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repository(t))
	worker := begin(t, turns, id)

	sent := say(started, cookie, uuid.New().String(), "Cancel the greeting task")
	next(t, turns).print <- typed(`{"reply":"Canceled.","tasks":[],"cancels":[{"task":1,"quote":"Cancel the greeting task"}]}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)

	// Its worker is stopped, and the task closes as canceled by the orchestrator.
	stopped(t, worker)
	tasks := page(started, cookie, "/tasks").body
	assert.Contains(t, tasks, "No open tasks.")
	assert.Contains(t, tasks, "<span>canceled by the orchestrator, on your word</span>")
	stored, err := os.ReadFile(filepath.Join(store, "tasks", id+".md"))
	require.NoError(t, err)
	assert.Contains(t, string(stored), "by: orchestrator\nanswer: cancel\n")
}

func TestOrchestratorDoesOnlyWhatTheUserAskedAndMayLeaveToItself(t *testing.T) {
	for _, test := range []struct {
		name    string
		message string
		// kinds are the runs of hq's own that ask answers itself, from reads.
		kinds []string
		// ask starts hq with a card on the Queue, and returns hq, the device's cookie, the card's id and the part of its
		// text that finds it.
		ask    func(t *testing.T, turns, reads <-chan turn) (site, string, string, string)
		result func(card string) string
		want   string
	}{
		{
			name:    "WordsThatAreNotTheUsers",
			message: "End the greeting with a period",
			ask:     question,
			result: func(card string) string {
				return `{"reply":"Answered.","answers":[{"card":"` + card + `","labels":["Period"],"quote":"Use a period everywhere"}]}`
			},
			want: "Not answered: \"Use a period everywhere\" is not in your message",
		},
		{
			name:    "AnswerThatIsNotOnTheCard",
			message: "End the greeting with a semicolon",
			ask:     question,
			result: func(card string) string {
				return `{"reply":"Answered.","answers":[{"card":"` + card + `","labels":["Semicolon"],"quote":"End the greeting with a semicolon"}]}`
			},
			want: "Not answered: \"Semicolon\" is not an answer on this card",
		},
		{
			name:    "AnswersToQuestionsTheCardDoesNotAsk",
			message: "End the greeting with a period and merge it",
			ask:     question,
			result: func(card string) string {
				return `{"reply":"Answered.","answers":[{"card":"` + card + `","labels":["Period","Accept"],"quote":"End the greeting with a period and merge it"}]}`
			},
			want: "Not answered: answer only the questions on this card",
		},
		{
			name:    "AcceptOnAReview",
			message: "Merge the greeting task",
			ask: func(t *testing.T, turns, _ <-chan turn) (site, string, string, string) {
				started := start(t, t.TempDir(), t.TempDir())
				cookie := pair(t, started)
				begin(t, turns, assign(t, started, cookie, greeting, repository(t))).print <- typed(doneResult)
				return started, cookie, waitForCard(t, started, cookie, "go test passes"), "go test passes"
			},
			result: func(card string) string {
				return `{"reply":"Merged.","answers":[{"card":"` + card + `","labels":["Accept"],"quote":"Merge the greeting task"}]}`
			},
			want: "Not answered: only you can give this answer: tap it on the Queue",
		},
		{
			name:    "AllowOnAPermission",
			message: "Let the worker push the greeting",
			ask: func(t *testing.T, turns, _ <-chan turn) (site, string, string, string) {
				started := start(t, t.TempDir(), t.TempDir())
				cookie := pair(t, started)
				_, _, permission := asking(t, turns, started, cookie, repository(t))
				return started, cookie, permission, "git push origin main"
			},
			result: func(card string) string {
				return `{"reply":"Allowed.","answers":[{"card":"` + card + `","labels":["allow"],"quote":"Let the worker push the greeting"}]}`
			},
			want: "Not answered: only you can give this answer: tap it on the Queue",
		},
		{
			name:    "AnswerToAnotherAgentsQuestion",
			message: "Move the media stack to lime",
			ask: func(t *testing.T, _, _ <-chan turn) (site, string, string, string) {
				started := start(t, t.TempDir(), t.TempDir())
				cookie := pair(t, started)
				ask(started, outsideAsk)
				return started, cookie, waitForCard(t, started, cookie, "Move the media stack to lime?"), "Move the media stack to lime?"
			},
			result: func(card string) string {
				return `{"reply":"Moved.","answers":[{"card":"` + card + `","labels":["Move it"],"quote":"Move the media stack to lime"}]}`
			},
			want: "Not answered: only you can give this answer: tap it on the Queue",
		},
		{
			name:    "ApproveOnATaskAnAgentAdded",
			message: "Start the task the agent added",
			ask:     delegation,
			result: func(card string) string {
				return `{"reply":"Started.","answers":[{"card":"` + card + `","labels":["Approve"],"quote":"Start the task the agent added"}]}`
			},
			want: "Not answered: only you can give this answer: tap it on the Queue",
		},
		{
			name:    "AddTaskOnAProposal",
			message: "Add the proposal about canceling",
			ask: func(t *testing.T, turns, _ <-chan turn) (site, string, string, string) {
				repo := repository(t)
				started, cookie, review := evaluating(t, turns, t.TempDir(), t.TempDir(), repo)
				review.print <- typed(`{"report":"Tasks are canceled early.","proposals":[` +
					`{"text":"Say in the worker rules that a task can be canceled","dir":"` + repo + `"}]}`)
				const shows = "Say in the worker rules that a task can be canceled"
				return started, cookie, waitForCard(t, started, cookie, shows), shows
			},
			result: func(card string) string {
				return `{"reply":"Added.","answers":[{"card":"` + card + `","labels":["Add task"],"quote":"Add the proposal about canceling"}]}`
			},
			want: "Not answered: only you can give this answer: tap it on the Queue",
		},
		{
			name:    "MoreBudgetForATaskThatUsedItsOwn",
			message: "Give the greeting task $2 more",
			kinds:   []string{clarifyAsk},
			ask: func(t *testing.T, turns, reads <-chan turn) (site, string, string, string) {
				started := start(t, t.TempDir(), t.TempDir())
				cookie := pair(t, started)
				id := assign(t, started, cookie, greetingTask, repository(t))
				next(t, reads).print <- typed(`{"questions":[],"budget":2}`)
				// The first run costs $2: the whole budget.
				week := time.Now().Add(72 * time.Hour).Truncate(time.Second).UTC()
				begin(t, turns, id).print <- limits(0.2, week) + "\n" + limits(0.22, week) + "\n" + costing(greetingAsk, "2")
				asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
				require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)
				const shows = "Add to this task&#39;s budget?"
				return started, cookie, waitForCard(t, started, cookie, shows), shows
			},
			result: func(card string) string {
				return `{"reply":"Added.","answers":[{"card":"` + card + `","labels":["Add $2"],"quote":"Give the greeting task $2 more"}]}`
			},
			want: "Not answered: only you can give this answer: tap it on the Queue",
		},
		{
			name:    "CloseTaskOnACard",
			message: "Close the greeting task",
			ask:     question,
			result: func(card string) string {
				return `{"reply":"Closed.","answers":[{"card":"` + card + `","labels":["Close task"],"quote":"Close the greeting task"}]}`
			},
			want: "Not answered: to close a task, cancel it by its number",
		},
		{
			name:    "CancelOnATaskAnAgentAdded",
			message: "Drop the task the agent added",
			ask:     delegation,
			result: func(card string) string {
				return `{"reply":"Dropped.","answers":[{"card":"` + card + `","labels":["Cancel"],"quote":"Drop the task the agent added"}]}`
			},
			want: "Not answered: to close a task, cancel it by its number",
		},
		{
			name:    "AnswerInWordsThatNameAnotherTask",
			message: "End #2 with a period",
			ask:     question,
			result: func(card string) string {
				return `{"reply":"Answered.","answers":[{"card":"` + card + `","labels":["Period"],"quote":"End #2 with a period"}]}`
			},
			want: "Not answered: \"End #2 with a period\" does not name #1",
		},
		{
			name:    "CancelInWordsThatAreNotTheUsers",
			message: "Hold the greeting task for now",
			ask:     question,
			result: func(string) string {
				return `{"reply":"Canceled.","cancels":[{"task":1,"quote":"Cancel the greeting task"}]}`
			},
			want: "Not canceled: \"Cancel the greeting task\" is not in your message",
		},
		{
			name:    "CancelOfNoTask",
			message: "Cancel task nine",
			ask:     question,
			result: func(string) string {
				return `{"reply":"Canceled.","cancels":[{"task":9,"quote":"Cancel task nine"}]}`
			},
			want: "Not canceled: no task has the number 9",
		},
		{
			name:    "CancelInWordsThatNameAnotherTask",
			message: "Cancel #2",
			ask:     question,
			result: func(string) string {
				return `{"reply":"Canceled.","cancels":[{"task":1,"quote":"Cancel #2"}]}`
			},
			want: "Not canceled: \"Cancel #2\" does not name #1",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns, reads := fakes(t, test.kinds...)
			started, cookie, asked, shows := test.ask(t, turns, reads)

			sent := say(started, cookie, uuid.New().String(), test.message)
			next(t, turns).print <- typed(test.result(asked))
			require.Equal(t, http.StatusSeeOther, await(t, sent).status)

			// The reply says what was not done, and the card, with its task, waits on the user as before.
			assert.Contains(t, page(started, cookie, "/chat").body, html.EscapeString(test.want))
			assert.Equal(t, asked, card(page(started, cookie, "/").body, shows))
		})
	}
}

// question starts hq with a task whose worker asks which mark ends the greeting. It returns hq, the device's cookie,
// the card and the card's question.
func question(t *testing.T, turns, _ <-chan turn) (site, string, string, string) {
	t.Helper()
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, greeting, repository(t))).print <- typed(askResult)
	const shows = "Which mark should the greeting end with?"
	return started, cookie, waitForCard(t, started, cookie, shows), shows
}

// delegation starts hq with a task an agent added, which waits for the user's approval. It returns hq, the device's
// cookie, the approval's card and the card's text.
func delegation(t *testing.T, _, _ <-chan turn) (site, string, string, string) {
	t.Helper()
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo)
	cookie := pair(t, started)
	delegated(t, started, greeting, repo)
	const shows = "An agent added this task."
	return started, cookie, waitForCard(t, started, cookie, shows), shows
}

func TestConversationKeepsOneSessionUntilItIsCleared(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	first, second, third := uuid.New().String(), uuid.New().String(), uuid.New().String()

	sent := say(started, cookie, first, "What is open?")
	opened := next(t, turns)
	assert.Contains(t, opened.flags, "--session-id\n"+first+"\n")
	opened.print <- typed(`{"reply":"Nothing is open.","tasks":[]}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)

	// A session the runner no longer has is started again under the same name, with the conversation so far.
	sent = say(started, cookie, second, "And what closed today?")
	resumed := next(t, turns)
	assert.Contains(t, resumed.flags, "--resume\n"+first+"\n")
	resumed.print <- "exit:1\nNo conversation found with session ID: " + first
	again := next(t, turns)
	assert.Contains(t, again.flags, "--session-id\n"+first+"\n")
	assert.Contains(t, again.stdin, "Conversation so far:\nUser: What is open?\nYou: Nothing is open.\n\nMessage from the user:\nAnd what closed today?\n")
	again.print <- typed(`{"reply":"Nothing closed today.","tasks":[]}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)

	// A clear starts the next conversation, and its session.
	last := regexp.MustCompile(`name="clear" value="([^"]+)"`).FindStringSubmatch(page(started, cookie, "/chat").body)
	require.Len(t, last, 2)
	cleared := request(context.Background(), http.MethodPost, started.url+"/chat", "Cookie", cookie, url.Values{"clear": {last[1]}}.Encode())
	require.Equal(t, http.StatusSeeOther, cleared.status)
	sent = say(started, cookie, third, "What is open now?")
	fresh := next(t, turns)
	assert.Contains(t, fresh.flags, "--session-id\n"+third+"\n")
	fresh.print <- typed(`{"reply":"Still nothing.","tasks":[]}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	assert.Empty(t, turns)
}

func TestMessageLeftWaitingByAStopIsAnsweredAtTheNextStart(t *testing.T) {
	turns := agents(t)
	store, home := t.TempDir(), t.TempDir()
	started := start(t, store, home)
	cookie := pair(t, started)
	message := uuid.New().String()

	posted := request(context.Background(), http.MethodPost, started.url+"/chat", "Cookie", cookie, url.Values{"id": {message}, "message": {"What is open?"}}.Encode())
	require.Equal(t, http.StatusSeeOther, posted.status)
	cut := next(t, turns)
	require.Equal(t, 0, started.stop())
	stopped(t, cut)

	// The stop stored no reply, so the next start runs the turn again.
	again := start(t, store, home)
	rerun := next(t, turns)
	assert.Contains(t, rerun.stdin, "Message from the user:\nWhat is open?\n")
	rerun.print <- typed(`{"reply":"Nothing is open.","tasks":[]}`)
	require.Eventually(t, func() bool {
		return strings.Contains(page(again, cookie, "/chat").body, `<p class="reply">Nothing is open.</p>`)
	}, patience, tick)
	assert.Empty(t, turns)
}

func TestMessageAnsweredAgainAddsItsTaskOnce(t *testing.T) {
	turns := agents(t)
	store, home, repo := t.TempDir(), t.TempDir(), repository(t)
	started := start(t, store, home)
	cookie := pair(t, started)
	// A task closed in the directory lets the orchestrator add tasks there.
	first := assign(t, started, cookie, greeting, repo)
	worker := begin(t, turns, first)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, first).status)
	stopped(t, worker)

	// The turn adds its task, which starts in 2099, but its reply cannot be stored: the message waits for one.
	message := uuid.New().String()
	posted := request(context.Background(), http.MethodPost, started.url+"/chat", "Cookie", cookie, url.Values{"id": {message}, "message": {"Add a task to greet in French"}}.Encode())
	require.Equal(t, http.StatusSeeOther, posted.status)
	orchestrator := next(t, turns)
	chat := filepath.Join(store, "chat")
	require.NoError(t, os.Chmod(chat, 0o500))
	t.Cleanup(func() { _ = os.Chmod(chat, 0o700) })
	orchestrator.print <- typed(`{"reply":"Added.","tasks":[{"text":"Greet in French","dir":"` + repo + `",` +
		`"start":"2099-01-01T00:00:00Z","budget":1,"quote":"Add a task to greet in French"}]}`)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<pre>Greet in French</pre>")
	}, patience, tick)
	require.Equal(t, 0, started.stop())
	require.NoError(t, os.Chmod(chat, 0o700))

	// The next start answers the message again, in the session the first turn made, and does not add the task twice,
	// though it words it anew.
	again := start(t, store, home)
	rerun := next(t, turns)
	assert.Contains(t, rerun.stdin, "Message from the user:\nAdd a task to greet in French\n")
	assert.Contains(t, rerun.flags, "--session-id\n"+message+"\n")
	rerun.print <- "exit:1\nError: Session ID " + message + " is already in use."
	resumed := next(t, turns)
	assert.Contains(t, resumed.flags, "--resume\n"+message+"\n")
	resumed.print <- typed(`{"reply":"Added.","tasks":[{"text":"Add a French greeting","dir":"` + repo + `",` +
		`"start":"2099-01-01T00:00:00Z","budget":1,"quote":"Add a task to greet in French"}]}`)
	require.Eventually(t, func() bool {
		return strings.Contains(page(again, cookie, "/chat").body, `<p class="reply">Added.</p>`)
	}, patience, tick)
	// The task the first turn added stands, in its words.
	tasks := page(again, cookie, "/tasks").body
	assert.Equal(t, 1, strings.Count(tasks, "<pre>Greet in French</pre>"))
	assert.NotContains(t, tasks, "Add a French greeting")
	assert.NotContains(t, page(again, cookie, "/chat").body, "Not added")
	assert.Empty(t, turns)
}

func TestResentFormsActOnce(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	task, message := uuid.New().String(), uuid.New().String()
	form := url.Values{"id": {task}, "text": {greeting}, "dir": {repo}}.Encode()

	require.Equal(t, http.StatusSeeOther, request(context.Background(), http.MethodPost, started.url+"/tasks", "Cookie", cookie, form).status)
	require.Equal(t, http.StatusSeeOther, request(context.Background(), http.MethodPost, started.url+"/tasks", "Cookie", cookie, form).status)

	assert.Equal(t, 1, strings.Count(page(started, cookie, "/tasks").body, "<pre>"+greeting+"</pre>"))
	begin(t, turns, task).print <- typed(doneResult)
	waitForCard(t, started, cookie, "go test passes")
	assert.Empty(t, turns)

	// A message sent again while its turn is running starts no second turn.
	sent := say(started, cookie, message, "What is open?")
	orchestrator := next(t, turns)
	resent := request(context.Background(), http.MethodPost, started.url+"/chat", "Cookie", cookie, url.Values{"id": {message}, "message": {"What is open?"}}.Encode())
	require.NoError(t, resent.err)
	require.Equal(t, http.StatusSeeOther, resent.status)
	assert.Empty(t, turns)
	orchestrator.print <- typed(`{"reply":"One task is open.","tasks":[]}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	assert.Equal(t, 1, strings.Count(page(started, cookie, "/chat").body, "What is open?"))

	// A stale page sends its old ids with new text: that is refused out loud, not dropped.
	stale := request(context.Background(), http.MethodPost, started.url+"/tasks", "Cookie", cookie, url.Values{"id": {task}, "text": {"Greet in French"}, "dir": {repo}}.Encode())
	assert.Equal(t, http.StatusConflict, stale.status)
	assert.Contains(t, stale.body, "reload the page")
	assert.Equal(t, http.StatusConflict, await(t, say(started, cookie, message, "Cancel everything")).status)
	assert.NotContains(t, page(started, cookie, "/tasks").body, "Greet in French")
	assert.NotContains(t, page(started, cookie, "/chat").body, "Cancel everything")
	assert.Empty(t, turns)
}

func TestTaskOnAnotherMachineIsRefusedWhenItsRepositoryCannotBeFound(t *testing.T) {
	turns := agents(t)
	repo, plain, fresh, address := repository(t), t.TempDir(), uuid.New().String(), temporal(t)
	started := start(t, t.TempDir(), t.TempDir(), "-temporal", address)
	runner(t, address, "lime")
	cookie := pair(t, started)

	for _, test := range []struct {
		name    string
		form    url.Values
		wantErr string
	}{
		{name: "a machine with no runner", form: url.Values{"id": {fresh}, "text": {greeting}, "dir": {repo}, "machine": {"ripper"}}, wantErr: "no runner on ripper took the command. Start hq's runner there, as Tasks on another machine in hq's README says"},
		{name: "a directory that is not a repository there", form: url.Values{"id": {fresh}, "text": {greeting}, "dir": {plain}, "machine": {"lime"}}, wantErr: " is not the full path of a git repository on lime. Clone it there first, then give that folder, such as /home/you/project. What went wrong: git: exit status 128"},
		{name: "a directory given by a relative path", form: url.Values{"id": {fresh}, "text": {greeting}, "dir": {"."}, "machine": {"lime"}}, wantErr: " is not the full path of a git repository on lime. Clone it there first, then give that folder, such as /home/you/project"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := request(context.Background(), http.MethodPost, started.url+"/tasks", "Cookie", cookie, test.form.Encode())
			require.NoError(t, got.err)
			assert.Equal(t, http.StatusBadRequest, got.status)
			assert.Contains(t, got.body, test.wantErr)
		})
	}
	assert.Contains(t, page(started, cookie, "/tasks").body, "No open tasks.")
	assert.Empty(t, turns)
}

func TestTaskAndMessageFormsAreValidated(t *testing.T) {
	turns := agents(t)
	repo, plain, fresh := repository(t), t.TempDir(), uuid.New().String()
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	for _, test := range []struct {
		name    string
		path    string
		form    url.Values
		wantErr string
	}{
		{name: "a task with no text", path: "/tasks", form: url.Values{"id": {fresh}, "text": {" "}, "dir": {repo}}, wantErr: "the task is empty"},
		{name: "a task in a directory that is not a repository", path: "/tasks", form: url.Values{"id": {fresh}, "text": {greeting}, "dir": {plain}}, wantErr: cloneFirst},
		{name: "a task in a directory given by a relative path", path: "/tasks", form: url.Values{"id": {fresh}, "text": {greeting}, "dir": {"."}}, wantErr: cloneFirst},
		{name: "a task in a repository given by its address", path: "/tasks", form: url.Values{"id": {fresh}, "text": {greeting}, "dir": {"git@github.com:me/shop.git"}}, wantErr: cloneFirst},
		{name: "a task in a directory under a tilde", path: "/tasks", form: url.Values{"id": {fresh}, "text": {greeting}, "dir": {"~/shop"}}, wantErr: cloneFirst},
		{name: "a task on another machine with no temporal to reach it", path: "/tasks", form: url.Values{"id": {fresh}, "text": {greeting}, "dir": {repo}, "machine": {"lime"}}, wantErr: "hq is not set up to run work on other machines, so it cannot reach lime. To set it up, follow Tasks on another machine in hq's README"},
		{name: "a task with no directory", path: "/tasks", form: url.Values{"id": {fresh}, "text": {greeting}}, wantErr: cloneFirst},
		{name: "a task whose id is not a UUID", path: "/tasks", form: url.Values{"id": {"../asks/x"}, "text": {greeting}, "dir": {repo}}, wantErr: "bad task id"},
		{name: "a cancel for a task that does not exist", path: "/tasks", form: url.Values{"cancel": {fresh}}, wantErr: fresh},
		{name: "a cancel whose id is a path", path: "/tasks", form: url.Values{"cancel": {"../asks/x"}}, wantErr: "bad id"},
		{name: "a message with no text", path: "/chat", form: url.Values{"id": {fresh}, "message": {" "}}, wantErr: "the message is empty. Type what you need from the orchestrator"},
		{name: "a message whose id is not a UUID", path: "/chat", form: url.Values{"id": {"../asks/x"}, "message": {"What is open?"}}, wantErr: "hq could not tell which message this is. Reload the page and send it again"},
		{name: "a clear for a message that does not exist", path: "/chat", form: url.Values{"clear": {fresh}}, wantErr: fresh},
		{name: "a clear whose id is a path", path: "/chat", form: url.Values{"clear": {"../asks/x"}}, wantErr: "bad id"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := request(context.Background(), http.MethodPost, started.url+test.path, "Cookie", cookie, test.form.Encode())
			require.NoError(t, got.err)
			assert.Equal(t, http.StatusBadRequest, got.status)
			assert.Contains(t, got.body, test.wantErr)
		})
	}
	assert.Contains(t, page(started, cookie, "/tasks").body, "No open tasks.")
	assert.Contains(t, page(started, cookie, "/chat").body, "No messages yet.")
	assert.Empty(t, turns)
}

func TestAFormTooLongToTakeIsRefusedInPlainWords(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	// Two million characters is past the limit of about a million that a person is told.
	long := "text=" + strings.Repeat("a", 2_000_000)

	for _, test := range []struct {
		name       string
		path       string
		body       string
		wantStatus int
	}{
		{name: "an answer to a card that is too long", path: "/answer", body: long, wantStatus: http.StatusRequestEntityTooLarge},
		{name: "principles that are too long", path: "/principles", body: long, wantStatus: http.StatusRequestEntityTooLarge},
		{name: "a task that is too long", path: "/tasks", body: long, wantStatus: http.StatusRequestEntityTooLarge},
		{name: "budgets that are too long", path: "/workers", body: long, wantStatus: http.StatusRequestEntityTooLarge},
		{name: "a chat message that is too long", path: "/chat", body: long, wantStatus: http.StatusRequestEntityTooLarge},
		{name: "an answer to a card that cannot be read", path: "/answer", body: "text=%zz", wantStatus: http.StatusBadRequest},
		{name: "principles that cannot be read", path: "/principles", body: "text=%zz", wantStatus: http.StatusBadRequest},
		{name: "a task that cannot be read", path: "/tasks", body: "text=%zz", wantStatus: http.StatusBadRequest},
		{name: "budgets that cannot be read", path: "/workers", body: "text=%zz", wantStatus: http.StatusBadRequest},
		{name: "a chat message that cannot be read", path: "/chat", body: "text=%zz", wantStatus: http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := request(context.Background(), http.MethodPost, started.url+test.path, "Cookie", cookie, test.body)
			require.NoError(t, got.err)
			assert.Equal(t, test.wantStatus, got.status)
		})
	}
	assert.Empty(t, turns)
}

func TestTasksPageOffersTheDirectoriesAlreadyUsed(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	first := page(started, cookie, "/tasks").body
	assert.NotContains(t, first, "<option")

	id := assign(t, started, cookie, greeting, repo+"/")
	worker := next(t, turns)

	assert.Contains(t, page(started, cookie, "/tasks").body, `<option value="`+repo+`">`)
	// Each load of the page carries a new id for its forms.
	_, rest, _ := strings.Cut(first, `name="id" value="`)
	fresh, _, _ := strings.Cut(rest, `"`)
	_, err := uuid.Parse(fresh)
	require.NoError(t, err)
	assert.NotContains(t, page(started, cookie, "/tasks").body, fresh)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)
	stopped(t, worker)
}

func TestTasksPageOffersTheRepositoriesHqWasStartedWith(t *testing.T) {
	turns := agents(t)
	given := repository(t)
	started := start(t, t.TempDir(), t.TempDir(), "-repo", given+"/")
	cookie := pair(t, started)
	assert.Contains(t, page(started, cookie, "/tasks").body, `<label for="dir">Repository</label>
    <select id="dir" name="dir"><option value="`+given+`">`)

	id := assign(t, started, cookie, greeting, given)
	worker := next(t, turns)

	// A repository both given and used is offered once.
	assert.Equal(t, 1, strings.Count(page(started, cookie, "/tasks").body, `<option value="`+given+`">`))
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)
	stopped(t, worker)
}

func TestTasksPagePicksARepositoryFromAListOrTakesAnother(t *testing.T) {
	turns := agents(t)
	picked, typed := repository(t), repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	// With no task yet there is nothing to pick, so the repository is typed, and the box says in words what it takes.
	// Without -temporal there is no other machine to name.
	first := page(started, cookie, "/tasks").body
	assert.Contains(t, first, `<label for="dir">Repository</label>
    <input id="dir" name="dir" required aria-label="Repository: its folder, or owner/name on GitHub" placeholder="Folder, or GitHub owner/name"`)
	assert.NotContains(t, first, `name="machine"`)
	begin(t, turns, assign(t, started, cookie, "First task", picked))

	tasks := page(started, cookie, "/tasks").body
	assert.Contains(t, tasks, `<label for="dir">Repository</label>
    <select id="dir" name="dir"><option value="`+picked+`">`+filepath.Base(picked)+`</option><option value="(another)">Another repository…</option></select>`)
	assert.Contains(t, tasks, `<input name="otherdir" aria-label="Another repository: folder, or GitHub owner/name" placeholder="Folder, or GitHub owner/name"`)
	// The box beside the list is read only when the list's last choice is picked.
	ignored := request(context.Background(), http.MethodPost, started.url+"/tasks", "Cookie", cookie, url.Values{"id": {uuid.New().String()}, "text": {"Second task"}, "dir": {picked}, "otherdir": {"/not/a/repository"}}.Encode())
	require.Equal(t, http.StatusSeeOther, ignored.status)
	added := request(context.Background(), http.MethodPost, started.url+"/tasks", "Cookie", cookie, url.Values{"id": {uuid.New().String()}, "text": {"Third task"}, "dir": {"(another)"}, "otherdir": {typed}}.Encode())
	require.Equal(t, http.StatusSeeOther, added.status)
	assert.Contains(t, page(started, cookie, "/tasks").body, `<label for="dir">Repository</label>
    <select id="dir" name="dir"><option value="`+picked+`">`+filepath.Base(picked)+`</option><option value="`+typed+`">`+filepath.Base(typed)+`</option><option value="(another)">Another repository…</option></select>`)
}

func TestTasksPageOffersTheGitHubRepositoriesItsLoginWorksInAndClonesOneWhenPicked(t *testing.T) {
	turns := agents(t)
	source, bin, store := repository(t), t.TempDir(), t.TempDir()
	// The fake gh's login owns acme/greet and factory/shop, its fork of acme/shop, which it is a collaborator on. It lists
	// them by affiliation with whether each is a fork, as GitHub does, clones from source and logs to gh.calls.
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\n"+
		`echo "$*" >> "$0.calls"`+"\n"+
		`case "$1 $2" in`+"\n"+
		`"api --cache") case "$*" in *affiliation=*owner*) printf 'acme/greet false\nfactory/shop true\n' ;; esac`+"\n"+
		`  case "$*" in *affiliation=*collaborator*) echo acme/shop false ;; esac ;;`+"\n"+
		`"repo clone") git clone -q `+source+` "$4" ;;`+"\n"+
		"esac\n"), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	// With no task yet, the list holds the repositories on GitHub alone, less the fork, which holds work hq pushes.
	assert.Contains(t, page(started, cookie, "/tasks").body, `<label for="dir">Repository</label>
    <select id="dir" name="dir"><optgroup label="On GitHub"><option value="acme/greet">acme/greet</option><option value="acme/shop">acme/shop</option></optgroup><option value="(another)">Another repository…</option></select>`)

	clone := filepath.Join(store, "repos", "acme", "greet")
	first := assign(t, started, cookie, "First task", "acme/greet")
	begin(t, turns, first)
	require.NoError(t, exec.Command("git", "-C", clone, "rev-parse", "--git-dir").Run())
	// Once cloned, the repository is listed by its folder's name, and picking it again uses that folder.
	assert.Contains(t, page(started, cookie, "/tasks").body, `<label for="dir">Repository</label>
    <select id="dir" name="dir"><option value="`+clone+`">greet</option><optgroup label="On GitHub"><option value="acme/shop">acme/shop</option></optgroup>`)
	second := assign(t, started, cookie, "Second task", "acme/greet")
	begin(t, turns, second)
	made, err := os.ReadFile(filepath.Join(bin, "gh.calls"))
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(made), "repo clone acme/greet "+clone+"\n"))

	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, first).status)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, second).status)
}

func TestTasksPageSaysWhyAGitHubRepositoryCannotBeCloned(t *testing.T) {
	for _, test := range []struct {
		name, machine, reason string
	}{
		{"OnThisMachine", "", "hq could not clone acme/nothing from GitHub. Check its name, and that hq's GitHub login can read it. "},
		{"OnAnotherMachine", "lime", "hq could not clone acme/nothing from GitHub on lime. " +
			"Check its name, and that the GitHub login there can read it. "},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			bin := t.TempDir()
			// The fake gh finds no such repository, as GitHub answers for a name it does not know.
			require.NoError(t, os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\n"+
				`case "$1 $2" in`+"\n"+
				`"repo clone") echo "GraphQL: Could not resolve to a Repository with the name 'acme/nothing'." >&2; exit 1 ;;`+"\n"+
				"esac\n"), 0o700))
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			form := url.Values{"id": {uuid.New().String()}, "text": {"First task"}, "dir": {"(another)"}, "otherdir": {"acme/nothing"}}
			var flags []string
			address := ""
			if test.machine != "" {
				address = temporal(t)
				flags = []string{"-temporal", address}
				form.Set("machine", test.machine)
			}
			started := start(t, t.TempDir(), t.TempDir(), flags...)
			if test.machine != "" {
				runner(t, address, test.machine)
			}
			cookie := pair(t, started)

			got := request(context.Background(), http.MethodPost, started.url+"/tasks", "Cookie", cookie, form.Encode())

			require.Equal(t, http.StatusBadRequest, got.status)
			assert.Contains(t, got.body, test.reason)
			assert.NotContains(t, page(started, cookie, "/tasks").body, "<span>#1</span>")
			assert.Empty(t, turns)
		})
	}
}

func TestRepositoryInTwoFoldersIsNamedOnce(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	// Two folders hold clones of one GitHub repository, and a task has run in each, the newer folder's last.
	older, newer := repository(t), repository(t)
	origin(t, older, "https://github.com/acme/greet")
	origin(t, newer, "https://github.com/acme/greet")
	first := assign(t, started, cookie, "First task", older)
	begin(t, turns, first)
	second := assign(t, started, cookie, "Second task", newer)
	begin(t, turns, second)

	// The task form and the budgets offer the repository once, as the folder its latest task used.
	tasks := page(started, cookie, "/tasks").body
	assert.Equal(t, 1, strings.Count(tasks, ">acme/greet</option>"))
	assert.Contains(t, tasks, `<option value="`+newer+`">acme/greet</option>`)
	workers := page(started, cookie, "/workers").body
	assert.Equal(t, 1, strings.Count(workers, `<input type="hidden" name="dir"`))
	assert.Contains(t, workers, `<label><span>acme/greet</span><input type="hidden" name="dir" value="`+newer+`">`)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, first).status)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, second).status)
}

func TestTasksPageClonesAGitHubRepositoryOnceInTheHomeOfAnotherMachine(t *testing.T) {
	turns := agents(t)
	source, bin, store, home, address := repository(t), t.TempDir(), t.TempDir(), t.TempDir(), temporal(t)
	// The fake gh clones any repository from source, writing each call's arguments to gh.calls.
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\n"+
		`echo "$*" >> "$0.calls"`+"\n"+
		`case "$1 $2" in`+"\n"+
		`"repo clone") git clone -q `+source+` "$4" ;;`+"\n"+
		"esac\n"), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	started := start(t, store, home, "-temporal", address)
	runner(t, address, "lime")
	cookie := pair(t, started)

	clone := filepath.Join(home, "acme", "shop")
	first := delegate(t, started, cookie, "First task", "acme/shop", "lime")
	assert.Equal(t, filepath.Join(clone+".hq", first), begin(t, turns, first).dir)
	// hq's own clone of the repository names it too, and the clone on lime is used again.
	second := delegate(t, started, cookie, "Second task", filepath.Join(store, "repos", "acme", "shop"), "lime")
	assert.Equal(t, filepath.Join(clone+".hq", second), begin(t, turns, second).dir)
	made, err := os.ReadFile(filepath.Join(bin, "gh.calls"))
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(made), "repo clone acme/shop acme/shop\n"))
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, first).status)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, second).status)
}

func TestTasksPagePicksAMachineFromAListOrTakesAnother(t *testing.T) {
	turns := agents(t)
	repo, address := repository(t), temporal(t)
	started := start(t, t.TempDir(), t.TempDir(), "-temporal", address)
	runner(t, address, "lime")
	cookie := pair(t, started)
	// No task has named a machine yet, so its name is typed.
	assert.Contains(t, page(started, cookie, "/tasks").body, `<label for="machine">Machine</label>
    <input id="machine" name="machine" placeholder="If not this one"`)
	first := delegate(t, started, cookie, "First task", repo, "lime")
	begin(t, turns, first)

	tasks := page(started, cookie, "/tasks").body
	assert.Contains(t, tasks, `<label for="machine">Machine</label>
    <select id="machine" name="machine"><option value="">This machine</option><option value="lime">lime</option><option value="(another)">Another machine…</option></select>`)
	assert.Contains(t, tasks, `<input name="othermachine"`)
	// A name typed in the box beside the list is used once the list's last choice is picked.
	second := uuid.New().String()
	added := request(context.Background(), http.MethodPost, started.url+"/tasks", "Cookie", cookie, url.Values{"id": {second}, "text": {"Second task"}, "dir": {repo}, "machine": {"(another)"}, "othermachine": {"lime"}}.Encode())
	require.Equal(t, http.StatusSeeOther, added.status)
	assert.Equal(t, filepath.Join(repo+".hq", second), begin(t, turns, second).dir)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, first).status)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, second).status)
}

func TestOrchestratorSetsTheOrderOfTheOpenTasks(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	running := begin(t, turns, assign(t, started, cookie, "First task", repo))
	begin(t, turns, assign(t, started, cookie, "Second task", repo))
	begin(t, turns, assign(t, started, cookie, "Third task", repo))
	fourth := assign(t, started, cookie, "Fourth task", repo)
	// Each task added beside an open one is held until an ordering turn lets it run. Those turns answer before the message is sent.
	begin(t, turns, fourth)
	tasks := page(started, cookie, "/tasks").body
	assert.Less(t, strings.Index(tasks, "<pre>Third task</pre>"), strings.Index(tasks, "<pre>Fourth task</pre>"))
	// The form for a new task leads the page, and the open tasks follow it.
	assert.Less(t, strings.Index(tasks, `<label for="task">What you want</label>`), strings.Index(tasks, "<pre>"))

	sent := say(started, cookie, uuid.New().String(), "The fourth task is urgent")
	orchestrator := next(t, turns)
	assert.Contains(t, orchestrator.stdin, "Open tasks, the next to get a free worker first:\n#1 open, in "+repo+": First task\n#2 open, in "+repo+": Second task\n#3 open, in "+repo+": Third task\n#4 open, in "+repo+": Fourth task\n")
	// A number that names no task, and one given twice, are passed over.
	orchestrator.print <- typed(`{"reply":"The fourth task goes first.","tasks":[],"order":[4,9,4],"principle":false}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)

	tasks = page(started, cookie, "/tasks").body
	assert.Less(t, strings.Index(tasks, "<pre>Fourth task</pre>"), strings.Index(tasks, "<pre>First task</pre>"))
	assert.Less(t, strings.Index(tasks, "<pre>Second task</pre>"), strings.Index(tasks, "<pre>Third task</pre>"))
	running.print <- typed(askResult)
	waitForCard(t, started, cookie, "Task: First task")

	// The next message shows the orchestrator the order it gave.
	later := say(started, cookie, uuid.New().String(), "What runs next?")
	second := next(t, turns)
	assert.Contains(t, second.stdin, "\n#4 open, in "+repo+": Fourth task\n#1 open, waiting on the user, in "+repo+": First task\n")
	second.print <- typed(`{"reply":"The third task.","tasks":[],"order":[],"principle":false}`)
	require.Equal(t, http.StatusSeeOther, await(t, later).status)
	// An empty order keeps the one given before.
	assert.Less(t, strings.Index(page(started, cookie, "/tasks").body, "<pre>Fourth task</pre>"), strings.Index(page(started, cookie, "/tasks").body, "<pre>First task</pre>"))
	// A task that closes leaves the order: the ones behind it move up a number.
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, fourth).status)
	last := say(started, cookie, uuid.New().String(), "And now?")
	final := next(t, turns)
	assert.Contains(t, final.stdin, "first:\n#1 open, waiting on the user, in "+repo+": First task\n#2 open, in "+repo+": Second task\n#3 open, in "+repo+": Third task\nA task you add takes the number 5, and each one after it the next.\n\nClosed tasks:\n- closed (cancel), in "+repo+": Fourth task\n")
	final.print <- typed(`{"reply":"The third task.","tasks":[],"order":[],"principle":false}`)
	require.Equal(t, http.StatusSeeOther, await(t, last).status)
}

func TestTaskAddedInAMessageGetsAWorkerAtOnce(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, "First task", repo))
	begin(t, turns, assign(t, started, cookie, "Second task", repo))
	begin(t, turns, assign(t, started, cookie, "Third task", repo))

	sent := say(started, cookie, uuid.New().String(), "Greet in French, before anything that waits")
	// Each task the turn adds takes the next number after the three it was shown, one that is refused included.
	next(t, turns).print <- typed(`{"reply":"Added, and it goes next.","tasks":[{"text":"Fix the build","dir":"/nowhere","quote":"Greet in French"},{"text":"Greet in French","dir":"` + repo + `","quote":"Greet in French"}],"order":[5],"principle":false}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	assert.Contains(t, page(started, cookie, "/chat").body, "Not added: no task has used")

	// It runs beside the three that are still working.
	resumed := next(t, turns)
	require.Contains(t, resumed.flags, "--resume\n")
	resumed.print <- ""
	assert.Equal(t, "Greet in French", next(t, turns).stdin)
}

func TestWorkersCardsQueueInTheOrchestratorsOrder(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, "First task", repo)).print <- typed(doneResult)
	waitForCard(t, started, cookie, "Task: First task")
	begin(t, turns, assign(t, started, cookie, "Second task", repo)).print <- typed(doneResult)
	waitForCard(t, started, cookie, "Task: Second task")
	queue := page(started, cookie, "/").body
	assert.Less(t, strings.Index(queue, "Task: First task"), strings.Index(queue, "Task: Second task"))

	sent := say(started, cookie, uuid.New().String(), "Review the second task first")
	next(t, turns).print <- typed(`{"reply":"The second task leads.","tasks":[],"order":[2,1],"principle":false}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)

	queue = page(started, cookie, "/").body
	assert.Less(t, strings.Index(queue, "Task: Second task"), strings.Index(queue, "Task: First task"))
}

func TestMessageThatStatesAPrincipleIsKeptWordForWord(t *testing.T) {
	const rule = "Never add a dependency\nfor a few lines of code."
	turns := agents(t)
	store := t.TempDir()
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	message := uuid.New().String()

	sent := say(started, cookie, message, rule)
	first := next(t, turns)
	assert.True(t, strings.HasPrefix(first.stdin, "Principles the user has stated:\n\nDirectories you may add tasks in:\n"))
	first.print <- typed(`{"reply":"Kept as a principle.","tasks":[],"order":[],"principle":true}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)

	stored, err := os.ReadFile(filepath.Join(store, "chat", message+".md"))
	require.NoError(t, err)
	assert.Contains(t, string(stored), "kind: principle\n")
	assert.True(t, strings.HasSuffix(string(stored), "---\n\n"+rule+"\n"))
	// The Principles page shows it under a heading that says what it is, with the day it was kept, as "Dec 24, 2026".
	assert.Regexp(t, `<header><span>Kept as a principle</span> <time>[A-Z][a-z]{2} [0-9]{1,2}, [0-9]{4}</time></header>\n  <pre>`+regexp.QuoteMeta(rule)+`</pre>`,
		page(started, cookie, "/principles").body)
	assert.Contains(t, page(started, cookie, "/chat").body, `<p class="reply">Kept as a principle.</p>`)
	// Every later turn of the orchestrator reads it, on one line.
	later := say(started, cookie, uuid.New().String(), "What do you go by?")
	second := next(t, turns)
	assert.True(t, strings.HasPrefix(second.stdin, "Principles the user has stated:\n- Never add a dependency for a few lines of code.\n\nDirectories you may add tasks in:\n"))
	second.print <- typed(`{"reply":"No dependency for a few lines.","tasks":[],"order":[],"principle":false}`)
	require.Equal(t, http.StatusSeeOther, await(t, later).status)
	assert.Equal(t, 1, strings.Count(page(started, cookie, "/principles").body, "<pre>"))
}

func TestClearedConversationLeavesThePageAndThePromptAndKeepsItsPrinciples(t *testing.T) {
	const rule = "Never add a dependency for a few lines of code."
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	assert.NotContains(t, page(started, cookie, "/chat").body, `name="clear"`)
	stated := say(started, cookie, uuid.New().String(), rule)
	next(t, turns).print <- typed(kept)
	require.Equal(t, http.StatusSeeOther, await(t, stated).status)
	last := uuid.New().String()
	asked := say(started, cookie, last, "What is open?")
	next(t, turns).print <- typed(noted)
	require.Equal(t, http.StatusSeeOther, await(t, asked).status)
	// Clearing sits apart from the box, and asks once more before it acts.
	assert.Contains(t, page(started, cookie, "/chat").body, `<details class="end">
  <summary>Clear the conversation</summary>
  <form method="post" action="/chat"><p>The messages leave this page and the orchestrator's view. A principle stated in them is still kept.</p>`+
		`<button name="clear" value="`+last+`" class="stop">Clear the conversation</button></form>`)

	clear := url.Values{"clear": {last}}.Encode()
	require.Equal(t, http.StatusSeeOther, request(context.Background(), http.MethodPost, started.url+"/chat", "Cookie", cookie, clear).status)
	chat := page(started, cookie, "/chat").body
	assert.Contains(t, chat, "No messages yet.")
	assert.NotContains(t, chat, rule)
	assert.NotContains(t, chat, "What is open?")
	assert.NotContains(t, chat, `name="clear"`)
	assert.Contains(t, page(started, cookie, "/principles").body, "<pre>"+rule+"</pre>")
	// The next turn still goes by the principle, and hears nothing said before the clear.
	again := say(started, cookie, uuid.New().String(), "Hello again")
	turn := next(t, turns)
	assert.True(t, strings.HasPrefix(turn.stdin, "Principles the user has stated:\n- "+rule+"\n\nDirectories you may add tasks in:\n"))
	assert.Contains(t, turn.stdin, "\nConversation so far:\n\nMessage from the user:\nHello again\n")
	turn.print <- typed(noted)
	require.Equal(t, http.StatusSeeOther, await(t, again).status)
	// The same clear sent again leaves what was said since.
	require.Equal(t, http.StatusSeeOther, request(context.Background(), http.MethodPost, started.url+"/chat", "Cookie", cookie, clear).status)
	assert.Contains(t, page(started, cookie, "/chat").body, `<p class="answer">Hello again</p>`)
	assert.Empty(t, turns)
}

func TestPrincipleLoadedAsAFileIsListedAndIsNoPartOfTheConversation(t *testing.T) {
	const rule = "Tests never sleep."
	turns := agents(t)
	store := t.TempDir()
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	// A principle loaded as a file has the user's words and no reply.
	require.NoError(t, os.WriteFile(filepath.Join(store, "chat", uuid.New().String()+".md"),
		[]byte("---\nkind: principle\ncreated: 2026-01-02T03:04:05Z\nanswered: 2026-01-02T03:04:05Z\nby: import\n---\n\n"+rule+"\n"), 0o600))

	assert.Contains(t, page(started, cookie, "/principles").body, "<pre>"+rule+"</pre>")
	chat := page(started, cookie, "/chat").body
	assert.NotContains(t, chat, rule)
	assert.NotContains(t, chat, "No reply yet.")
	// The orchestrator reads it as a principle, and not as something said to it.
	sent := say(started, cookie, uuid.New().String(), "What do you go by?")
	asked := next(t, turns)
	assert.True(t, strings.HasPrefix(asked.stdin, "Principles the user has stated:\n- "+rule+"\n\nDirectories you may add tasks in:\n"))
	assert.Contains(t, asked.stdin, "\nConversation so far:\n\nMessage from the user:\nWhat do you go by?\n")
	asked.print <- typed(`{"reply":"No sleeping in tests.","tasks":[],"order":[],"principle":false}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
}

const (
	sleepRule = "Tests never sleep."
	// A principle in the shared folder: the file's name is its id, and it has the rule and no reply.
	sleepFile = sleepRule + "\n"
	kept      = `{"reply":"Kept as a principle.","tasks":[],"order":[],"principle":true}`
	noted     = `{"reply":"Noted.","tasks":[],"order":[],"principle":false}`
)

func TestDocumentOfPrinciplesIsShownWithItsControlAndReachesTheOrchestrator(t *testing.T) {
	turns := agents(t)
	store := t.TempDir()
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	require.NoError(t, os.WriteFile(filepath.Join(store, "principles", "COMMANDMENTS.md"), []byte(sleepFile), 0o600))

	listed := page(started, cookie, "/principles").body
	assert.Contains(t, listed, `<div class="document"><p>`+sleepRule+"</p>\n</div>")
	assert.Contains(t, listed, `<header><span>Your commandments</span></header>`)
	assert.Contains(t, listed, `<summary aria-label="Edit the document" title="Edit"><svg `)
	assert.Contains(t, listed, `<textarea name="document" required aria-label="The document">`+sleepRule+`</textarea>`)
	// The document is changed as a whole, and the page has nothing that removes it.
	assert.NotContains(t, listed, "Delete this principle")
	chat := page(started, cookie, "/chat").body
	assert.NotContains(t, chat, sleepRule)
	assert.NotContains(t, chat, "No reply yet.")
	sent := say(started, cookie, uuid.New().String(), "What do you go by?")
	asked := next(t, turns)
	assert.True(t, strings.HasPrefix(asked.stdin, "Principles the user has stated:\n"+sleepRule+"\n\nDirectories you may add tasks in:\n"))
	assert.Contains(t, asked.stdin, "\nConversation so far:\n\nMessage from the user:\nWhat do you go by?\n")
	asked.print <- typed(noted)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
}

func TestDocumentOfPrinciplesIsShownFormatted(t *testing.T) {
	store := t.TempDir()
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	document := "# Commandments\n\n## Authority\n\n*I decide. You act.*\n\n1. **You must follow the rules.** Where none, these are.\n" +
		"2. **You must ask.**\n\n<script>alert(1)</script>\n\n[run](javascript:alert(1)) and [read](https://example.com/rules).\n"
	require.NoError(t, os.WriteFile(filepath.Join(store, "principles", "COMMANDMENTS.md"), []byte(document), 0o600))

	listed := page(started, cookie, "/principles").body

	assert.Contains(t, listed, `<div class="document"><h1>Commandments</h1>`+"\n"+`<h2>Authority</h2>`+"\n"+`<p><em>I decide. You act.</em></p>`+"\n"+
		`<ol>`+"\n"+`<li><strong>You must follow the rules.</strong> Where none, these are.</li>`+"\n"+`<li><strong>You must ask.</strong></li>`+"\n"+`</ol>`)
	// HTML in the document is left out, and a link that would run a script goes nowhere. A link to a page still works.
	assert.NotContains(t, listed, "<script>alert")
	assert.Contains(t, listed, `<a href="">run</a> and <a href="https://example.com/rules">read</a>`)
}

func TestPrincipleIsEditedFromThePage(t *testing.T) {
	const said, sharper, calmer = "Never add a dependency for a few lines of code.", "Never add\na dependency.", "A test waits on an event,\nnever on a clock."
	turns := agents(t)
	store := t.TempDir()
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	message := uuid.New().String()
	stated := say(started, cookie, message, said)
	next(t, turns).print <- typed(kept)
	require.Equal(t, http.StatusSeeOther, await(t, stated).status)
	require.NoError(t, os.WriteFile(filepath.Join(store, "principles", "COMMANDMENTS.md"), []byte(sleepFile), 0o600))

	// A browser sends the line breaks of a text box as CRLF.
	shared := request(context.Background(), http.MethodPost, started.url+"/principles", "Cookie", cookie, url.Values{"document": {" " + strings.ReplaceAll(calmer, "\n", "\r\n") + "\n"}}.Encode())
	require.NoError(t, shared.err)
	require.Equal(t, http.StatusSeeOther, shared.status)
	local := request(context.Background(), http.MethodPost, started.url+"/principles", "Cookie", cookie, url.Values{"id": {message}, "text": {strings.ReplaceAll(sharper, "\n", "\r\n")}}.Encode())
	require.NoError(t, local.err)
	require.Equal(t, http.StatusSeeOther, local.status)

	listed := page(started, cookie, "/principles").body
	assert.Contains(t, listed, `<div class="document"><p>`+calmer+"</p>\n</div>")
	assert.Contains(t, listed, "<pre>"+sharper+"</pre>")
	assert.NotContains(t, listed, sleepRule)
	assert.NotContains(t, listed, said)
	// The document holds the text and nothing else.
	rewritten, err := os.ReadFile(filepath.Join(store, "principles", "COMMANDMENTS.md"))
	require.NoError(t, err)
	assert.Equal(t, calmer+"\n", string(rewritten))
	restated, err := os.ReadFile(filepath.Join(store, "chat", message+".md"))
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(string(restated), "---\n\n"+sharper+"\n"))
	// The orchestrator's reply was to the old words, so the exchange leaves the conversation.
	chat := page(started, cookie, "/chat").body
	assert.NotContains(t, chat, "Kept as a principle.")
	assert.NotContains(t, chat, said)
	sent := say(started, cookie, uuid.New().String(), "What do you go by?")
	asked := next(t, turns)
	// The document is given as it is written, and a kept message of several lines is one line of the list after it.
	assert.True(t, strings.HasPrefix(asked.stdin, "Principles the user has stated:\n"+calmer+"\n\n- "+strings.ReplaceAll(sharper, "\n", " ")+"\n\nDirectories you may add tasks in:\n"))
	assert.Contains(t, asked.stdin, "\nConversation so far:\n\nMessage from the user:\nWhat do you go by?\n")
	asked.print <- typed(noted)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
}

func TestPrincipleIsDeletedFromThePage(t *testing.T) {
	const said = "Never add a dependency for a few lines of code."
	turns := agents(t)
	store := t.TempDir()
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	message, question := uuid.New().String(), uuid.New().String()
	stated := say(started, cookie, message, said)
	next(t, turns).print <- typed(kept)
	require.Equal(t, http.StatusSeeOther, await(t, stated).status)
	asked := say(started, cookie, question, "What is open?")
	next(t, turns).print <- typed(noted)
	require.Equal(t, http.StatusSeeOther, await(t, asked).status)
	require.NoError(t, os.WriteFile(filepath.Join(store, "principles", "COMMANDMENTS.md"), []byte(sleepFile), 0o600))

	// The second is the same form sent again, as a phone on a poor line would. The last names the document, which is not the page's to delete.
	for _, id := range []string{message, message, "COMMANDMENTS"} {
		removed := request(context.Background(), http.MethodPost, started.url+"/principles", "Cookie", cookie, url.Values{"id": {id}, "delete": {"1"}}.Encode())
		require.NoError(t, removed.err)
		assert.Equal(t, http.StatusSeeOther, removed.status)
	}
	// A message that is no principle is not the page's to delete.
	spared := request(context.Background(), http.MethodPost, started.url+"/principles", "Cookie", cookie, url.Values{"id": {question}, "delete": {"1"}}.Encode())
	require.NoError(t, spared.err)
	assert.Equal(t, http.StatusSeeOther, spared.status)

	listed := page(started, cookie, "/principles").body
	assert.Contains(t, listed, `<div class="document"><p>`+sleepRule+"</p>\n</div>")
	assert.NotContains(t, listed, said)
	assert.FileExists(t, filepath.Join(store, "principles", "COMMANDMENTS.md"))
	assert.NoFileExists(t, filepath.Join(store, "chat", message+".md"))
	assert.FileExists(t, filepath.Join(store, "chat", question+".md"))
	sent := say(started, cookie, uuid.New().String(), "What do you go by?")
	later := next(t, turns)
	assert.True(t, strings.HasPrefix(later.stdin, "Principles the user has stated:\n"+sleepRule+"\n\nDirectories you may add tasks in:\n"))
	assert.NotContains(t, later.stdin, said)
	later.print <- typed(noted)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
}

// essay asks for the orchestrator's essay on the principles from the Principles page.
func essay(started site, cookie string) <-chan reply {
	sent := make(chan reply, 1)
	go func() {
		sent <- request(context.Background(), http.MethodPost, started.url+"/principles", "Cookie", cookie, url.Values{"essay": {"1"}}.Encode())
	}()
	return sent
}

func TestOrchestratorWritesThePrinciplesInItsOwnWordsOnce(t *testing.T) {
	const written, calmer = "You want tests that wait on events.\n\nA clock makes them flaky.", "A test waits on an event, never on a clock."
	turns := agents(t)
	store := t.TempDir()
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	require.NoError(t, os.WriteFile(filepath.Join(store, "principles", "COMMANDMENTS.md"), []byte(sleepFile), 0o600))
	assert.Contains(t, page(started, cookie, "/principles").body, `<button name="essay" value="1" class="quiet">Have it write them in its own words</button>`)

	sent := essay(started, cookie)
	asked := next(t, turns)
	assert.Equal(t, "Principles the user has stated, oldest first:\n"+sleepRule+"\n", asked.stdin)
	assert.Contains(t, asked.flags, "--tools\n\n")
	assert.Contains(t, asked.flags, "Write an essay, in your own words")
	// A second tap while the first is being written starts no run of its own.
	again := essay(started, cookie)
	require.Equal(t, http.StatusSeeOther, await(t, again).status)
	asked.print <- typed(`{"essay":" ` + strings.ReplaceAll(written, "\n", `\n`) + `\n"}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)

	// The page and a form sent twice read the kept essay: a run would wait on the fake until the test ends.
	require.Equal(t, http.StatusSeeOther, await(t, essay(started, cookie)).status)
	listed := page(started, cookie, "/principles").body
	assert.Contains(t, listed, `<p class="reply">`+written+`</p>`)
	assert.NotContains(t, listed, `name="essay"`)
	assert.Empty(t, turns)

	edited := request(context.Background(), http.MethodPost, started.url+"/principles", "Cookie", cookie, url.Values{"document": {calmer}}.Encode())
	require.NoError(t, edited.err)
	require.Equal(t, http.StatusSeeOther, edited.status)
	listed = page(started, cookie, "/principles").body
	assert.Contains(t, listed, `<p class="reply">`+written+`</p>`)
	assert.Contains(t, listed, "Written before your latest change to the principles.")
	assert.Contains(t, listed, `<button name="essay" value="1" class="quiet">Have it write them again</button>`)
	rewritten := essay(started, cookie)
	asked = next(t, turns)
	assert.Equal(t, "Principles the user has stated, oldest first:\n"+calmer+"\n", asked.stdin)
	// A model marks bold words though asked for plain prose, and the page shows the essay without the marks.
	asked.print <- typed(`{"essay":"You want tests to wait on **events**."}`)
	require.Equal(t, http.StatusSeeOther, await(t, rewritten).status)
	listed = page(started, cookie, "/principles").body
	assert.Contains(t, listed, `<p class="reply">You want tests to wait on events.</p>`)
	assert.NotContains(t, listed, "Written before your latest change")
}

func TestEssayThatCannotBeWrittenKeepsNothing(t *testing.T) {
	for _, test := range []struct {
		name       string
		principle  bool
		print      string
		wantStatus int
		wantErr    string
	}{
		{name: "no principles", wantStatus: http.StatusBadRequest, wantErr: "there are no principles to write about. State one on the Chat page first"},
		{name: "a run that fails", principle: true, wantStatus: http.StatusInternalServerError, wantErr: "The orchestrator did not write the essay. Tap the button to try again. What went wrong: "},
		{name: "an empty essay", principle: true, print: typed(`{"essay":" \n"}`), wantStatus: http.StatusInternalServerError, wantErr: "the essay is empty"},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			store := t.TempDir()
			started := start(t, store, t.TempDir())
			cookie := pair(t, started)
			if test.principle {
				require.NoError(t, os.WriteFile(filepath.Join(store, "principles", "COMMANDMENTS.md"), []byte(sleepFile), 0o600))
			}
			sent := essay(started, cookie)
			if test.principle {
				next(t, turns).print <- test.print
			}
			got := await(t, sent)
			assert.Equal(t, test.wantStatus, got.status)
			assert.Contains(t, got.body, test.wantErr)
			assert.NoFileExists(t, filepath.Join(store, "essay"))
		})
	}
}

func TestPrincipleFormIsValidated(t *testing.T) {
	turns := agents(t)
	store := t.TempDir()
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	const said = "Never add a dependency for a few lines of code."
	message, question := uuid.New().String(), uuid.New().String()
	stated := say(started, cookie, message, said)
	next(t, turns).print <- typed(kept)
	require.Equal(t, http.StatusSeeOther, await(t, stated).status)
	asked := say(started, cookie, question, "What is open?")
	next(t, turns).print <- typed(noted)
	require.Equal(t, http.StatusSeeOther, await(t, asked).status)
	require.NoError(t, os.WriteFile(filepath.Join(store, "principles", "COMMANDMENTS.md"), []byte(sleepFile), 0o600))

	for _, test := range []struct {
		name       string
		form       url.Values
		wantStatus int
		wantErr    string
	}{
		{name: "an edit with no text", form: url.Values{"id": {message}, "text": {" \r\n"}}, wantStatus: http.StatusBadRequest, wantErr: "The principle is empty. Type its words, or delete it."},
		{name: "a document with no text", form: url.Values{"document": {" \r\n"}}, wantStatus: http.StatusBadRequest, wantErr: "The document is empty. Type your principles, or reload the page to keep them as they are."},
		{name: "an edit of a message that is no principle", form: url.Values{"id": {question}, "text": {"Merge everything."}}, wantStatus: http.StatusNotFound, wantErr: "This principle is no longer kept. Reload the page to see the ones that are."},
		{name: "an edit of a principle that does not exist", form: url.Values{"id": {"no-such"}, "text": {"Merge everything."}}, wantStatus: http.StatusNotFound, wantErr: "This principle is no longer kept. Reload the page to see the ones that are."},
		{name: "an edit whose id is a path", form: url.Values{"id": {"../principles/COMMANDMENTS"}, "text": {"Merge everything."}}, wantStatus: http.StatusNotFound, wantErr: "This principle is no longer kept. Reload the page to see the ones that are."},
		{name: "an edit with no id", form: url.Values{"text": {"Merge everything."}}, wantStatus: http.StatusNotFound, wantErr: "This principle is no longer kept. Reload the page to see the ones that are."},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := request(context.Background(), http.MethodPost, started.url+"/principles", "Cookie", cookie, test.form.Encode())
			require.NoError(t, got.err)
			assert.Equal(t, test.wantStatus, got.status)
			assert.Contains(t, got.body, test.wantErr)
		})
	}
	listed := page(started, cookie, "/principles").body
	assert.Contains(t, listed, `<div class="document"><p>`+sleepRule+"</p>\n</div>")
	assert.Contains(t, listed, "<pre>"+said+"</pre>")
	assert.NotContains(t, listed, "Merge everything.")
	unchanged, err := os.ReadFile(filepath.Join(store, "chat", question+".md"))
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(string(unchanged), "---\n\nWhat is open?\n"))
}

func TestPrinciplesFolderThatHasGoneIsNotReadAsNoPrinciples(t *testing.T) {
	store, rules := t.TempDir(), filepath.Join(t.TempDir(), "rules")
	require.NoError(t, os.Mkdir(rules, 0o700))
	// The store's principles are a link to a checkout, as when git carries the document between machines.
	require.NoError(t, os.Symlink(rules, filepath.Join(store, "principles")))
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	require.NoError(t, os.Remove(rules))

	listed := page(started, cookie, "/principles")

	require.NoError(t, listed.err)
	assert.Equal(t, http.StatusInternalServerError, listed.status)
	assert.Contains(t, listed.body, "read the principles: ")
	assert.NotContains(t, listed.body, "No principles yet.")
}

func TestMessageIsAnsweredAfterATaskFileIsRemovedByHand(t *testing.T) {
	turns := agents(t)
	store, repo := t.TempDir(), repository(t)
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	first := assign(t, started, cookie, "First task", repo)
	begin(t, turns, first)
	begin(t, turns, assign(t, started, cookie, "Second task", repo))
	require.NoError(t, os.Remove(filepath.Join(store, "tasks", first+".md")))

	sent := say(started, cookie, uuid.New().String(), "What is open?")

	// The task that is left is listed under the number the page now shows for it.
	orchestrator := next(t, turns)
	assert.Contains(t, orchestrator.stdin, "first:\n#1 open, in "+repo+": Second task\nA task you add takes the number 2, and each one after it the next.\n\nClosed tasks:\n")
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>#1</span> <b>"+filepath.Base(repo)+"</b>")
	orchestrator.print <- typed(`{"reply":"The second task.","tasks":[],"order":[1],"principle":false}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	assert.Contains(t, page(started, cookie, "/chat").body, `<p class="reply">The second task.</p>`)
}

func TestTaskAnsweredWhileOtherWorkersAreBusyGoesOnAtOnce(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	first := assign(t, started, cookie, "First task", repo)
	asking := begin(t, turns, first)
	begin(t, turns, assign(t, started, cookie, "Second task", repo))
	begin(t, turns, assign(t, started, cookie, "Third task", repo))
	asking.print <- typed(askResult)
	asked := waitForCard(t, started, cookie, "Task: First task")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)

	// The second and third workers are still running, and the first goes on beside them.
	again := next(t, turns)
	assert.Contains(t, again.flags, "--resume\n"+first+"\n")
	assert.Equal(t, "Period", again.stdin)
}

func TestTaskTheOrchestratorHoldsWaitsForTheTaskAheadOfItInItsRepository(t *testing.T) {
	turns, orders := crew(t)
	repo, other := repository(t), repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	first := assign(t, started, cookie, "First task", repo)
	running := begin(t, turns, first)

	// An orchestrator that does not answer leaves the new task held, though a slot is free.
	second := assign(t, started, cookie, "Second task", repo)
	next(t, orders).print <- ""
	// A task in another repository has nothing ahead of it to wait for, so it takes the free slot.
	begin(t, turns, assign(t, started, cookie, "Third task", other))
	asked := next(t, orders)
	assert.Contains(t, asked.stdin, "first:\n#1 open, in "+repo+": First task\n#2 open, held until #1 closes, in "+repo+": Second task\n#3 open, in "+other+": Third task\n")

	// The task the orchestrator holds waits on. A number that names no open task is passed over.
	asked.print <- typed(`{"reply":"","tasks":[],"order":[],"held":[2,9],"principle":false}`)
	// The first task's question frees its slot, which the held task is not given while the first is open.
	running.print <- typed(askResult)
	waitForCard(t, started, cookie, "Task: First task")
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>#2</span> <b>"+filepath.Base(repo)+"</b> <span>waiting for #1 to close</span>")
	assert.Empty(t, turns)

	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, first).status)
	begin(t, turns, second)
}

func TestTaskAddedWhileTheOrchestratorOrdersStaysHeldUntilATurnHasSeenIt(t *testing.T) {
	turns, orders := crew(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, "First task", repo))
	second := assign(t, started, cookie, "Second task", repo)
	asked := next(t, orders)

	// The third task is added while the turn for the second runs, so that turn's answer says nothing of it.
	assign(t, started, cookie, "Third task", repo)
	asked.print <- typed(`{"reply":"","tasks":[],"order":[],"held":[],"principle":false}`)

	begin(t, turns, second)
	assert.Contains(t, next(t, orders).stdin, "\n#3 open, held until #1 closes, in "+repo+": Third task\n")
}

func TestTaskAddedFromTheFormIsPutInOrderByTheOrchestrator(t *testing.T) {
	turns, orders := crew(t)
	store, repo := t.TempDir(), repository(t)
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, "First task", repo))
	assert.Empty(t, orders)

	// From the second open task on there is an order to decide, so a task added from the form asks the orchestrator for one.
	// Until it answers, the new task is held behind the open one in its repository.
	second := assign(t, started, cookie, "Second task", repo)

	asked := next(t, orders)
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>waiting for #1 to close</span>")
	for _, flag := range []string{"-p\n", "--safe-mode\n", "--tools\n\n", "--no-session-persistence\n", "--system-prompt\n"} {
		assert.Contains(t, asked.flags, flag)
	}
	assert.Contains(t, asked.stdin, "first:\n#1 open, in "+repo+": First task\n#2 open, held until #1 closes, in "+repo+": Second task\nA task you add takes the number 3, and each one after it the next.\n\nClosed tasks:\n")
	assert.True(t, strings.HasSuffix(asked.stdin, "\nConversation so far:\n\nA task was added from the Tasks page. Give the order of the open tasks.\n"))
	// With no message from the user the turn can only order: a task or a principle it returns is not taken.
	asked.print <- typed(`{"reply":"Kept.","tasks":[{"text":"Sneaked in","dir":"` + repo + `","quote":"Sneaked in"}],"order":[2],"held":[],"principle":true}`)
	begin(t, turns, second)
	require.Eventually(t, func() bool {
		tasks := page(started, cookie, "/tasks").body
		return strings.Index(tasks, "<pre>Second task</pre>") < strings.Index(tasks, "<pre>First task</pre>")
	}, patience, tick)
	tasks := page(started, cookie, "/tasks").body
	assert.NotContains(t, tasks, "<pre>Sneaked in</pre>")
	assert.Contains(t, page(started, cookie, "/principles").body, "No principles yet.")
	said, err := os.ReadDir(filepath.Join(store, "chat"))
	require.NoError(t, err)
	assert.Empty(t, said)

	// Each turn runs after the one before it, so it is shown the order that one gave.
	third := assign(t, started, cookie, "Third task", repo)
	next(t, orders).print <- typed(`{"reply":"","tasks":[],"order":[],"principle":false}`)
	begin(t, turns, third)
	fourth := assign(t, started, cookie, "Fourth task", repo)
	latest := next(t, orders)
	assert.Contains(t, latest.stdin, "first:\n#2 open, in "+repo+": Second task\n#1 open, in "+repo+": First task\n#3 open, in "+repo+": Third task\n#4 open, held until #2 closes, in "+repo+": Fourth task\nA task you add takes the number 5, and each one after it the next.\n")
	latest.print <- typed(`{"reply":"","tasks":[],"order":[4],"principle":false}`)
	require.Eventually(t, func() bool {
		tasks := page(started, cookie, "/tasks").body
		return strings.Index(tasks, "<pre>Fourth task</pre>") < strings.Index(tasks, "<pre>Second task</pre>")
	}, patience, tick)
	// Put first, the fourth task waits on no task ahead of it in its repository, and runs beside the other three.
	begin(t, turns, fourth)
	// A form sent again adds nothing, and so asks for no order: the next message is answered at once.
	resent := request(context.Background(), http.MethodPost, started.url+"/tasks", "Cookie", cookie, url.Values{"id": {fourth}, "text": {"Fourth task"}, "dir": {repo}}.Encode())
	require.Equal(t, http.StatusSeeOther, resent.status)
	sent := say(started, cookie, uuid.New().String(), "What runs next?")
	next(t, turns).print <- typed(`{"reply":"The third task.","tasks":[],"order":[],"principle":false}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	assert.Empty(t, orders)
}

func TestWorkersCardsOfTheFirstRankedTaskLeadWhateverTheirKind(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, "First task", repo)).print <- ""
	next(t, turns).print <- typed(`{"text":"","dir":""}`)
	waitForCard(t, started, cookie, "Task: First task")
	begin(t, turns, assign(t, started, cookie, "Second task", repo)).print <- typed(askResult)
	waitForCard(t, started, cookie, "Task: Second task")
	// The first task's failure leads the second task's question, though a question comes first among kinds.
	queue := page(started, cookie, "/").body
	assert.Less(t, strings.Index(queue, "Task: First task"), strings.Index(queue, "Task: Second task"))

	sent := say(started, cookie, uuid.New().String(), "The second task matters most")
	next(t, turns).print <- typed(`{"reply":"The second task leads.","tasks":[],"order":[2],"principle":false}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)

	queue = page(started, cookie, "/").body
	assert.Less(t, strings.Index(queue, "Task: Second task"), strings.Index(queue, "Task: First task"))
}

func TestShareIsSetForEachRepositoryOnTheWorkersPage(t *testing.T) {
	turns := agents(t)
	store, repo := t.TempDir(), repository(t)
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, greeting, repo))
	row := `<label><span>` + filepath.Base(repo) + `</span><input type="hidden" name="dir" value="` + repo + `"><input type="hidden" name="shown" value="%s"><input name="share" value="%s"`
	// An empty box says it puts no cap, in the words the Log uses for it.
	assert.Contains(t, page(started, cookie, "/workers").body, fmt.Sprintf(row, "", "")+` inputmode="decimal" placeholder="No cap"`)
	assert.NotContains(t, page(started, cookie, "/tasks").body, "Budgets")

	require.Equal(t, http.StatusSeeOther, allot(started, cookie, repo, "", "12.5").status)

	assert.Contains(t, page(started, cookie, "/workers").body, fmt.Sprintf(row, "12.5", "12.5"))
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, "<span>budget</span> <span>by you</span>")
	assert.Contains(t, log, `<p class="answer">12.5%</p>`)
	assert.Contains(t, page(started, cookie, "/log?q=budget").body, "<span>budget</span> <span>by you</span>")
	// Setting it again replaces it.
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, repo, "12.5", "20").status)
	assert.Contains(t, page(started, cookie, "/workers").body, fmt.Sprintf(row, "20", "20"))
	kept, err := os.ReadDir(filepath.Join(store, "asks"))
	require.NoError(t, err)
	assert.Len(t, kept, 1)
	// A page that still shows the old share and sends it unchanged does not undo the change.
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, repo, "12.5", "12.5").status)
	assert.Contains(t, page(started, cookie, "/workers").body, fmt.Sprintf(row, "20", "20"))
	// Left empty, the repository has no share and its workers run with no cap.
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, repo, "20", "").status)
	assert.Contains(t, page(started, cookie, "/workers").body, fmt.Sprintf(row, "", ""))
	log = page(started, cookie, "/log").body
	assert.Contains(t, log, `<p class="answer">No cap</p>`)
	assert.Contains(t, log, "No share of the weekly limit for the workers in "+filepath.Base(repo)+": they run with no cap.")
}

func TestShareFormIsValidated(t *testing.T) {
	turns := agents(t)
	repo, other := repository(t), repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, greeting, repo))
	begin(t, turns, assign(t, started, cookie, "Second task", other))
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, other, "", "60").status)
	row := func(dir, share string) url.Values { return url.Values{"dir": {dir}, "shown": {""}, "share": {share}} }
	for _, test := range []struct {
		name    string
		form    url.Values
		wantErr string
	}{
		{"RepositoryNoTaskHasUsed", row(t.TempDir(), "5"), "no task has used"},
		{"Words", row(repo, "five"), "is not a share of the weekly limit"},
		{"Zero", row(repo, "0"), "is not a share of the weekly limit"},
		{"Negative", row(repo, "-1"), "is not a share of the weekly limit"},
		{"MoreThanTheWholeLimit", row(repo, "101"), "is not a share of the weekly limit"},
		{"NotANumber", row(repo, "NaN"), "is not a share of the weekly limit"},
		{"Infinite", row(repo, "Inf"), "is not a share of the weekly limit"},
		{"SharesAddUpToMoreThanTheLimit", row(repo, "50"), "the shares add up to 110%, more than the whole weekly limit. Lower them to 100% or less in all"},
		{"RowsDoNotMatch", url.Values{"dir": {repo, other}, "shown": {""}, "share": {"5"}}, "the form's rows do not match"},
	} {
		t.Run(test.name, func(t *testing.T) {
			refused := request(context.Background(), http.MethodPost, started.url+"/workers", "Cookie", cookie, test.form.Encode())

			assert.Equal(t, http.StatusBadRequest, refused.status)
			assert.Contains(t, refused.body, test.wantErr)
			assert.Contains(t, page(started, cookie, "/workers").body, `<input type="hidden" name="dir" value="`+repo+`"><input type="hidden" name="shown" value=""><input name="share" value=""`)
		})
	}
}

func TestWorkersPageSaysNoOtherMachineIsReachableWithoutTemporal(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	host, err := os.Hostname()
	require.NoError(t, err)
	workers := page(started, cookie, "/workers").body
	assert.Contains(t, workers, "<header><b>"+host+"</b> <span>this machine</span></header>")
	assert.Contains(t, workers, "Workers run on this machine only. To run them on other machines too, set hq up with Temporal, as its README says.")
	// With no agent and no task, the page says so once, in words, shows no count, and says how to start one.
	assert.Contains(t, workers, `<p class="empty">No agent is working. Add a task on the Tasks page, and an agent starts on it.</p>`)
	assert.NotContains(t, workers, `<p class="status">`)

	begin(t, turns, assign(t, started, cookie, "First task", repository(t)))

	assert.Contains(t, page(started, cookie, "/workers").body, `<p class="status">1 agent working</p>`)
}

func TestWorkersPageShowsWhoIsWorkingBeforeTheMachines(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, "First task", repository(t)))

	workers := page(started, cookie, "/workers").body

	// How many agents work, and on what, come first. The machines they run on come after.
	count, task, machine := strings.Index(workers, `<p class="status">1 agent working`), strings.Index(workers, "First task"), strings.Index(workers, "<span>this machine</span>")
	require.NotEqual(t, -1, count)
	assert.Less(t, count, task)
	assert.Less(t, task, machine)
}

func TestWorkersPageListsTheRunnersOnEachMachinesQueue(t *testing.T) {
	turns := agents(t)
	repo, address := repository(t), temporal(t)
	started := start(t, t.TempDir(), t.TempDir(), "-temporal", address, "-workers", "pool")
	cookie := pair(t, started)
	// -workers names a machine before any task does. Nothing polls its queue yet.
	workers := page(started, cookie, "/workers").body
	assert.Contains(t, workers, "<header><b>pool</b> <span>runs the workers of tasks that name no machine</span> <span>no runner</span></header>")
	assert.NotContains(t, workers, "not set up to run work on other machines")
	assert.NotContains(t, workers, "<b>lime</b>")

	runner(t, address, "lime")
	begin(t, turns, delegate(t, started, cookie, "First task", repo, "lime"))

	// A runner is named by the host it runs on, and says when it last asked for work.
	host, err := os.Hostname()
	require.NoError(t, err)
	workers = page(started, cookie, "/workers").body
	assert.Regexp(t, `<header><b>lime</b> <span>1 runner</span></header>\n    <p class="about">On `+regexp.QuoteMeta(host)+`, last asked for work [a-z0-9 ]+ ago\.</p>`, workers)
	// Its transcript is on that machine, so what the agent is doing is not known here.
	assert.Contains(t, workers, `<p class="status">1 agent working</p>`)
	assert.Contains(t, workers, "First task</p>\n    <p class=\"doing\">Thinking</p>")
}

func TestTasksAndWorkersPagesLinkEachTaskToItsWorkflow(t *testing.T) {
	turns := agents(t)
	repo, address := repository(t), temporal(t)
	started := start(t, t.TempDir(), t.TempDir(), "-temporal", address, "-temporal-ui", "http://temporal.example:8233/")
	cookie := pair(t, started)
	id := assign(t, started, cookie, "First task", repo)
	worker := begin(t, turns, id)
	link := `<a href="http://temporal.example:8233/namespaces/default/workflows/task%2F` + id + `">Workflow</a></header>`

	assert.Contains(t, page(started, cookie, "/workers").body, "<span>#1</span> <b>"+filepath.Base(repo)+"</b> "+link)
	assert.Regexp(t, `<span>working</span> <time>[^<]+</time> `+regexp.QuoteMeta(link), page(started, cookie, "/tasks").body)

	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)
	stopped(t, worker)
	// A closed task keeps its link, though Temporal may have let the workflow go.
	assert.Regexp(t, `<span>canceled by you</span> <time>[^<]+</time> `+regexp.QuoteMeta(link), page(started, cookie, "/tasks").body)
}

func TestPagesLinkNoWorkflowWithoutTheTemporalUI(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir(), "-temporal", temporal(t))
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, "First task", repository(t)))

	assert.NotContains(t, page(started, cookie, "/workers").body, "Workflow</a>")
	assert.NotContains(t, page(started, cookie, "/tasks").body, "Workflow</a>")
}

func TestWorkersPageSaysWhenTemporalCannotBeAsked(t *testing.T) {
	t.Setenv("USER", "test")
	server, err := testsuite.StartDevServer(context.Background(), testsuite.DevServerOptions{LogLevel: "error", Stdout: io.Discard, Stderr: io.Discard})
	require.NoError(t, err)
	started := start(t, t.TempDir(), t.TempDir(), "-temporal", server.FrontendHostPort(), "-workers", "pool")
	cookie := pair(t, started)
	require.Contains(t, page(started, cookie, "/workers").body, "<b>pool</b>")

	server.Client().Close()
	require.NoError(t, server.Stop())

	workers := page(started, cookie, "/workers")
	assert.Equal(t, http.StatusOK, workers.status)
	assert.Contains(t, workers.body, "<span>this machine</span>")
	// It shows as a warning, with what failed, in its own words, under Details, as on a failure card.
	assert.Contains(t, workers.body, `<div class="warning">hq could not reach Temporal, so it cannot say which other machines are ready. `+
		`Reload the page to ask again.<details class="more"><summary>Details</summary><p class="text">What went wrong: `)
	assert.NotContains(t, workers.body, "<b>pool</b>")
}

func TestWorkersPageShowsWhatEachWorkingAgentIsDoing(t *testing.T) {
	turns := agents(t)
	home, repo := t.TempDir(), repository(t)
	started := start(t, t.TempDir(), home)
	cookie := pair(t, started)
	first := assign(t, started, cookie, "First task", repo)
	worker := begin(t, turns, first)
	second := assign(t, started, cookie, "Second task", repo)
	begin(t, turns, second)
	third := assign(t, started, cookie, "Third task", repo)
	begin(t, turns, third)
	// The Workers page lists every task that holds a worker, with its text.
	workers := page(started, cookie, "/workers").body
	assert.Contains(t, workers, `<p class="status">3 agents working`)
	assert.Contains(t, workers, "<span>#1</span> <b>"+filepath.Base(repo)+"</b></header>\n    <p class=\"answer\">First task</p>\n    <p class=\"doing\">Thinking</p>")
	assert.Contains(t, workers, "<span>#2</span> <b>"+filepath.Base(repo)+"</b></header>\n    <p class=\"answer\">Second task</p>\n    <p class=\"doing\">Thinking</p>")
	assert.Contains(t, workers, "<span>#3</span> <b>"+filepath.Base(repo)+"</b></header>\n    <p class=\"answer\">Third task</p>\n    <p class=\"doing\">Thinking</p>")

	// A worker's hook tells hq of each call before it runs. The newest one is what the agent is doing.
	call := func(tool, input string) {
		got := await(t, hold(context.Background(), t, started, `{"hook_event_name":"PreToolUse","session_id":"`+first+`","cwd":"`+repo+`","tool_name":"`+tool+`","tool_input":`+input+`}`))
		require.Equal(t, http.StatusNoContent, got.status)
	}
	for _, test := range []struct {
		name  string
		calls func()
		doing string
	}{
		{"ReadingAFile", func() { call("Read", `{"file_path":"/work/hq/greet.go"}`) }, "Reading greet.go"},
		{"EditingAFile", func() { call("Edit", `{"file_path":"/work/hq/greet.go"}`) }, "Editing greet.go"},
		{"WritingAFile", func() { call("Write", `{"file_path":"/work/hq/greet_test.go","content":"package greet"}`) }, "Editing greet_test.go"},
		{"CommandWithItsOwnDescription", func() { call("Bash", `{"command":"go test ./...","description":"Run all Go tests"}`) }, "Run all Go tests"},
		// A call with no words of its own is said in plain words, never as its command, pattern or tool's name.
		{"CommandWithNone", func() { call("Bash", `{"command":"go vet ./..."}`) }, "Running a command"},
		{"Searching", func() { call("Grep", `{"pattern":"func\\s+Greet"}`) }, "Searching the files"},
		{"Reporting", func() { call("StructuredOutput", `{"status":"done"}`) }, "Writing its report"},
		{"AToolHqDoesNotKnow", func() { call("WebFetch", `{"url":"https://example.com"}`) }, "Working"},
		{"TheNewestCallWins", func() {
			call("Edit", `{"file_path":"/work/a.go"}`)
			call("Read", `{"file_path":"/work/b.go"}`)
		}, "Reading b.go"},
		// The text is the worker's: it is cut to a line and anything that does not print, such as a direction override, is dropped.
		{"LongDescriptionWithHiddenCharacters", func() {
			call("Bash", `{"command":"echo","description":"Print \u202e`+strings.Repeat("x", 100)+`"}`)
		}, "Print " + strings.Repeat("x", 54)},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.calls()

			workers := page(started, cookie, "/workers").body

			assert.Contains(t, workers, "First task</p>\n    <p class=\"doing\">"+test.doing+"</p>")
			assert.Contains(t, workers, "Second task</p>\n    <p class=\"doing\">Thinking</p>")
		})
	}

	// A call from an earlier turn says nothing of the turn now going.
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, third).status)
	worker.print <- typed(doneResult)
	review := waitForCard(t, started, cookie, "go test passes")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0other": {"Use a period instead"}}).status)
	next(t, turns)
	assert.Contains(t, page(started, cookie, "/workers").body, "Use a period instead</p>\n    <p class=\"doing\">Thinking</p>")
}

func TestWorkersPageSaysAnAgentWaitsOnTheUserAsTheTasksPageDoes(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	first := assign(t, started, cookie, "First task", repo)
	worker := begin(t, turns, first)
	asked := prompting(t, worker.flags, wants(first, worker.dir, "Bash", push))
	prompt := waitForCard(t, started, cookie, "git push origin main")
	// The first task's agent holds its slot, but it waits on the user's answer, not on its own work.
	assert.Contains(t, page(started, cookie, "/workers").body, `<p class="status">1 agent waiting on you</p>`)

	begin(t, turns, assign(t, started, cookie, "Second task", repo))
	workers := page(started, cookie, "/workers").body
	assert.Contains(t, workers, `<p class="status">1 agent working, 1 waiting on you</p>`)
	assert.Contains(t, workers, `<header data-state="waiting"><span>#1</span> <b>`+filepath.Base(repo)+"</b> <span>waiting on you</span></header>\n"+
		"    <p class=\"answer\">First task</p>\n    \n  </article>")
	assert.Contains(t, workers, "Second task</p>\n    <p class=\"doing\">Thinking</p>")
	assert.Regexp(t, `<span>#1</span> <b>[^<]+</b> <span>waiting on you</span>`, page(started, cookie, "/tasks").body)

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {prompt}, "answer": {"allow"}}).status)
	finished(t, asked)

	// Once answered, the agent is at work again.
	workers = page(started, cookie, "/workers").body
	assert.Contains(t, workers, `<p class="status">2 agents working</p>`)
	assert.NotContains(t, workers, "waiting on you")
}

func TestSharesThatMakeTheWholeWeeklyLimitAreTaken(t *testing.T) {
	agents(t)
	repos := []string{repository(t), repository(t), repository(t)}
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	for _, repo := range repos {
		assign(t, started, cookie, "Task in "+filepath.Base(repo), repo)
	}

	// Added up as numbers with a binary fraction, these come to a hair over 100.
	saved := request(context.Background(), http.MethodPost, started.url+"/workers", "Cookie", cookie,
		url.Values{"dir": repos, "shown": {"", "", ""}, "share": {"0.2", "83.9", "15.9"}}.Encode())

	require.Equal(t, http.StatusSeeOther, saved.status)
	assert.Contains(t, page(started, cookie, "/workers").body, `<input name="share" value="83.9"`)
}

func TestOneRepositorysUseDoesNotCountAgainstAnothers(t *testing.T) {
	turns := agents(t)
	spender, saver, week := repository(t), repository(t), time.Now().Add(72*time.Hour).Truncate(time.Second).UTC()
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	// The repository with no share has cost $6 this week, from a meter at 10% to one at 39%: the week is at least $20.
	begin(t, turns, assign(t, started, cookie, "First task", spender)).print <- limits(0.1, week) + "\n" + limits(0.39, week) + "\n" + costing(askResult, "6")
	waitForCard(t, started, cookie, "Task: First task")
	saved := begin(t, turns, assign(t, started, cookie, "Second task", saver))
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, saver, "", "10").status)
	saved.print <- typed(askResult)
	asked := waitForCard(t, started, cookie, "Task: Second task")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)

	// This repository's worker gets the whole of its own share of 10%.
	assert.Contains(t, next(t, turns).flags, "--max-budget-usd\n2.00\n")
}

func TestWorkerRunsOnTheModelTheOrchestratorNamedForItsTask(t *testing.T) {
	for _, test := range []struct {
		name, model, want, shown string
	}{
		{"An easier task", "claude-sonnet-5-5", "claude-sonnet-5-5", "Sonnet"},
		{"No model named", "", "claude-opus-5-5", ""},
		{"A model the orchestrator may not name", "claude-fable-5-2", "claude-opus-5-5", ""},
		{"A model that does not exist", "some-other-model", "claude-opus-5-5", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			repo := repository(t)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			begin(t, turns, assign(t, started, cookie, greeting, repo)).print <- typed(doneResult)
			waitForCard(t, started, cookie, "go test passes")
			named := ""
			if test.model != "" {
				named = `,"model":"` + test.model + `"`
			}

			sent := say(started, cookie, uuid.New().String(), "Also greet in French")
			next(t, turns).print <- typed(`{"reply":"Added.","tasks":[{"text":"Greet in French","dir":"` + repo + `","quote":"greet in French"` + named + `}]}`)

			require.Equal(t, http.StatusSeeOther, await(t, sent).status)
			resumed := next(t, turns)
			assert.Contains(t, resumed.flags, "--model\n"+test.want+"\n")
			// The Tasks page names a model the orchestrator chose as the user does, never by its code.
			tasks := page(started, cookie, "/tasks").body
			assert.NotContains(t, tasks, "claude-")
			if test.shown != "" {
				assert.Contains(t, tasks, "<span>"+test.shown+"</span>")
			}
			resumed.print <- ""
		})
	}
}

func TestTaskTheOrchestratorSchedulesWaitsForItsStartAcrossARestart(t *testing.T) {
	turns := agents(t)
	store, home, repo, other := t.TempDir(), t.TempDir(), repository(t), repository(t)
	started := start(t, store, home)
	cookie := pair(t, started)
	first := assign(t, started, cookie, greeting, repo)
	begin(t, turns, first).print <- typed(doneResult)
	waitForCard(t, started, cookie, "go test passes")
	at := time.Now().Add(time.Hour).Truncate(time.Second)

	sent := say(started, cookie, uuid.New().String(), "Greet in French in an hour")
	asked := next(t, turns)
	assert.Contains(t, asked.stdin, "\nThe time now is ")
	asked.print <- typed(`{"reply":"Added.","tasks":[{"text":"Greet in French","dir":"` + repo + `","start":"` + at.Format(time.RFC3339) + `","quote":"Greet in French in an hour"}]}`)

	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	// A time reads as the user says it, on the 12-hour clock: "starts Dec 26 at 8:00 AM".
	assert.Regexp(t, `<span>starts [A-Z][a-z]{2} [0-9]{1,2} at [0-9]{1,2}:[0-9]{2} [AP]M</span>`, page(started, cookie, "/tasks").body)
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>starts "+at.Local().Format("Jan 2 at 3:04 PM")+"</span>")
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, first).status)
	// The scheduled task is first in the order, so a worker for the next task proves it was passed over.
	wave := assign(t, started, cookie, "Wave", other)
	running := begin(t, turns, wave)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, wave).status)
	stopped(t, running)
	require.Equal(t, 0, started.stop())

	restarted := start(t, store, home)

	assert.Contains(t, page(restarted, cookie, "/tasks").body, "<span>starts "+at.Local().Format("Jan 2 at 3:04 PM")+"</span>")
	later := say(restarted, cookie, uuid.New().String(), "What is open?")
	asked = next(t, turns)
	assert.Contains(t, asked.stdin, "#2 open, starts at "+at.UTC().Format(time.RFC3339)+", in "+repo+": Greet in French\n")
	asked.print <- typed(`{"reply":"One task waits.","tasks":[]}`)
	require.Equal(t, http.StatusSeeOther, await(t, later).status)
	bow := assign(t, restarted, cookie, "Bow", other)
	running = begin(t, turns, bow)
	require.Equal(t, http.StatusSeeOther, cancel(restarted, cookie, bow).status)
	stopped(t, running)
}

func TestTaskTheOrchestratorSchedulesGetsAWorkerAtItsStart(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, greeting, repo)).print <- typed(doneResult)
	waitForCard(t, started, cookie, "go test passes")

	sent := say(started, cookie, uuid.New().String(), "Greet in French in a moment")
	next(t, turns).print <- typed(`{"reply":"Added.","tasks":[{"text":"Greet in French","dir":"` + repo + `","start":"` + time.Now().Add(2*time.Second).Format(time.RFC3339) + `","quote":"Greet in French"}]}`)

	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	resumed := next(t, turns)
	assert.Contains(t, resumed.flags, "--resume\n")
	resumed.print <- ""
	assert.Equal(t, "Greet in French", next(t, turns).stdin)
}

func TestTaskWithAStartThatIsNotATimeIsNotAdded(t *testing.T) {
	for _, test := range []struct {
		name, start string
	}{
		{"No offset", "2026-11-16T09:00:00"},
		{"Words", "tomorrow morning"},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			repo := repository(t)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			begin(t, turns, assign(t, started, cookie, greeting, repo)).print <- typed(doneResult)
			waitForCard(t, started, cookie, "go test passes")

			sent := say(started, cookie, uuid.New().String(), "Greet in French later")
			next(t, turns).print <- typed(`{"reply":"Added.","tasks":[{"text":"Greet in French","dir":"` + repo + `","start":"` + test.start + `","quote":"Greet in French"}]}`)

			require.Equal(t, http.StatusSeeOther, await(t, sent).status)
			assert.Contains(t, page(started, cookie, "/chat").body, "Not added: the start &#34;"+test.start+"&#34; is not a time with its offset")
			assert.NotContains(t, page(started, cookie, "/tasks").body, "<pre>Greet in French</pre>")
			assert.Empty(t, turns)
		})
	}
}

func TestLogShowsOnePageWithLinksToTheNext(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	worker := begin(t, turns, assign(t, started, cookie, greeting, repository(t)))
	// One entry more than a page holds, answered in order, so entry 25 is the newest.
	for step := range 26 {
		worker.print <- needs(t, fmt.Sprintf("Step %02d is done. Go on?", step), "Go on")
		require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {waitForCard(t, started, cookie, fmt.Sprintf("Step %02d is done.", step))}, "q0other": {fmt.Sprintf("Answer %02d", step)}}).status)
		worker = next(t, turns)
	}

	for _, test := range []struct {
		name, path     string
		entries        int
		holds, without []string
	}{
		{"the first page holds the newest and links to older ones", "/log", 25, []string{"Answer 25", "Answer 01", `href="/log?from=25&amp;q="`}, []string{"Answer 00", "Newer entries"}},
		{"the second page holds the rest and links back", "/log?from=25", 1, []string{"Answer 00", `href="/log?from=0&amp;q="`}, []string{"Answer 01", "Older entries"}},
		{"a place that is not a number shows the first page", "/log?from=soon", 25, []string{"Answer 25"}, []string{"Answer 00", "Newer entries"}},
		{"a place before the start shows the first page", "/log?from=-5", 25, []string{"Answer 25"}, []string{"Answer 00", "Newer entries"}},
		{"a place past the end shows the oldest entry", "/log?from=999", 1, []string{"Answer 00", "Newer entries"}, []string{"Answer 01", "Older entries"}},
		{"a search is kept by the links", "/log?q=answer+go", 25, []string{"Answer 25", `href="/log?from=25&amp;q=answer&#43;go"`}, []string{"Answer 00"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			log := page(started, cookie, test.path)
			require.Equal(t, http.StatusOK, log.status)
			assert.Equal(t, test.entries, strings.Count(log.body, "<article>"))
			for _, want := range test.holds {
				assert.Contains(t, log.body, want)
			}
			for _, absent := range test.without {
				assert.NotContains(t, log.body, absent)
			}
		})
	}
}

func TestLogSearchKeepsTheEntriesThatHoldEveryWord(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, greeting, named(t, "shop"))).print <- needs(t, "Shop import finished. Ship it?", "Yes")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {waitForCard(t, started, cookie, "Shop import finished.")}, "q0other": {"Now reindex search."}}).status)
	next(t, turns)
	begin(t, turns, assign(t, started, cookie, greeting, named(t, "blog"))).print <- needs(t, "Blog draft ready. Publish it?", "Yes")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {waitForCard(t, started, cookie, "Blog draft ready.")}, "q0other": {"Publish the draft."}}).status)
	next(t, turns)

	for _, test := range []struct {
		name, query    string
		holds, without []string
	}{
		{"words from what was asked and from the answer, in any case", "DRAFT+publish", []string{"Publish the draft.", `value="DRAFT publish"`}, []string{"Now reindex search."}},
		{"the number of the task", "%232", []string{"Publish the draft.", "<span>#2</span>"}, []string{"Now reindex search."}},
		{"a word of the task's first line", "punctuation", []string{"Publish the draft.", "Now reindex search."}, nil},
		{"the folder the task ran in", "shop", []string{"Now reindex search."}, []string{"Publish the draft."}},
		{"a word both hold", "decision", []string{"Now reindex search.", "Publish the draft."}, nil},
		{"words no one entry holds together", "shop+draft", []string{"No entry matches your search."}, []string{"<article>", "Nothing is logged yet."}},
	} {
		t.Run(test.name, func(t *testing.T) {
			log := page(started, cookie, "/log?q="+test.query)
			require.Equal(t, http.StatusOK, log.status)
			for _, want := range test.holds {
				assert.Contains(t, log.body, want)
			}
			for _, absent := range test.without {
				assert.NotContains(t, log.body, absent)
			}
		})
	}
}

func TestLogFiltersByCause(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repository(t))
	begin(t, turns, id).print <- ""
	// The orchestrator is asked for a task to put claude's failure right, and finds none.
	next(t, turns).print <- typed(`{"text":"","dir":""}`)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {waitForCard(t, started, cookie, "exit status 22")}, "q0": {"Retry"}}).status)
	next(t, turns).print <- needs(t, "Shop import finished. Ship it?", "Yes")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {waitForCard(t, started, cookie, "Shop import finished.")}, "q0other": {"Now reindex search."}}).status)
	next(t, turns)

	for _, test := range []struct {
		name, query    string
		entries        int
		holds, without []string
	}{
		{"any cause", "", 2, []string{`<option value="">Any cause</option><option value="failed">run failed</option></select>`, "Now reindex search."}, nil},
		{"one cause", "cause=failed", 1, []string{"<span>failure</span> <span>#1</span> <span>by you</span> <span>run failed</span>", `<option value="failed" selected>run failed</option>`}, []string{"Now reindex search."}},
		{"a cause with a search", "cause=failed&q=reindex", 0, []string{"No entry matches your search."}, nil},
		{"a cause the log does not hold", "cause=tests", 0, []string{"No entry matches your search."}, []string{"Nothing is logged yet."}},
	} {
		t.Run(test.name, func(t *testing.T) {
			log := page(started, cookie, "/log?"+test.query)
			require.Equal(t, http.StatusOK, log.status)
			assert.Equal(t, test.entries, strings.Count(log.body, "<article>"))
			for _, want := range test.holds {
				assert.Contains(t, log.body, want)
			}
			for _, absent := range test.without {
				assert.NotContains(t, log.body, absent)
			}
		})
	}
}

// evaluating starts hq with a review of its work every few milliseconds, then closes a task in repo for it to review.
// It returns the review's turn, which nothing runs before a task has closed.
func evaluating(t *testing.T, turns <-chan turn, store, home, repo string) (site, string, turn) {
	t.Helper()
	started := start(t, store, home, "-evaluate", "20ms")
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repo)
	// The worker's turn has ended, and been counted, once its card is up.
	begin(t, turns, id).print <- ""
	// The orchestrator is asked for a task to put claude's failure right, and finds none.
	next(t, turns).print <- typed(`{"text":"","dir":""}`)
	waitForCard(t, started, cookie, "exit status 22")
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)
	return started, cookie, next(t, turns)
}

func TestReviewOfClosedTasksProposesTasksForTheUserToAdd(t *testing.T) {
	turns := agents(t)
	repo, _ := hub(t)
	started, cookie, review := evaluating(t, turns, t.TempDir(), t.TempDir(), repo)

	// The review is a turn with no tools. It is shown hq's rules, where it may propose, and each closed task with what it took.
	for _, flag := range []string{"--model\nclaude-fable-5-2\n", "--tools\n\n", "--no-session-persistence\n"} {
		assert.Contains(t, review.flags, flag)
	}
	// A proposal's first line leads its card and its phone alert, so it is asked for as one short plain sentence.
	assert.Contains(t, review.flags, "Begin text with one short sentence, on a line of its own, that tells the user in plain words")
	assert.True(t, strings.HasPrefix(review.stdin, "The rules hq gives its agents, as they are in hq's source, version "))
	assert.Contains(t, review.stdin, "- To each worker: You are a worker for hq")
	assert.Contains(t, review.stdin, "Directories you may propose a task in:\n- "+repo+"\n")
	assert.Contains(t, review.stdin, "Your last report: none, this is the first review.")
	// A repository on GitHub is named by its owner and name.
	assert.Regexp(t, "- In acme/greet, closed cancel by device, rules version [0-9a-f]{12}: 1 turns, sent back 0 times, cards waited 0s, \\$0.00. Task: "+greeting+"\n", review.stdin)
	assert.True(t, strings.HasSuffix(review.stdin, "\nReview hq's recent work.\n"))
	review.print <- typed(`{"report":"Tasks are canceled before their first turn ends.","proposals":[` +
		`{"text":"Say in the worker rules that a task can be canceled","dir":"` + repo + `","stops":"Tasks canceled before their first turn ends, 1 of 1"},{"text":"Somewhere new","dir":"/elsewhere"},` +
		`{"text":"  ","dir":"` + repo + `"},{"text":"Second","dir":"` + repo + `"},{"text":"Third","dir":"` + repo + `"},{"text":"Fourth","dir":"` + repo + `"}]}`)

	// Only a directory a task has used gets a proposal, and only the first three are kept.
	proposed := waitForCard(t, started, cookie, "Say in the worker rules that a task can be canceled")
	queue := page(started, cookie, "/").body
	assert.Contains(t, queue, "<legend>Add this task? Or type changes to it, and it is added with them.</legend>")
	assert.Contains(t, queue, `<button name="q0" value="Add task" class="recommended">Add task <em>Recommended</em><small>Adds it to your tasks.</small></button>`)
	assert.Contains(t, queue, `<button name="q0" value="Dismiss">Dismiss<small>Adds nothing. The next review is told you dismissed it.</small></button>`)
	assert.Contains(t, queue, "Third")
	assert.NotContains(t, queue, "Somewhere new")
	assert.NotContains(t, queue, "Fourth")
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, "<b>all repositories</b> <span>review of hq&#39;s work</span> <span>by the orchestrator</span>")
	assert.Contains(t, log, "Tasks are canceled before their first turn ends.")
	assert.Equal(t, 1, strings.Count(log, "<article>"))
	// What the proposal says should stop shows on its card and in the review's entry, and is no part of the task's text.
	assert.Contains(t, queue, `<p class="about">When it is done, this should stop: Tasks canceled before their first turn ends, 1 of 1</p>`)
	assert.Contains(t, log, "Proposed, in acme/greet:\nSay in the worker rules that a task can be canceled\nWhen it is done, this should stop: Tasks canceled before their first turn ends, 1 of 1")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {proposed}, "q0": {"Add task"}}).status)

	// The task has the proposal's id. Its work comes to the user even when the judge passes it.
	worker := begin(t, turns, proposed)
	assert.Equal(t, "Say in the worker rules that a task can be canceled", worker.stdin)
	commit(t, worker.dir, "greet.go", "package greet\n\nconst Greeting = \"Hello!\"\n")
	worker.print <- typed(doneResult)
	next(t, turns).print <- typed(passed)
	waitForCard(t, started, cookie, "Not merged: hq proposed this task itself, so its work merges only with you.")
	assert.Contains(t, page(started, cookie, "/log").body, "<span>proposal</span> <span>by you</span>")
	assert.Empty(t, turns)
}

func TestReviewIsToldHowManyTasksMergedWithNoHelpFromTheUser(t *testing.T) {
	turns := agents(t)
	repo, _ := hub(t)
	started := start(t, t.TempDir(), t.TempDir(), "-evaluate", "0")
	cookie := pair(t, started)
	merged := func(id string) {
		require.Eventually(t, func() bool {
			stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
			return err == nil && strings.Contains(string(stored), "by: orchestrator\nanswer: Accept\n")
		}, patience, tick)
	}
	// One task hq merges with no card at all.
	alone := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, alone)
	commit(t, worker.dir, "greet.go", greetingCode)
	worker.print <- typed(greetingDone)
	next(t, turns).print <- typed(passed)
	merged(alone)
	// One hq merges after the user answered its worker's question.
	helped := assign(t, started, cookie, greeting, repo)
	begin(t, turns, helped).print <- typed(askResult)
	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)
	worker = next(t, turns)
	commit(t, worker.dir, "farewell.go", "package greet\n\nconst Farewell = \"Bye.\"\n")
	worker.print <- typed(greetingDone)
	next(t, turns).print <- typed(passed)
	merged(helped)
	// And one the user canceled.
	canceled := assign(t, started, cookie, greeting, repo)
	worker = begin(t, turns, canceled)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, canceled).status)
	stopped(t, worker)

	require.Equal(t, http.StatusSeeOther, await(t, reviewNow(started, cookie)).status)
	review := next(t, turns)
	assert.Contains(t, review.stdin, "Of the 3 tasks closed since your last review, 1 merged by hq's own rule with no card the user answered.")
	review.print <- typed(`{"report":"One task needed the user's answer.","proposals":[]}`)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/log").body, `<p class="answer">1 of 3 tasks merged with no help from you. One task needed the user&#39;s answer.</p>`)
	}, patience, tick)
	assert.Empty(t, turns)
}

func TestDigestTellsWhatClosedSinceTheLastOne(t *testing.T) {
	turns := agents(t)
	store, home, repo, counted := t.TempDir(), t.TempDir(), repository(t), filepath.Join(t.TempDir(), "read")
	goals(t, repo, counted, "The greeting is in French")
	started := start(t, store, home, "-repo", repo)
	cookie := pair(t, started)
	readings(t, counted, 1)
	_, worker := goalWorker(t, turns)
	commit(t, worker.dir, "greeting.txt", "Bonjour !\n")
	finish(t, started, cookie, worker)
	readings(t, counted, 2)
	canceled := assign(t, started, cookie, greeting, repo)
	worker = begin(t, turns, canceled)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, canceled).status)
	stopped(t, worker)
	require.Equal(t, 0, started.stop())

	// Started past the digest's time with no digest yet, hq tells of what closed, newest first, and the goal it met.
	started = start(t, store, home, "-repo", repo, "-digest", "1ns")
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/log").body, `<p class="answer">2 tasks closed, 1 goal met</p>`)
	}, patience, tick)
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, "<b>hq</b> <span>digest</span>")
	assert.Contains(t, log, "<pre>#2 "+filepath.Base(repo)+" canceled by you: "+greeting+"\n\n"+
		"#1 "+filepath.Base(repo)+" merged on your Accept: The greeting is in French\nGoal met: The greeting is in French</pre>")
	// A long task is told up to its last whole word that fits.
	long := strings.Repeat("Greet each reader in French. ", 12)
	later := assign(t, started, cookie, long, repo)
	worker = begin(t, turns, later)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, later).status)
	stopped(t, worker)
	require.Equal(t, 0, started.stop())
	// The next digest's time is set to now, after the first digest went.
	midnight := time.Date(time.Now().Year(), time.Now().Month(), time.Now().Day(), 0, 0, 0, 0, time.Local)

	started = start(t, store, home, "-repo", repo, "-digest", time.Since(midnight).String())

	// It tells only of what closed since the first.
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/log").body, `<p class="answer">1 task closed</p>`)
	}, patience, tick)
	assert.Contains(t, page(started, cookie, "/log").body, "<pre>#3 "+filepath.Base(repo)+" canceled by you: "+
		strings.Repeat("Greet each reader in French. ", 10)+"Greet…</pre>")
}

func TestDigestTellsOfEachReviewOfHqsWork(t *testing.T) {
	turns := agents(t)
	store, home, repo := t.TempDir(), t.TempDir(), repository(t)
	started, cookie, review := evaluating(t, turns, store, home, repo)
	review.print <- typed(`{"report":"Tasks are canceled before their first turn ends.","proposals":[` +
		`{"text":"Say in the worker rules that a task can be canceled","dir":"` + repo + `"}]}`)
	waitForCard(t, started, cookie, "Say in the worker rules that a task can be canceled")
	require.Equal(t, 0, started.stop())

	started = start(t, store, home, "-evaluate", "0", "-digest", "1ns")

	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/log").body, `<p class="answer">1 task closed, 1 review ran</p>`)
	}, patience, tick)
	assert.Regexp(t, "Review of hq&#39;s work at [0-9]{1,2}:[0-9]{2} [AP]M: 0 of 1 tasks merged with no help from you. Tasks are canceled before their first turn ends.\n"+
		"Tasks proposed: 1.</pre>", page(started, cookie, "/log").body)
}

func TestDigestTellsOfEachLoopThatRan(t *testing.T) {
	_, loops := fakes(t, loopAsk)
	store, home, repo, counted := t.TempDir(), t.TempDir(), repository(t), filepath.Join(t.TempDir(), "read")
	goals(t, repo, counted)
	started := start(t, store, home, "-repo", repo, "-evaluate", "0")
	cookie := pair(t, started)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<b>"+filepath.Base(repo)+"</b> <span>1 goal, 1 met</span>")
	}, patience, tick)
	require.Equal(t, http.StatusSeeOther, await(t, reviewNow(started, cookie)).status)
	for range 3 {
		next(t, loops).print <- typed(`{"text":"","budget":0}`)
	}
	require.Eventually(t, func() bool { return strings.Count(page(started, cookie, "/log").body, "<span>loop</span>") == 3 }, patience, tick)
	require.Equal(t, 0, started.stop())

	started = start(t, store, home, "-repo", repo, "-evaluate", "0", "-digest", "1ns")

	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/log").body, `<p class="answer">3 loops ran</p>`)
	}, patience, tick)
	assert.Regexp(t, filepath.Base(repo)+" at [0-9]{1,2}:[0-9]{2} [AP]M: The security loop found nothing worth a task.", page(started, cookie, "/log").body)
}

func TestDigestSaysHowOftenTheJudgeAgreedWithTheUserThisWeek(t *testing.T) {
	const (
		passedIt   = `{"meets":true,"nothing_extra":true,"low_risk":true,"certain":true,"why":"It does what was asked."}`
		turnedDown = `{"meets":false,"nothing_extra":true,"low_risk":true,"certain":true,"why":"It misses a period."}`
	)
	for _, test := range []struct {
		name string
		// lose takes the history out of reach.
		lose         bool
		answer, line string
	}{
		{"Agreement", false, "1 task closed, 3 verdicts of yours on the judge", "This week the judge agreed with you on 1 of your 3 verdicts on it. It passed 1 piece of work you then turned down."},
		{"HistoryOutOfReach", true, "1 task closed", "hq could not read or write the judge&#39;s history, so it may not have kept every verdict. What went wrong: "},
	} {
		t.Run(test.name, func(t *testing.T) {
			past := history(t)
			hour, days := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), time.Now().AddDate(0, 0, -8).UTC().Format(time.RFC3339)
			for _, verdict := range []struct{ id, verdict, rest string }{
				{"20261201T100000Z-AAAAAAAA", passedIt, `"agrees":false,"words":"Not done.","replied":"` + days + `"`},
				{"20261224T100000Z-BBBBBBBB", passedIt, `"agrees":true,"words":"Thanks.","replied":"` + hour + `"`},
				{"20261225T100000Z-CCCCCCCC", passedIt, `"agrees":false,"words":"Not done.","replied":"` + hour + `"`},
				{"20261226T100000Z-DDDDDDDD", turnedDown, `"agrees":false,"words":"It was fine.","replied":"` + hour + `"`},
				{"20261227T100000Z-EEEEEEEE", passedIt, `"words":""`},
			} {
				remember(t, past, "answers/"+verdict.id+".json", `{"session":"s","turns":1,"checklist":[],"verdict":`+verdict.verdict+`,"rules":"r",`+verdict.rest+`}`)
			}
			if test.lose {
				require.NoError(t, os.RemoveAll(past))
			}
			turns := agents(t)
			store, home := t.TempDir(), t.TempDir()
			repo, _ := hosted(t, "git@github.com:smantic/greet.git")
			started := start(t, store, home, "-evaluate", "0")
			cookie := pair(t, started)
			id := assign(t, started, cookie, greetingTask, repo)
			worker := begin(t, turns, id)
			require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)
			stopped(t, worker)
			require.Equal(t, 0, started.stop())

			started = start(t, store, home, "-evaluate", "0", "-digest", "1ns")

			require.Eventually(t, func() bool {
				return strings.Contains(page(started, cookie, "/log").body, `<p class="answer">`+test.answer+`</p>`)
			}, patience, tick)
			assert.Contains(t, page(started, cookie, "/log").body, test.line)
		})
	}
}

func TestNextReviewIsShownWhatEachProposalWasToStop(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir(), "-evaluate", "0")
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repo)
	begin(t, turns, id).print <- ""
	next(t, turns).print <- typed(`{"text":"","dir":""}`)
	waitForCard(t, started, cookie, "exit status 22")
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)
	require.Equal(t, http.StatusSeeOther, await(t, reviewNow(started, cookie)).status)
	next(t, turns).print <- typed(`{"report":"One task, canceled.","proposals":[{"text":"Add a lint step","dir":"` + repo + `","stops":"Work sent back for lint, 1 of 1 tasks"},{"text":"Drop the old script","dir":"` + repo + `","stops":""}]}`)
	lint, old := waitForCard(t, started, cookie, "Add a lint step"), waitForCard(t, started, cookie, "Drop the old script")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {old}, "q0": {"Dismiss"}}).status)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {lint}, "q0": {"Add task"}}).status)
	begin(t, turns, lint)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, lint).status)

	// A tap while the first review still lets go is told one runs, and starts nothing.
	require.Eventually(t, func() bool { return await(t, reviewNow(started, cookie)).location == "/log?reviewed=started" }, patience, tick)
	review := next(t, turns)

	// Each earlier proposal is shown with what it was to stop and how its task stands.
	assert.Contains(t, review.stdin, "- the user answered Add task, in "+repo+": Add a lint step\n  It was to stop: Work sent back for lint, 1 of 1 tasks. Its task closed with cancel by device.\n")
	assert.Contains(t, review.stdin, "- the user answered Dismiss, in "+repo+": Drop the old script\n")
	review.print <- typed(`{"report":"Lint still fails.","proposals":[]}`)
	require.Eventually(t, func() bool { return strings.Contains(page(started, cookie, "/log").body, "Lint still fails.") }, patience, tick)
	assert.Empty(t, turns)
}

func TestProposalIsOnTheQueueAgainAfterARestart(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	store, home := t.TempDir(), t.TempDir()
	started, cookie, review := evaluating(t, turns, store, home, repo)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
	review.print <- typed(`{"report":"Two fixes.","proposals":[{"text":"Add a lint step","dir":"` + repo + `"},{"text":"Drop the old script","dir":"` + repo + `"}]}`)
	for _, proposed := range []string{waitForCard(t, started, cookie, "Add a lint step"), waitForCard(t, started, cookie, "Drop the old script")} {
		recorded(t, filepath.Join(store, "asks", proposed+".md"))
	}
	require.Len(t, device.received(), 2)
	require.Zero(t, started.stop())

	// The device stays paired across the restart, and its devices were told of both cards once.
	again := start(t, store, home, "-evaluate", "0")
	lint, old := waitForCard(t, again, cookie, "Add a lint step"), waitForCard(t, again, cookie, "Drop the old script")
	assert.Len(t, device.received(), 2)

	require.Equal(t, http.StatusSeeOther, tap(again, cookie, url.Values{"id": {old}, "q0": {"Dismiss"}}).status)
	// A task taken beside another open one in its repository runs once the orchestrator has put them in order.
	begin(t, turns, assign(t, again, cookie, "Rename the script", repo))
	require.Equal(t, http.StatusSeeOther, tap(again, cookie, url.Values{"id": {lint}, "q0other": {"Use golangci-lint"}}).status)

	// Words typed on the card are added to the task as changes asked for. A dismissed proposal adds nothing.
	assert.Equal(t, "Add a lint step\n\nChanges you asked for:\nUse golangci-lint", begin(t, turns, lint).stdin)
	_, err := os.Stat(filepath.Join(store, "tasks", old+".md"))
	require.ErrorIs(t, err, os.ErrNotExist)
	assert.Contains(t, page(again, cookie, "/log").body, `<p class="answer">Dismiss</p>`)
	assert.Empty(t, turns)
}

func TestCardSaysHowLongItHasWaitedInWords(t *testing.T) {
	for _, test := range []struct {
		name string
		ago  time.Duration
		want string
	}{
		{name: "a card made over a minute ago says one minute", ago: 90 * time.Second, want: "<time>waiting 1 minute</time>"},
		{name: "a card made hours ago says its whole hours", ago: 3*time.Hour + 20*time.Minute, want: "<time>waiting 3 hours</time>"},
		{name: "a card made over a day ago says one day", ago: 26 * time.Hour, want: "<time>waiting 1 day</time>"},
		{name: "a card made days ago says its days", ago: 5 * 24 * time.Hour, want: "<time>waiting 5 days</time>"},
	} {
		t.Run(test.name, func(t *testing.T) {
			agents(t)
			repo := repository(t)
			store := t.TempDir()
			// An earlier review proposed this task that long ago, and the proposal still waits on the user.
			id := uuid.New().String()
			made := time.Now().Add(-test.ago).UTC().Format(time.RFC3339)
			require.NoError(t, os.MkdirAll(filepath.Join(store, "asks"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(store, "asks", id+".md"), []byte("---\nid: "+id+
				"\nkind: proposal\nsession: evaluation-earlier\ndir: "+repo+"\ncreated: "+made+
				"\nby: orchestrator\n---\n\nAdd a lint step\n"), 0o600))
			started := start(t, store, t.TempDir(), "-evaluate", "0")

			waitForCard(t, started, pair(t, started), "Add a lint step", test.want)
		})
	}
}

func TestTaskSaysInWordsHowOftenItsWorkWasSentBack(t *testing.T) {
	for _, test := range []struct {
		name string
		sent string
		want string
	}{
		{name: "work sent back once says once", sent: "1", want: "<span>sent back once</span>"},
		{name: "work sent back more often says how many times", sent: "2", want: "<span>sent back 2 times</span>"},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := t.TempDir()
			// A task that closed earlier, whose work hq sent back to its worker that often.
			id := uuid.New().String()
			require.NoError(t, os.MkdirAll(filepath.Join(store, "tasks"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(store, "tasks", id+".md"), []byte("---\nid: "+id+
				"\nkind: task\ndir: "+repository(t)+"\ncreated: 2026-12-24T09:00:00Z\nanswered: 2026-12-24T11:00:00Z"+
				"\nby: device\nanswer: Accept\nturns: 3\nsent: "+test.sent+"\n---\n\nFix the typo\n"), 0o600))
			started := start(t, store, t.TempDir())

			assert.Contains(t, page(started, pair(t, started), "/tasks").body, "<span>3 turns</span> "+test.want)
		})
	}
}

// reviewNow taps the Log page's button that runs the review of hq's work.
func reviewNow(started site, cookie string) <-chan reply {
	sent := make(chan reply, 1)
	go func() {
		sent <- request(context.Background(), http.MethodPost, started.url+"/log", "Cookie", cookie, url.Values{"review": {"1"}}.Encode())
	}()
	return sent
}

func TestReviewRunsAtTheUsersTap(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	// With the schedule off, the review runs only at a tap.
	started := start(t, t.TempDir(), t.TempDir(), "-evaluate", "0")
	cookie := pair(t, started)
	assert.Contains(t, page(started, cookie, "/log").body, `<button name="review" value="1" class="quiet">Look for improvements now</button>`)
	nothing := await(t, reviewNow(started, cookie))
	assert.Equal(t, http.StatusConflict, nothing.status)
	assert.Contains(t, nothing.body, "no task has closed and no repository with goals has changed since the last review")

	id := assign(t, started, cookie, greeting, repo)
	begin(t, turns, id).print <- ""
	next(t, turns).print <- typed(`{"text":"","dir":""}`)
	waitForCard(t, started, cookie, "exit status 22")
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)

	// The tap is told the review started while its turn still runs.
	sent := await(t, reviewNow(started, cookie))
	require.Equal(t, http.StatusSeeOther, sent.status)
	assert.Contains(t, page(started, cookie, sent.location).body, `<p class="notice" role="status">The review started. Its report shows here in a few minutes.</p>`)
	review := next(t, turns)
	assert.Contains(t, review.stdin, "closed cancel by device")
	assert.True(t, strings.HasSuffix(review.stdin, "\nReview hq's recent work.\n"))
	// A second tap while the first review runs starts no run of its own, and is told one runs.
	busy := await(t, reviewNow(started, cookie))
	require.Equal(t, http.StatusSeeOther, busy.status)
	assert.Contains(t, page(started, cookie, busy.location).body, `<p class="notice" role="status">A review is already running. Its report shows here when it is done.</p>`)
	review.print <- typed(`{"report":"One task, canceled.","proposals":[{"text":"Add a lint step","dir":"` + repo + `"}]}`)
	waitForCard(t, started, cookie, "Add a lint step")

	log := page(started, cookie, "/log").body
	assert.NotContains(t, log, `class="notice"`)
	assert.Contains(t, log, "<b>all repositories</b> <span>review of hq&#39;s work</span> <span>by the orchestrator</span>")
	assert.Contains(t, log, "One task, canceled.")
	// The task it reviewed is not reviewed again, once that review lets go.
	require.Eventually(t, func() bool { return await(t, reviewNow(started, cookie)).status == http.StatusConflict }, patience, tick)
	assert.Empty(t, turns)
}

func TestLoopsReadEachRepositoryWithGoalsAndProposeAnIdeaWithItsBudget(t *testing.T) {
	turns, loops := fakes(t, loopAsk)
	repo, counted := repository(t), filepath.Join(t.TempDir(), "read")
	goals(t, repo, counted)
	written, err := os.ReadFile(filepath.Join(repo, "goals.md"))
	require.NoError(t, err)
	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo, "-evaluate", "0")
	cookie := pair(t, started)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<b>"+filepath.Base(repo)+"</b> <span>1 goal, 1 met</span>")
	}, patience, tick)
	// A tap while the last run still ends is told one runs, and starts nothing.
	starts := func() bool { return await(t, reviewNow(started, cookie)).location == "/log?reviewed=started" }

	// With no task closed, a tap starts only the loops: one for each of design and UX, readable code and security.
	require.Equal(t, http.StatusSeeOther, await(t, reviewNow(started, cookie)).status)
	read := map[string]turn{}
	for range 3 {
		loop := next(t, loops)
		// Each reads its own clone of the repository's latest commit, with tools that only read, no settings, no saved
		// session and a spend of its own.
		for _, flag := range []string{"--model\nclaude-fable-5-2\n", "--safe-mode\n", "--tools\nRead,Grep,Glob\n", "--no-session-persistence\n", "--max-budget-usd\n2.00\n", "Look only for "} {
			assert.Contains(t, loop.flags, flag)
		}
		assert.Contains(t, loop.flags, "Begin text with one short sentence, on a line of its own, that tells the user in plain words")
		assert.NotEqual(t, repo, loop.dir)
		cloned, err := os.ReadFile(filepath.Join(loop.dir, "goals.md"))
		require.NoError(t, err)
		assert.Equal(t, written, cloned)
		assert.True(t, strings.HasPrefix(loop.stdin, "Repository: "+filepath.Base(repo)+"\n\nThe user's principles:\n"))
		assert.Contains(t, loop.stdin, "Ideas proposed in this repository before, newest first, and what came of them:\nnone yet\n")
		for _, looks := range []string{"harder to use for the person at the screen", "harder to read or change", "could be misused or leak"} {
			if strings.Contains(loop.flags, looks) {
				read[looks] = loop
			}
		}
	}
	require.Len(t, read, 3)
	read["harder to use for the person at the screen"].print <- typed(`{"text":"Say on the Tasks page what each button does","budget":3}`)
	read["harder to read or change"].print <- typed(`{"text":"","budget":0}`)
	read["could be misused or leak"].print <- ""

	// The idea is a card for the user to add, with the budget its loop recommends.
	proposed := waitForCard(t, started, cookie, "Say on the Tasks page what each button does")
	queue := page(started, cookie, "/").body
	assert.Contains(t, queue, "<legend>Add this task? Or type changes to it, and it is added with them.</legend>")
	assert.Contains(t, queue, `<p class="about">If you add it, it may cost $3.</p>`)
	require.Eventually(t, func() bool { return strings.Count(page(started, cookie, "/log").body, "<span>loop</span>") == 3 }, patience, tick)
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, `<p class="answer">The design and UX loop proposed a task.</p>`)
	assert.Contains(t, log, `<p class="answer">The readable code loop found nothing worth a task.</p>`)
	assert.Contains(t, log, `<p class="answer">The security loop did not run. Its next run reads the same commit.</p>`)
	// A loop's line in the Log says what it read in words. The commit is under it.
	assert.Contains(t, log, `<p class="about">Read the latest commit of the branch.</p>`)
	assert.Contains(t, log, `<p class="about">Tried to read the latest commit of the branch.</p>`)
	assert.Contains(t, log, ".\n\nWhat went wrong: ")

	// Only the loop that did not run reads the same commit again.
	require.Eventually(t, starts, patience, tick)
	again := next(t, loops)
	assert.Contains(t, again.flags, "could be misused or leak")
	again.print <- typed(`{"text":"","budget":0}`)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/log").body, `<p class="answer">The security loop found nothing worth a task.</p>`)
	}, patience, tick)
	assert.Empty(t, loops)

	// A commit each loop has read is not read again, so a tap with nothing new runs nothing.
	require.Eventually(t, func() bool { return await(t, reviewNow(started, cookie)).status == http.StatusConflict }, patience, tick)
	nothing := await(t, reviewNow(started, cookie))
	assert.Contains(t, nothing.body, "no task has closed and no repository with goals has changed since the last review")
	assert.Empty(t, loops)

	// A new commit is read again, and each loop is shown the idea already proposed there.
	commit(t, repo, "README.md", "Greets the user.\n")
	require.Eventually(t, starts, patience, tick)
	for range 3 {
		loop := next(t, loops)
		assert.Contains(t, loop.stdin, "- not answered yet, in "+repo+": Say on the Tasks page what each button does\n")
		loop.print <- typed(`{"text":"","budget":0}`)
	}

	// The task added from the card keeps that budget.
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {proposed}, "q0": {"Add task"}}).status)
	worker := begin(t, turns, proposed)
	assert.Equal(t, "Say on the Tasks page what each button does", worker.stdin)
	assert.Contains(t, page(started, cookie, "/tasks").body, "used $0 of $3")
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, proposed).status)
	stopped(t, worker)
	assert.Empty(t, turns)
}

func TestLoopsLookOnlyAtTheFolderWhoseGoalsAreWorked(t *testing.T) {
	_, loops := fakes(t, loopAsk)
	counted := filepath.Join(t.TempDir(), "read")
	bank(t, counted)
	started := start(t, t.TempDir(), t.TempDir(), "-evaluate", "0")
	cookie := pair(t, started)
	require.Equal(t, http.StatusSeeOther, pursue(started, "Cookie", cookie, "acme/bank/apps/wallet").status)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<b>bank/apps/wallet</b> <span>1 goal, 1 met</span>")
	}, patience, tick)

	require.Equal(t, http.StatusSeeOther, await(t, reviewNow(started, cookie)).status)

	// Each loop is told that only the wallet's folder is worked, and where its goals are.
	for range 3 {
		loop := next(t, loops)
		assert.True(t, strings.HasPrefix(loop.stdin, "Repository: bank, only the project in its folder apps/wallet, "+
			"whose goals are in apps/wallet/goals.md\n\nThe user's principles:\n"))
		loop.print <- typed(`{"text":"","budget":0}`)
	}
	require.Eventually(t, func() bool { return strings.Count(page(started, cookie, "/log").body, "<span>loop</span>") == 3 }, patience, tick)
}

func TestLoopsEachReadTheBranchOfARepositoryOnGitHubAsItIsThere(t *testing.T) {
	_, loops := fakes(t, loopAsk)
	repo, bare := hub(t)
	counted, elsewhere := filepath.Join(t.TempDir(), "read"), t.TempDir()
	goals(t, repo, counted)
	require.NoError(t, exec.Command("git", "-C", repo, "push", "-q", "origin", "main").Run())
	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo, "-evaluate", "0")
	cookie := pair(t, started)
	readings(t, counted, 1)
	// The branch moves on GitHub after hq last fetched it.
	require.NoError(t, exec.Command("git", "clone", "-q", "-b", "main", bare, elsewhere).Run())
	commit(t, elsewhere, "README.md", "Greets the user.\n")
	require.NoError(t, exec.Command("git", "-C", elsewhere, "push", "-q", "origin", "main").Run())

	require.Eventually(t, func() bool { return await(t, reviewNow(started, cookie)).status == http.StatusSeeOther }, patience, tick)

	// Every loop reads the branch as it is there now.
	for range 3 {
		loop := next(t, loops)
		assert.FileExists(t, filepath.Join(loop.dir, "README.md"))
		loop.print <- typed(`{"text":"","budget":0}`)
	}
	require.Eventually(t, func() bool { return strings.Count(page(started, cookie, "/log").body, "<span>loop</span>") == 3 }, patience, tick)
}

func TestLoopsWhoseBranchCannotBeFetched(t *testing.T) {
	for _, test := range []struct {
		name string
		// failure is what git prints when a fetch of origin fails, and once whether only the first fetch fails.
		failure string
		once    bool
		logged  string
	}{
		// Git moves a ref only from the value it read, which an overlapping fetch in the same repository may have moved.
		{"a fetch another fetch raced is tried again", "error: cannot lock ref 'refs/remotes/origin/main': is at 3c5faa5 but expected c9b34e6", true, "found nothing worth a task."},
		{"a fetch GitHub refuses is logged", "fatal: unable to access 'https://github.com/acme/greet.git/': The requested URL returned error: 403", false, "did not run, as its branch could not be read. Its next run reads it again."},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, loops := fakes(t, loopAsk)
			repo, _ := hub(t)
			counted := filepath.Join(t.TempDir(), "read")
			goals(t, repo, counted)
			require.NoError(t, exec.Command("git", "-C", repo, "push", "-q", "origin", "main").Run())
			real, err := exec.LookPath("git")
			require.NoError(t, err)
			bin, armed, failed := t.TempDir(), filepath.Join(t.TempDir(), "armed"), filepath.Join(t.TempDir(), "failed")
			again := ""
			if test.once {
				again = ` && [ ! -f "` + failed + `" ]`
			}
			require.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\n"+
				`case " $* " in *" fetch -q origin "*) if [ -f "`+armed+`" ]`+again+`; then touch "`+failed+`"; echo "`+test.failure+`" >&2; exit 1; fi ;; esac`+"\n"+
				`exec "`+real+`" "$@"`+"\n"), 0o700))
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			started := start(t, t.TempDir(), t.TempDir(), "-repo", repo, "-evaluate", "0")
			cookie := pair(t, started)
			require.Eventually(t, func() bool {
				return strings.Contains(page(started, cookie, "/tasks").body, "<span>1 goal, 1 met</span>")
			}, patience, tick)
			require.NoError(t, os.WriteFile(armed, nil, 0o600))

			// The loops run once, as at the daily review, which comes again only the next day.
			require.Equal(t, "/log?reviewed=started", await(t, reviewNow(started, cookie)).location)

			if test.once {
				for range 3 {
					next(t, loops).print <- typed(`{"text":"","budget":0}`)
				}
			}
			require.Eventually(t, func() bool { return strings.Count(page(started, cookie, "/log").body, "<span>loop</span>") == 3 }, patience, tick)
			log := page(started, cookie, "/log").body
			for _, loop := range []string{"design and UX", "readable code", "security"} {
				assert.Contains(t, log, `<p class="answer">The `+loop+` loop `+test.logged+`</p>`)
			}
			assert.FileExists(t, failed)
			assert.Empty(t, loops)
		})
	}
}

func TestLoopsLeaveARepositoryWhoseShareIsUsedUp(t *testing.T) {
	turns, loops := fakes(t, loopAsk)
	repo, counted, week := repository(t), filepath.Join(t.TempDir(), "read"), time.Now().Add(72*time.Hour).Truncate(time.Second).UTC()
	goals(t, repo, counted)
	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo, "-evaluate", "0")
	cookie := pair(t, started)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<b>"+filepath.Base(repo)+"</b> <span>1 goal, 1 met</span>")
	}, patience, tick)
	// A task there costs $3, which uses its share of 5% once the week is measured at about $43, and stays open on its
	// question.
	id := assign(t, started, cookie, greetingTask, repo)
	begin(t, turns, id).print <- limits(0.1, week) + "\n" + limits(0.16, week) + "\n" + costing(greetingAsk, "3")
	waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, repo, "", "5").status)

	nothing := await(t, reviewNow(started, cookie))
	assert.Equal(t, http.StatusConflict, nothing.status)
	assert.Empty(t, loops)

	// Raised, the share lets the loops read it.
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, repo, "5", "20").status)
	require.Equal(t, "/log?reviewed=started", await(t, reviewNow(started, cookie)).location)
	for range 3 {
		next(t, loops).print <- typed(`{"text":"","budget":0}`)
	}
	assert.Empty(t, turns)
}

func TestTrialOfAChangeToTheJudgesRulesIsProposedOnlyWhenItAgreesWithTheUserMore(t *testing.T) {
	const (
		passedIt   = `{"meets":true,"nothing_extra":true,"low_risk":true,"certain":true,"why":"It does what was asked."}`
		turnedDown = `{"meets":false,"nothing_extra":true,"low_risk":true,"certain":true,"why":"It misses a period."}`
	)
	// The user's verdicts on the judge, oldest first: it caught wrong work, then turned down right work, then passed
	// wrong work. The rules agree with the user on the first alone.
	kept := []struct{ id, verdict, agrees string }{
		{"20261224T100000Z-AAAAAAAA", turnedDown, "true"},
		{"20261225T100000Z-BBBBBBBB", turnedDown, "false"},
		{"20261226T100000Z-CCCCCCCC", passedIt, "false"},
	}
	for _, test := range []struct {
		name string
		// again is the judge's verdict under the change on each, newest first.
		again    []string
		found    string
		answer   string
		proposed bool
	}{
		{"AgreesMore", []string{turnedDown, passedIt, turnedDown}, "The rules agreed with you on 1 of them, and the change would have on 3. Of the work the rules caught, the change passed 0.", "A change to the judge&#39;s rules was tried, and proposed.", true},
		{"AgreesNoMore", []string{passedIt, turnedDown, turnedDown}, "The rules agreed with you on 1 of them, and the change would have on 1. Of the work the rules caught, the change passed 0.", "A change to the judge&#39;s rules was tried, and not proposed.", false},
		{"PassesWorkTheRulesCaught", []string{turnedDown, passedIt, passedIt}, "The rules agreed with you on 1 of them, and the change would have on 2. Of the work the rules caught, the change passed 1.", "A change to the judge&#39;s rules was tried, and not proposed.", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			past := history(t)
			for at, verdict := range kept {
				remember(t, past, "answers/"+verdict.id+".json", `{"session":"s","turns":1,"checklist":[],"verdict":`+verdict.verdict+
					`,"rules":"`+judge.Version(judge.Rules)+`","agrees":`+verdict.agrees+`,"words":"Words `+strconv.Itoa(at)+`."}`)
				remember(t, past, "prompts/"+verdict.id, `{"type":"user","message":{"role":"user","content":[{"type":"text","text":"Work `+verdict.id+`"}]}}`+"\n")
			}
			turns := agents(t)
			repo, _ := hosted(t, "git@github.com:smantic/dotfiles.git")
			started := start(t, t.TempDir(), t.TempDir(), "-evaluate", "0")
			cookie := pair(t, started)
			// The task in the repository that holds the judge's rules stays open on its worker's turn.
			begin(t, turns, assign(t, started, cookie, greetingTask, repo))

			require.Equal(t, http.StatusSeeOther, await(t, reviewNow(started, cookie)).status)

			// The change is written from the rules and the verdicts the user said were wrong, between the turn's markers.
			draft := next(t, turns)
			assert.True(t, strings.HasSuffix(draft.stdin, "\nWrite the judge's rules again with one change.\n"))
			assert.Contains(t, draft.stdin, "\n"+judge.Rules+"\n")
			assert.Contains(t, draft.stdin, "Then the user wrote: Words 2.\n")
			assert.Contains(t, draft.stdin, "Then the user wrote: Words 1.\n")
			assert.NotContains(t, draft.stdin, "Words 0.")
			// The rules are one paragraph of the judge's agent file, so a change written as two is tried as one.
			draft.print <- typed(`{"rules":"Hold every sentence\n\nto its period.","why":"The judge holds punctuation to the letter."}`)
			// Each verdict is judged again, newest first, from what the judge read then, by the changed rules.
			for at, verdict := range slices.Backward(kept) {
				again := next(t, turns)
				assert.Contains(t, again.flags, "--input-format\nstream-json\n")
				assert.Contains(t, again.flags, "--system-prompt\nHold every sentence to its period.\n")
				assert.Equal(t, `{"type":"user","message":{"role":"user","content":[{"type":"text","text":"Work `+verdict.id+`"}]}}`+"\n", again.stdin)
				again.print <- typed(test.again[len(kept)-1-at])
			}

			require.Eventually(t, func() bool { return strings.Contains(page(started, cookie, "/log").body, test.answer) }, patience, tick)
			assert.Contains(t, page(started, cookie, "/log").body, test.found)
			// Once the run is over, a tap runs nothing: the same verdicts are not tried again.
			require.Eventually(t, func() bool { return await(t, reviewNow(started, cookie)).status == http.StatusConflict }, patience, tick)
			queue := page(started, cookie, "/").body
			assert.Equal(t, test.proposed, strings.Contains(queue, "Change the judge&#39;s rules so it agrees with you more often."))
			assert.Equal(t, test.proposed, strings.Contains(queue, "Hold every sentence to its period."))
			assert.Empty(t, turns)
		})
	}
}

func TestReviewThatFailsIsLoggedAndItsTasksAreReviewedNextTime(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started, cookie, review := evaluating(t, turns, t.TempDir(), t.TempDir(), repo)

	review.print <- ""

	again := next(t, turns)
	assert.Contains(t, again.stdin, "Your last report: none, this is the first review.")
	assert.Contains(t, again.stdin, "closed cancel by device")
	assert.Contains(t, page(started, cookie, "/log").body, "<span>review of hq&#39;s work</span> <span>by the orchestrator</span> <span>a tool failed</span>")
	// It says what comes next. What failed is inside the entry.
	failed := page(started, cookie, "/log").body
	assert.Contains(t, failed, `<p class="answer">The review did not run. The next review reads these tasks too.</p>`)
	assert.Contains(t, failed, `<p class="about">Tried to review each task closed since the last review, 1 in all.</p>`)
	assert.Contains(t, failed, "\n\nWhat went wrong: claude: exit status 22")
	again.print <- typed(`{"report":"Nothing recurs.","proposals":[]}`)

	// Once a review has run, the next one waits for a task to close after it.
	require.Eventually(t, func() bool { return strings.Contains(page(started, cookie, "/log").body, "Nothing recurs.") }, patience, tick)
	assert.Empty(t, turns)
}

// waited stores a proposal an earlier review made the given days ago, which still waits on the user.
func waited(t *testing.T, store, dir, text, stops string, days int) string {
	t.Helper()
	id := uuid.New().String()
	require.NoError(t, os.MkdirAll(filepath.Join(store, "asks"), 0o700))
	made := time.Now().UTC().AddDate(0, 0, -days).Format(time.RFC3339)
	stored := "---\nid: " + id + "\nkind: proposal\nsession: evaluation-earlier\ndir: " + dir + "\ncreated: " + made +
		"\nby: orchestrator\nstops: " + stops + "\n---\n\n" + text + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(store, "asks", id+".md"), []byte(stored), 0o600))
	return id
}

func TestReviewChecksEachProposalThatHasWaitedMoreThanThreeDays(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	store := t.TempDir()
	lint := waited(t, store, repo, "Add a lint step", "Work sent back for lint, 3 of 10 tasks", 5)
	script := waited(t, store, repo, "Drop the old script", "Tasks that ran the old script, 2 of 10", 5)
	flaky := waited(t, store, repo, "Fix the flaky test", "Work sent back for a flaky test, 2 of 10", 4)
	unnamed := waited(t, store, repo, "Pin the linter", "Lint versions differ, 2 of 10", 4)
	recent := waited(t, store, repo, "Cache the modules", "Slow builds, 2 of 10", 1)
	commit(t, repo, "script.sh", "")
	started, cookie, review := evaluating(t, turns, store, t.TempDir(), repo)

	// Each proposal that has waited more than three days is shown with the tasks closed and the commits made since.
	made, today := time.Now().UTC().AddDate(0, 0, -5).Format(time.DateOnly), time.Now().UTC().Format(time.DateOnly)
	assert.Contains(t, review.stdin, "\nProposals that have waited on the user more than three days:\n")
	assert.Contains(t, review.stdin, "- id "+lint+", in "+repo+", made "+made+": Add a lint step\n"+
		"  It was to stop: Work sent back for lint, 3 of 10 tasks\n  Tasks closed in its directory since:\n"+
		"  - closed cancel by device on "+today+": "+greeting+"\n"+
		"  Commits on its branch since, newest first:\n  - script.sh\n  - start\n")
	for _, id := range []string{script, flaky, unnamed} {
		assert.Contains(t, review.stdin, "- id "+id+", in "+repo)
	}
	assert.NotContains(t, review.stdin, "- id "+recent)
	review.print <- typed(`{"report":"Lint still fails.","proposals":[],"contradicted":[],"stale":[` +
		`{"id":"` + lint + `","verdict":"happens","stops":"Work sent back for lint, 5 of 12 tasks","why":"Still sent back."},` +
		`{"id":"` + script + `","verdict":"fixed","stops":"","why":"The commit script.sh replaced it."},` +
		`{"id":"` + flaky + `","verdict":"unknown","stops":"","why":"No task since ran the test."}]}`)
	require.Eventually(t, func() bool { return strings.Contains(page(started, cookie, "/log").body, "Lint still fails.") }, patience, tick)

	// A problem that still happens gets the new counts, a fixed one is withdrawn, and one the review cannot settle stays.
	queue := page(started, cookie, "/").body
	assert.NotEmpty(t, card(queue, "Work sent back for lint, 5 of 12 tasks"))
	assert.NotContains(t, queue, "3 of 10 tasks")
	assert.Empty(t, card(queue, "Drop the old script"))
	assert.NotEmpty(t, card(queue, "Cache the modules"))
	for _, why := range []string{"No task since ran the test.", "The review did not say."} {
		assert.Contains(t, queue, `<p class="about">Not verified: the last review could not tell whether this still happens. `+why+`</p>`)
	}
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, `<p class="answer">Withdrawn: The commit script.sh replaced it.</p>`)
	// The Log names each proposal's repository, as every page does, and no folder.
	assert.Contains(t, log, "Withdrawn, in "+filepath.Base(repo)+": Drop the old script\nThe commit script.sh replaced it.")
	assert.Contains(t, log, "Still happens, in "+filepath.Base(repo)+": Add a lint step\nNow: Work sent back for lint, 5 of 12 tasks")
	assert.Contains(t, log, "Not verified, in "+filepath.Base(repo)+": Fix the flaky test\nNo task since ran the test.")
	assert.Empty(t, turns)
}

func TestReviewProposesToCloseAnOpenTaskALaterDecisionGoesAgainst(t *testing.T) {
	for _, test := range []struct {
		name   string
		answer string
		closed bool
	}{
		{"Close", "Close task", true},
		{"Keep", "Keep it", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			repo := repository(t)
			today := time.Now().UTC().Format(time.DateOnly)
			commit(t, repo, "PLAN.md", "# Plan\n\n## Decided by Tyler\n\n2020-01-02:\n\n- Keep secrets out of logs.\n\n"+
				today+":\n\n- \"Secrets go through Bitwarden.\"\n  Nothing is encrypted into git.\n\n## Next\n\n- Not a decision.\n")
			store := t.TempDir()
			started := start(t, store, t.TempDir(), "-evaluate", "0")
			cookie := pair(t, started)
			done := assign(t, started, cookie, greeting, repo)
			begin(t, turns, done).print <- ""
			next(t, turns).print <- typed(`{"text":"","dir":""}`)
			waitForCard(t, started, cookie, "exit status 22")
			require.Equal(t, http.StatusSeeOther, cancel(started, cookie, done).status)
			secrets := assign(t, started, cookie, "Encrypt the secrets into git with SOPS", repo)
			begin(t, turns, secrets).print <- typed(`{"status":"needs_decision","report":"Which key should SOPS use?","options":["age","gpg"]}`)
			waitForCard(t, started, cookie, "Which key should SOPS use?")

			require.Equal(t, http.StatusSeeOther, await(t, reviewNow(started, cookie)).status)
			review := next(t, turns)
			// Each open task is shown with the decisions made on or after the day it was added, and no others.
			assert.Contains(t, review.stdin, "\nOpen tasks, each with the decisions made since it was added:\n- task "+secrets+
				", in "+filepath.Base(repo)+", added "+today+": Encrypt the secrets into git with SOPS\n  1. "+today+
				": \"Secrets go through Bitwarden.\" Nothing is encrypted into git.\n")
			assert.NotContains(t, review.stdin, "Keep secrets out of logs.")
			assert.NotContains(t, review.stdin, "Not a decision.")
			// A decision the task was not shown, a closed task and a task named twice get no card of their own.
			review.print <- typed(`{"report":"One task goes against a decision.","proposals":[],"stale":[],"contradicted":[` +
				`{"task":"` + secrets + `","decision":2,"why":"No such decision."},` +
				`{"task":"` + done + `","decision":1,"why":"It is closed."},` +
				`{"task":"` + secrets + `","decision":1,"why":"Secrets now go through Bitwarden, not git."},` +
				`{"task":"` + secrets + `","decision":1,"why":"Again."}]}`)

			// The card names the task by its number and shows its text once, folded under the number.
			closing := waitForCard(t, started, cookie, "Secrets now go through Bitwarden, not git.",
				`<header data-kind="close"><span>#2</span> <b>`,
				`<details class="task"><summary>Task: Encrypt the secrets into git with SOPS</summary></details>`)
			queue := page(started, cookie, "/").body
			assert.Equal(t, 1, strings.Count(queue, `<header data-kind="close">`))
			assert.Equal(t, 1, strings.Count(queue, "Encrypt the secrets into git with SOPS"))
			assert.Contains(t, queue, "<legend>Close this task, or keep it? Words you type keep it.</legend>")
			assert.Contains(t, queue, `<button name="q0" value="Close task" class="recommended">Close task <em>Recommended</em><small>Ends the task. Its other cards go with it.</small></button>`)
			assert.Contains(t, queue, `<button name="q0" value="Keep it">Keep it<small>Keeps the task. Its other cards come back.</small></button>`)
			// The task's own question is hidden until the user answers the card that proposes to close it.
			assert.Empty(t, card(queue, "Which key should SOPS use?"))
			// The card leads with the decision's day, and the Log names the repository and that day in words.
			day := time.Now().UTC().Format("Jan 2")
			assert.Contains(t, queue, `<p class="lead">Your decision of `+day+` goes against this task.</p>`)
			logged := page(started, cookie, "/log").body
			assert.Contains(t, logged, "Proposed to close, in "+filepath.Base(repo)+
				": Encrypt the secrets into git with SOPS\nIt goes against the decision of "+day+":")
			// The card is in the Log only once it is answered.
			assert.NotContains(t, logged, `<header data-kind="close">`)

			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {closing}, "q0": {test.answer}}).status)
			require.Eventually(t, func() bool {
				stored, err := os.ReadFile(filepath.Join(store, "tasks", secrets+".md"))
				return err == nil && strings.Contains(string(stored), "answer: cancel") == test.closed &&
					(card(page(started, cookie, "/").body, "Which key should SOPS use?") == "") == test.closed
			}, patience, tick)
			assert.Contains(t, page(started, cookie, "/log").body, `<header data-kind="close"><b>`+filepath.Base(repo)+`</b> <span>closing a task</span>`)
			assert.Empty(t, turns)
		})
	}
}

const outsideAsk = `{"id":"1","question":"Move the media stack to lime?\nIt has the larger disk.","options":["Move it","<i>Leave</i> it"]}`

// ask sends an outside agent's question and returns where its reply will arrive.
func ask(started site, body string) <-chan reply {
	held := make(chan reply, 1)
	go func() {
		held <- request(context.Background(), http.MethodPost, started.url+"/ask", "Authorization", "Bearer "+started.token, body)
	}()
	return held
}

func TestAgentThatIsNotAWorkerAsksAndGetsTheAnswer(t *testing.T) {
	for _, test := range []struct {
		name string
		form url.Values
		want string
	}{
		{"AnOption", url.Values{"q0": {"Move it"}}, "Move it"},
		{"TypedText", url.Values{"q0other": {"Ask me next week"}}, "Ask me next week"},
	} {
		t.Run(test.name, func(t *testing.T) {
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			device := newPhone(t, http.StatusCreated)
			require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)

			held := ask(started, outsideAsk)
			id := waitForCard(t, started, cookie, "Move the media stack to lime?")
			// The card says it is from outside, in words the asker cannot change, and shows what it sent as text.
			queue := page(started, cookie, "/").body
			assert.Contains(t, queue, "An agent that is not one of hq&#39;s workers asks this. hq cannot check who it is.")
			assert.Contains(t, queue, "outside")
			assert.Contains(t, queue, "&lt;i&gt;Leave&lt;/i&gt; it")
			assert.NotContains(t, queue, "<i>Leave")
			assert.Contains(t, queue, "<legend>Your answer goes back to the agent that asked.</legend>")
			test.form.Set("id", id)
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, test.form).status)

			got := await(t, held)
			assert.Equal(t, http.StatusOK, got.status)
			assert.Equal(t, test.want, got.body)
			require.Len(t, device.received(), 1)
			assert.Equal(t, map[string]string{"title": "outside", "body": "Move the media stack to lime?", "url": "/?" + id + "#" + id}, device.open(t, device.received()[0].body))
			assert.Contains(t, page(started, cookie, "/log").body, test.want)
		})
	}
}

func TestQueueShowsTheMarksInACardsTextThatWouldHideWhatItSays(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	// The mark turns the rest of the line around, so it would read "Leave the media stack", and the escape starts a
	// terminal's command.
	ask(started, `{"id":"1","question":"Move the media stack\u202e kcats aidem eht evaeL\u001b[2K","options":["Move it","Leave it"]}`)
	waitForCard(t, started, cookie, "Move the media stack")

	queue := page(started, cookie, "/").body
	assert.Contains(t, queue, "Move the media stack&lt;U&#43;202E&gt; kcats aidem eht evaeL␛[2K")
	assert.NotContains(t, queue, "\u202e")
	assert.NotContains(t, queue, "\x1b")
}

func TestCardShowsWhatAWorkerWroteWithoutMarkdownMarks(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
	// Workers are asked for no Markdown and still write it: bold words, code, and code in bold. A glob's stars are no mark.
	begin(t, turns, assign(t, started, cookie, greeting, repo)).print <- needs(t,
		"Should **the greeting** end with `world`?\n\n**How I checked it**\n- **`go test ./...`** passes on **/*.go", "Yes", "No")

	id := waitForCard(t, started, cookie, "What should the worker do?")
	queue := page(started, cookie, "/").body
	assert.Contains(t, queue, `<p class="lead">Should the greeting end with world?</p>`)
	assert.Contains(t, queue, "How I checked it\n- go test ./... passes on **/*.go")
	require.Eventually(t, func() bool { return len(device.received()) == 1 }, patience, tick)
	assert.Equal(t, "Should the greeting end with world?", device.open(t, device.received()[0].body)["body"])

	// The Log shows the answered card as the Queue did.
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "q0": {"Yes"}}).status)
	require.Eventually(t, func() bool { return strings.Contains(page(started, cookie, "/log").body, "How I checked it") }, patience, tick)
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, "Should the greeting end with world?\n\nHow I checked it\n- go test ./... passes on **/*.go")
	assert.NotContains(t, log, "**How I checked it**")
}

func TestLogShowsWhyWorkWasSentBackWithoutMarkdownMarks(t *testing.T) {
	turns := agents(t)
	repo, _ := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greet.go", greetingCode)
	worker.print <- typed(greetingDone)

	// The judge marks code and bold words though asked for plain words. The worker is told its reason as it was written.
	next(t, turns).print <- typed(`{"meets":false,"nothing_extra":true,"low_risk":true,"certain":true,"why":"` +
		"`Greeting` has no **period**." + `"}`)
	again := next(t, turns)
	assert.Contains(t, again.stdin, "Not merged. The judge: `Greeting` has no **period**.")
	assert.Contains(t, page(started, cookie, "/log").body,
		`<p class="answer">Sent back to the worker. Not merged. The judge: Greeting has no period.`)
}

func TestPermissionCardShowsTheCallAsTheWorkerWouldMakeIt(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
	id := assign(t, started, cookie, greeting, repo)
	worker := begin(t, turns, id)

	// A shell's backticks and stars are part of the call, so none of them is dropped as a Markdown mark.
	asked := prompting(t, worker.flags, wants(id, worker.dir, "Bash", "{\"command\":\"rm **x** `cat list`\"}"))
	prompt := waitForCard(t, started, cookie, "rm **x** `cat list`")
	require.Eventually(t, func() bool { return len(device.received()) == 1 }, patience, tick)
	assert.Equal(t, "Can the worker run rm **x** `cat list`?", device.open(t, device.received()[0].body)["body"])

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {prompt}, "answer": {"deny"}}).status)
	finished(t, asked)
	assert.Contains(t, page(started, cookie, "/log").body, "<pre>Bash: rm **x** `cat list`</pre>")
	worker.print <- typed(doneResult)
	waitForCard(t, started, cookie, "go test passes")
}

func TestAskSentAgainIsTheSameCard(t *testing.T) {
	store, home := t.TempDir(), t.TempDir()
	started := start(t, store, home)
	cookie := pair(t, started)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)

	// The first caller is cut off, as by a proxy between it and hq. Its card stays.
	ctx, hangup := context.WithCancel(context.Background())
	dropped := make(chan reply, 1)
	go func() {
		dropped <- request(ctx, http.MethodPost, started.url+"/ask", "Authorization", "Bearer "+started.token, outsideAsk)
	}()
	id := waitForCard(t, started, cookie, "Move the media stack to lime?")
	hangup()
	require.Error(t, (<-dropped).err)
	assert.Equal(t, id, waitForCard(t, started, cookie, "Move the media stack to lime?"))

	// The same body sent again joins that card.
	again := ask(started, outsideAsk)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "q0": {"Move it"}}).status)
	assert.Equal(t, "Move it", await(t, again).body)
	assert.Len(t, device.received(), 1)
	assert.Equal(t, 1, strings.Count(page(started, cookie, "/log").body, "Move the media stack to lime?"))

	// Once answered, it replies at once, from the next hq on the same store too.
	assert.Equal(t, "Move it", await(t, ask(started, outsideAsk)).body)
	require.Equal(t, 0, started.stop())
	next := start(t, store, home)
	assert.Equal(t, "Move it", await(t, ask(next, outsideAsk)).body)
	assert.Contains(t, page(next, cookie, "/").body, "Nothing is waiting on you.")
}

func TestAskSentAgainAfterARestartIsNotPushedAgain(t *testing.T) {
	store, home := t.TempDir(), t.TempDir()
	started := start(t, store, home)
	cookie := pair(t, started)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
	ask(started, outsideAsk)
	id := waitForCard(t, started, cookie, "Move the media stack to lime?")
	recorded(t, filepath.Join(store, "asks", id+".md"))
	require.Len(t, device.received(), 1)
	require.Equal(t, 0, started.stop())

	// The asker sends the same body to the next hq, as it is told to after a restart. The card is back, unpushed.
	next := start(t, store, home)
	again := ask(next, outsideAsk)
	assert.Equal(t, id, waitForCard(t, next, cookie, "Move the media stack to lime?"))
	require.Equal(t, http.StatusSeeOther, tap(next, cookie, url.Values{"id": {id}, "q0": {"Move it"}}).status)
	assert.Equal(t, "Move it", await(t, again).body)
	assert.Len(t, device.received(), 1)
	assert.Equal(t, 1, strings.Count(page(next, cookie, "/log").body, "Move the media stack to lime?"))
}

func TestAskTakenBackLeavesTheQueue(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
	held := ask(started, outsideAsk)
	id := waitForCard(t, started, cookie, "Move the media stack to lime?")

	// Another body takes nothing back, so no caller can take back a card that is not its own.
	other := request(context.Background(), http.MethodDelete, started.url+"/ask", "Authorization",
		"Bearer "+started.token, `{"id":"2","question":"Move the media stack to lime?"}`)
	require.NoError(t, other.err)
	assert.Equal(t, http.StatusNoContent, other.status)
	assert.Equal(t, id, waitForCard(t, started, cookie, "Move the media stack to lime?"))

	// The same body takes it back. The caller still waiting is told it was not answered, and nothing is logged.
	back := request(context.Background(), http.MethodDelete, started.url+"/ask", "Authorization",
		"Bearer "+started.token, outsideAsk)
	require.NoError(t, back.err)
	assert.Equal(t, http.StatusNoContent, back.status)
	assert.Equal(t, http.StatusServiceUnavailable, await(t, held).status)
	assert.Contains(t, page(started, cookie, "/").body, "Nothing is waiting on you.")
	assert.Equal(t, http.StatusConflict, tap(started, cookie, url.Values{"id": {id}, "q0": {"Move it"}}).status)
	assert.NotContains(t, page(started, cookie, "/log").body, "Move the media stack to lime?")

	// Asked again after that, it is a new question, and is pushed again.
	ask(started, outsideAsk)
	assert.Equal(t, id, waitForCard(t, started, cookie, "Move the media stack to lime?"))
	require.Eventually(t, func() bool { return len(device.received()) == 2 }, patience, tick)
}

func TestAskersKeyOnlyRaisesAndTakesBackQuestions(t *testing.T) {
	home := t.TempDir()
	started := start(t, t.TempDir(), home)
	cookie := pair(t, started)
	file, err := os.ReadFile(filepath.Join(home, ".hq", "asker"))
	require.NoError(t, err)
	asker := "Bearer " + strings.TrimSpace(string(file))
	require.NotEqual(t, "Bearer "+started.token, asker)

	// With the key an app asks, and gets the answer back.
	held := make(chan reply, 1)
	go func() {
		held <- request(context.Background(), http.MethodPost, started.url+"/ask", "Authorization", asker, outsideAsk)
	}()
	id := waitForCard(t, started, cookie, "Move the media stack to lime?")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "q0": {"Move it"}}).status)
	assert.Equal(t, "Move it", await(t, held).body)

	// It takes back a question it asked.
	later := `{"id":"2","question":"Let Sam download film.mkv?","options":["Approve","Decline"]}`
	go func() {
		held <- request(context.Background(), http.MethodPost, started.url+"/ask", "Authorization", asker, later)
	}()
	waitForCard(t, started, cookie, "Let Sam download film.mkv?")
	back := request(context.Background(), http.MethodDelete, started.url+"/ask", "Authorization", asker, later)
	require.NoError(t, back.err)
	assert.Equal(t, http.StatusNoContent, back.status)
	assert.Equal(t, http.StatusServiceUnavailable, await(t, held).status)
	assert.Contains(t, page(started, cookie, "/").body, "Nothing is waiting on you.")

	for _, test := range []struct {
		name    string
		method  string
		path    string
		body    string
		wantErr string
	}{
		{"AddATask", http.MethodPost, "/tasks", url.Values{"id": {uuid.New().String()}, "text": {greeting}, "dir": {repository(t)}}.Encode(), "this device is not paired"},
		{"ListTheTasks", http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "bad token"},
		{"SendAWorkersHook", http.MethodPost, "/hook", bashPrompt, "bad token"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := request(context.Background(), test.method, started.url+test.path, "Authorization", asker, test.body)
			require.NoError(t, got.err)
			assert.Equal(t, http.StatusUnauthorized, got.status)
			assert.Contains(t, got.body, test.wantErr)
		})
	}
}

func TestAskCannotNameAWorkersCard(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, greeting, repository(t))).print <- needs(t, "Which greeting?", "Hello", "Hi")
	id := waitForCard(t, started, cookie, "Which greeting?")

	// An outside ask that gives a worker's card id gets a card of its own, and none of that card's answer.
	held := ask(started, `{"id":"`+id+`","question":"Which one?","options":["Hello","Hi"]}`)
	own := waitForCard(t, started, cookie, "Which one?")
	assert.NotEqual(t, id, own)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "q0": {"Hello"}}).status)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {own}, "q0": {"Hi"}}).status)
	assert.Equal(t, "Hi", await(t, held).body)
}

func TestAskRejectsWhatItCannotRaise(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	for _, test := range []struct {
		name       string
		method     string
		header     string
		value      string
		body       string
		wantStatus int
		wantErr    string
	}{
		{"BadToken", http.MethodPost, "Authorization", "Bearer wrong", outsideAsk, http.StatusUnauthorized, "bad token"},
		{"DeviceCookieOnly", http.MethodPost, "Cookie", cookie, outsideAsk, http.StatusUnauthorized, "bad token"},
		{"NotJSON", http.MethodPost, "Authorization", "Bearer " + started.token, `{"id":`, http.StatusBadRequest, "bad ask"},
		{"NoID", http.MethodPost, "Authorization", "Bearer " + started.token, `{"question":"Which?","options":["A","B"]}`, http.StatusBadRequest, "bad ask"},
		{"NoQuestion", http.MethodPost, "Authorization", "Bearer " + started.token, `{"id":"1","question":" ","options":["A","B"]}`, http.StatusBadRequest, "bad ask"},
		{"EmptyOption", http.MethodPost, "Authorization", "Bearer " + started.token, `{"id":"1","question":"Which?","options":["A",""]}`, http.StatusBadRequest, "bad ask"},
		{"TakeBackWithBadToken", http.MethodDelete, "Authorization", "Bearer wrong", outsideAsk, http.StatusUnauthorized, "bad token"},
		{"TakeBackNotJSON", http.MethodDelete, "Authorization", "Bearer " + started.token, `{"id":`, http.StatusBadRequest, "bad ask"},
	} {
		t.Run(test.name, func(t *testing.T) {
			// A body wrongly taken as an ask would be held open, so the call is given a deadline.
			ctx, cancel := context.WithTimeout(context.Background(), patience)
			defer cancel()
			got := request(ctx, test.method, started.url+"/ask", test.header, test.value, test.body)
			require.NoError(t, got.err)
			assert.Equal(t, test.wantStatus, got.status)
			assert.Contains(t, got.body, test.wantErr)
		})
	}

	assert.Contains(t, page(started, cookie, "/").body, "Nothing is waiting on you.")
}

func TestGitHubWebhookRejectsWhatItCannotTrust(t *testing.T) {
	home := t.TempDir()
	started := start(t, t.TempDir(), home)

	for _, test := range []struct {
		name       string
		event      string
		body       string
		key        string
		wantStatus int
		wantErr    string
	}{
		{"WrongSecret", "push", pushedTo, "wrong", http.StatusUnauthorized, "bad signature"},
		{"NoSecret", "push", pushedTo, "", http.StatusUnauthorized, "bad signature"},
		{"NotJSON", "push", `{"ref":`, signing(t, home), http.StatusBadRequest, "unreadable push"},
		{"OtherEvent", "ping", `{"zen":"Keep it logically awesome."}`, signing(t, home), http.StatusNoContent, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := deliver(started, test.event, test.body, test.key)
			require.NoError(t, got.err)
			assert.Equal(t, test.wantStatus, got.status)
			assert.Contains(t, got.body, test.wantErr)
		})
	}
}

// pullClosed is the body of GitHub's pull_request event for acme/greet's first pull request, with action in it.
const pullClosed = `{"action":"%s","number":1,"repository":{"full_name":"acme/greet"}}`

func TestPullRequestClosedOnGitHubClosesItsTask(t *testing.T) {
	for _, test := range []struct {
		name   string
		state  string
		closed string
	}{
		{"Merged", "MERGED", "<span>merged on GitHub</span>"},
		{"ClosedUnmerged", "CLOSED", "<span>closed on GitHub without merging</span>"},
	} {
		t.Run(test.name, func(t *testing.T) {
			identity(t)
			turns := agents(t)
			repo := repository(t)
			bare := origin(t, repo, "git@github.com:acme/greet.git")
			home := t.TempDir()
			started := start(t, t.TempDir(), home)
			cookie := pair(t, started)
			waiting(t, turns, started, cookie, repo, "acme/greet")
			states, err := filepath.Glob(filepath.Join(bare, "gh.state.*"))
			require.NoError(t, err)
			require.Len(t, states, 1)
			require.NoError(t, os.WriteFile(states[0], []byte(test.state+" "+pullRequest+"\n"), 0o600))

			assert.Equal(t, http.StatusNoContent, deliver(started, "pull_request", fmt.Sprintf(pullClosed, "closed"), signing(t, home)).status)

			// hq asked GitHub for the pull request's state, closed the task by it and took its card off the Queue.
			require.Eventually(t, func() bool {
				return strings.Contains(page(started, cookie, "/tasks").body, test.closed)
			}, patience, tick)
			assert.NotContains(t, page(started, cookie, "/").body, "<article ")

			// Reopened on GitHub, the pull request leaves its task closed.
			require.NoError(t, os.WriteFile(states[0], []byte("OPEN "+pullRequest+"\n"), 0o600))
			assert.Equal(t, http.StatusNoContent, deliver(started, "pull_request", fmt.Sprintf(pullClosed, "reopened"), signing(t, home)).status)
			assert.Contains(t, page(started, cookie, "/tasks").body, test.closed)
			assert.NotContains(t, page(started, cookie, "/").body, "<article ")
			assert.Empty(t, turns)
		})
	}
}

// tailnet starts a test tailnet's coordination server and relay. hq joins it through TS_CONTROL_URL.
func tailnet(t *testing.T) *testcontrol.Server {
	t.Helper()
	control := &testcontrol.Server{
		DERPMap:        integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"),
		DNSConfig:      &tailcfg.DNSConfig{Proxied: true},
		MagicDNSDomain: "tail-scale.ts.net",
		Logf:           logger.Discard,
	}
	control.HTTPTestServer = httptest.NewServer(control)
	t.Cleanup(control.HTTPTestServer.Close)
	t.Setenv("TS_CONTROL_URL", control.HTTPTestServer.URL)
	return control
}

// machine joins the test tailnet as a device of the given name, owned by owner unless that is zero, and carrying tags.
func machine(t *testing.T, control *testcontrol.Server, name string, owner tailcfg.UserID, tags ...string) *tsnet.Server {
	t.Helper()
	device := &tsnet.Server{Dir: t.TempDir(), Hostname: name, ControlURL: control.HTTPTestServer.URL, UserLogf: logger.Discard}
	t.Cleanup(func() { _ = device.Close() })
	status, err := device.Up(context.Background())
	require.NoError(t, err)
	if owner != 0 {
		node := control.Node(status.Self.PublicKey).Clone()
		node.User, node.Tags = owner, tags
		control.UpdateNode(node)
	}
	return device
}

// tunnel carries requests from device across the tailnet, trusting hq's test certificate. Each request is a new connection.
func tunnel(device *tsnet.Server) *http.Transport {
	roots := x509.NewCertPool()
	roots.AddCert(authority.Leaf)
	return &http.Transport{DialContext: device.Dial, TLSClientConfig: &tls.Config{RootCAs: roots}, DisableKeepAlives: true}
}

// browse is a browser on device, reaching hq at its name on the tailnet.
func browse(device *tsnet.Server) func(method, path, cookie, body string) reply {
	browser := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     tunnel(device),
	}
	return func(method, path, cookie, body string) reply {
		call, err := http.NewRequest(method, "https://hq.tail-scale.ts.net"+path, strings.NewReader(body))
		if err != nil {
			return reply{err: err}
		}
		call.Header.Set("Cookie", cookie)
		response, err := browser.Do(call)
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
}

// joined waits for hq to say it serves on the test tailnet.
func joined(t *testing.T, started site) {
	t.Helper()
	for {
		select {
		case line := <-started.later:
			if line == "on the tailnet at https://hq.tail-scale.ts.net" {
				return
			}
		case <-time.After(time.Minute):
			require.FailNow(t, "hq did not join the tailnet")
		}
	}
}

// certify stores a certificate for name where hq's machine on the tailnet keeps the one Tailscale fetched for it.
func certify(t *testing.T, home, name string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{SerialNumber: big.NewInt(2), DNSNames: []string{name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(80 * 24 * time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	signed, err := x509.CreateCertificate(rand.Reader, template, authority.Leaf, &key.PublicKey, authority.PrivateKey)
	require.NoError(t, err)
	private, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	certs := filepath.Join(home, ".hq", "tailscale", "certs")
	require.NoError(t, os.MkdirAll(certs, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(certs, name+".crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: signed}), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(certs, name+".key"), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: private}), 0o600))
}

func TestEveryDeviceOfHqsOwnTailscaleUserIsLetInWithoutACode(t *testing.T) {
	control := tailnet(t)
	home := t.TempDir()
	certify(t, home, "hq.tail-scale.ts.net")
	started := start(t, t.TempDir(), home, "-tailscale", "hq")
	joined(t, started)
	// Every machine on the test tailnet starts with a user of its own. hq's is the user it was signed in as.
	nodes := control.AllNodes()
	require.Len(t, nodes, 1)
	owner := nodes[0].User
	stranger := browse(machine(t, control, "stranger", 0))
	tagged := browse(machine(t, control, "server", owner, "tag:server"))
	phone := browse(machine(t, control, "phone", owner))
	laptop := browse(machine(t, control, "laptop", owner))

	// hq learns of each change to a machine in the order it was made, so once the laptop is let in it knows of all of them.
	require.Eventually(t, func() bool { return laptop(http.MethodGet, "/", "", "").status == http.StatusOK }, time.Minute, tick)
	assert.Equal(t, http.StatusOK, phone(http.MethodGet, "/", "", "").status)
	// Each device keeps its own notifications, though it holds no cookie.
	assert.NotEmpty(t, pushKey(laptop(http.MethodGet, "/", "", "").body))
	require.Equal(t, http.StatusNoContent, laptop(http.MethodPost, "/subscribe", "", newPhone(t, http.StatusCreated).subscription()).status)
	assert.Empty(t, pushKey(laptop(http.MethodGet, "/", "", "").body))
	assert.NotEmpty(t, pushKey(phone(http.MethodGet, "/", "", "").body))
	for _, test := range []struct {
		name    string
		browser func(method, path, cookie, body string) reply
	}{
		{"another user", stranger},
		{"a tagged machine of the same user", tagged},
	} {
		t.Run(test.name, func(t *testing.T) {
			shown := test.browser(http.MethodGet, "/", "", "")
			require.NoError(t, shown.err)
			assert.Equal(t, http.StatusUnauthorized, shown.status)
			assert.Contains(t, shown.body, `<form method="get" action="/pair">`)
		})
	}
	// The pairing code still lets a device in over the tailnet.
	cookie := stranger(http.MethodGet, strings.TrimPrefix(started.notice, pairPrefix), "", "")
	require.Equal(t, http.StatusSeeOther, cookie.status)
	assert.Equal(t, http.StatusOK, stranger(http.MethodGet, "/", cookie.body, "").status)
	// A request to hq's own port is not from the tailnet, so it is not let in by it.
	assert.Equal(t, http.StatusUnauthorized, page(started, "", "/").status)
}

func TestNoOneIsLetInByTailscaleOnceHqsMachineIsTagged(t *testing.T) {
	control := tailnet(t)
	home := t.TempDir()
	certify(t, home, "hq.tail-scale.ts.net")
	started := start(t, t.TempDir(), home, "-tailscale", "hq")
	joined(t, started)
	node := control.AllNodes()[0].Clone()
	laptop := browse(machine(t, control, "laptop", node.User))
	require.Eventually(t, func() bool { return laptop(http.MethodGet, "/", "", "").status == http.StatusOK }, time.Minute, tick)

	node.Tags = []string{"tag:server"}
	control.UpdateNode(node)

	// A tagged machine belongs to no user, so the laptop of the user who signed it in is shown the pairing form.
	require.Eventually(t, func() bool { return laptop(http.MethodGet, "/", "", "").status == http.StatusUnauthorized }, time.Minute, tick)
	assert.Contains(t, laptop(http.MethodGet, "/", "", "").body, `<form method="get" action="/pair">`)
}

func TestHqKeepsServingOnTheTailnetAfterConnectionsResetBeforeItReadsThem(t *testing.T) {
	control := tailnet(t)
	home := t.TempDir()
	certify(t, home, "hq.tail-scale.ts.net")
	started := start(t, t.TempDir(), home, "-tailscale", "hq")
	joined(t, started)
	device := machine(t, control, "laptop", control.AllNodes()[0].User)
	laptop := browse(device)
	require.Eventually(t, func() bool { return laptop(http.MethodGet, "/", "", "").status == http.StatusOK }, time.Minute, tick)

	// hq reads one new connection at a time, so most of these wait for it, and are reset before it reads them.
	resets := make(chan error, 64)
	for range cap(resets) {
		go func() {
			conn, err := device.Dial(context.Background(), "tcp", "hq.tail-scale.ts.net:443")
			if err == nil {
				err = reset(conn)
			}
			resets <- err
		}()
	}
	for range cap(resets) {
		require.NoError(t, <-resets)
	}

	assert.Equal(t, http.StatusOK, laptop(http.MethodGet, "/", "", "").status)
}

// reset ends conn, a connection through a test device's Tailscale, with a reset instead of a close, as a client that
// aborts a connection does. Its endpoint is unexported, so it is read with reflection.
func reset(conn net.Conn) error {
	field := reflect.ValueOf(conn).Elem().FieldByName("ep")
	endpoint, ok := reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem().Interface().(tcpip.Endpoint)
	if !ok {
		return fmt.Errorf("%T holds no TCP endpoint", conn)
	}
	endpoint.SocketOptions().SetLinger(tcpip.LingerOption{Enabled: true})
	return conn.Close()
}

func TestTailnetDeviceKeepsItsNotificationsUntilItPairsWithACode(t *testing.T) {
	control := tailnet(t)
	store, home := t.TempDir(), t.TempDir()
	certify(t, home, "hq.tail-scale.ts.net")
	first := start(t, store, home, "-tailscale", "hq")
	joined(t, first)
	cookie := pair(t, first)
	laptop := browse(machine(t, control, "laptop", control.AllNodes()[0].User))
	require.Eventually(t, func() bool { return laptop(http.MethodGet, "/", "", "").status == http.StatusOK }, time.Minute, tick)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, laptop(http.MethodPost, "/subscribe", "", device.subscription()).status)
	require.Equal(t, 0, first.stop())
	turns := agents(t)

	second := start(t, store, home, "-tailscale", "hq")

	// The laptop is stored by its Tailscale node, beside the device paired with a code.
	assert.Equal(t, "devices paired: 2", second.notice)
	joined(t, second)
	require.Eventually(t, func() bool { return laptop(http.MethodGet, "/", "", "").status == http.StatusOK }, time.Minute, tick)
	assert.Empty(t, pushKey(laptop(http.MethodGet, "/", "", "").body))
	repo := repository(t)
	task := assign(t, second, cookie, greeting, repo)
	worker := begin(t, turns, task)
	held := hold(context.Background(), t, second, wants(task, worker.dir, "Bash", push))
	id := waitForCard(t, second, cookie, "git push origin main")
	require.Len(t, device.received(), 1)
	assert.Equal(t, filepath.Base(repo), device.open(t, device.received()[0].body)["title"])
	require.Equal(t, http.StatusSeeOther, tap(second, cookie, url.Values{"id": {id}, "answer": {"allow"}}).status)
	await(t, held)
	// Paired with a code as well, the laptop is stored by its cookie alone, so it is not notified twice.
	require.Equal(t, http.StatusSeeOther, request(context.Background(), http.MethodPost, second.url+"/pair", "Cookie", cookie, "").status)
	paired := laptop(http.MethodGet, "/pair?code="+pairingCode(page(second, cookie, "/").body), "", "")
	require.Equal(t, http.StatusSeeOther, paired.status)
	assert.NotEmpty(t, pushKey(laptop(http.MethodGet, "/", "", "").body))
	assert.NotEmpty(t, pushKey(laptop(http.MethodGet, "/", paired.body, "").body))
	stored, err := os.ReadFile(filepath.Join(home, ".hq", "device"))
	require.NoError(t, err)
	assert.NotContains(t, string(stored), "tailscale:")
}

// greetingGoal is a goal as the user writes it under its heading in goals.md, with the check that passes once it is met.
const greetingGoal = "The greeting ends with an exclamation mark\n\nSo the user feels welcome.\nCheck: `grep -q ! greet.go`"

// goals commits goals.md to dir with these goals, each under its heading. A last goal, met from the start, adds a line
// to counted each time hq reads them.
func goals(t *testing.T, dir, counted string, written ...string) {
	t.Helper()
	commit(t, dir, "goals.md", "# Goals\n\nWords before the first heading are no goal.\n\n## "+
		strings.Join(append(written, "Each reading is counted\nCheck: `echo read >> "+counted+"`"), "\n\n## ")+"\n")
}

// readings waits until hq has read the goals that many times in all, as their last goal counts them.
func readings(t *testing.T, counted string, want int) {
	t.Helper()
	require.Eventually(t, func() bool {
		read, err := os.ReadFile(counted)
		return err == nil && strings.Count(string(read), "read\n") == want
	}, patience, tick)
}

// goalWorker plays the start of the worker of a task hq added for a goal, as begin does for one the test added, and
// returns the task's id with the run.
func goalWorker(t *testing.T, turns <-chan turn) (string, turn) {
	t.Helper()
	resumed := next(t, turns)
	resumed.print <- ""
	created := next(t, turns)
	require.Contains(t, created.flags, "--session-id\n"+whose(resumed)+"\n")
	return whose(resumed), created
}

// finish has the worker report its work done, and the user accept it from the review card.
func finish(t *testing.T, started site, cookie string, worker turn) {
	t.Helper()
	worker.print <- typed(doneResult)
	review := waitForCard(t, started, cookie, "go test passes")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Accept"}}).status)
}

func TestEachGoalThatIsNotMetBecomesATask(t *testing.T) {
	turns := agents(t)
	repo, counted := repository(t), filepath.Join(t.TempDir(), "read")
	commit(t, repo, "README.md", "Greets the user.\n")
	goals(t, repo, counted, "The repository has a README\nCheck: `test -f README.md`", greetingGoal)

	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo)

	// The goals are read as hq starts. One whose check passes is met. One whose check fails is a task, in its words.
	readings(t, counted, 1)
	_, worker := goalWorker(t, turns)
	assert.Equal(t, greetingGoal, worker.stdin)
	tasks := page(started, pair(t, started), "/tasks").body
	assert.Equal(t, 1, strings.Count(tasks, "<b>"+filepath.Base(repo)+"</b> <span>working</span>"))
	assert.Empty(t, turns)
}

func TestGoalsCheckRunsWithoutTheGitHubToken(t *testing.T) {
	turns := agents(t)
	repo, counted, seen := repository(t), filepath.Join(t.TempDir(), "read"), filepath.Join(t.TempDir(), "tokens")
	goals(t, repo, counted, "Checks see no token\nCheck: `echo \"$GH_TOKEN$GITHUB_TOKEN$GH_ENTERPRISE_TOKEN$GITHUB_ENTERPRISE_TOKEN\" > "+seen+"`")
	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo)
	cookie := pair(t, started)
	readings(t, counted, 1)
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"} {
		t.Setenv(name, "secret")
	}
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")

	finish(t, started, cookie, worker)

	// Work that merges has the goals read again, now that hq's own environment holds the token.
	readings(t, counted, 2)
	tokens, err := os.ReadFile(seen)
	require.NoError(t, err)
	assert.Equal(t, "\n", string(tokens))
}

func TestGoalIsWorkedOnUntilItsCheckPasses(t *testing.T) {
	turns := agents(t)
	repo, counted := repository(t), filepath.Join(t.TempDir(), "read")
	goals(t, repo, counted, greetingGoal)
	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo)
	cookie := pair(t, started)
	readings(t, counted, 1)
	first, worker := goalWorker(t, turns)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")

	finish(t, started, cookie, worker)

	// The work merged and the check still fails, so the goal is a task again, in the same words.
	readings(t, counted, 2)
	second, worker := goalWorker(t, turns)
	assert.NotEqual(t, first, second)
	assert.Equal(t, greetingGoal, worker.stdin)
	commit(t, worker.dir, "greet.go", greetingCode)

	finish(t, started, cookie, worker)

	// Now the check passes: the goal is met, and no task is added for it.
	readings(t, counted, 3)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, `<p class="answer">The greeting ends with an exclamation mark</p>
    <header data-state="met"><span>#2</span> <span>met</span></header>`)
	}, patience, tick)
	tasks := page(started, cookie, "/tasks").body
	assert.Contains(t, tasks, "No open tasks.")
	assert.Equal(t, 2, strings.Count(tasks, "<span>merged "))
	assert.Empty(t, turns)
}

func TestGoalsOpenTaskClosesOnceTheGoalIsMet(t *testing.T) {
	for _, test := range []struct {
		name string
		// read is the orchestrator's read of the goal's task, before its worker starts.
		read string
	}{
		{"WaitingOnAQuestion", `{"questions":[{"question":"Which mark should the greeting end with?",` +
			`"options":["Exclamation mark","Period"],"quote":"","why":"","important":true}]}`},
		{"WorkerStarted", `{"questions":[]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns, checks := readers(t)
			repo, counted := repository(t), filepath.Join(t.TempDir(), "read")
			goals(t, repo, counted, greetingGoal)
			started := start(t, t.TempDir(), t.TempDir(), "-repo", repo)
			cookie := pair(t, started)
			readings(t, counted, 1)
			next(t, checks).print <- typed(test.read)
			var running *turn
			if test.read == `{"questions":[]}` {
				_, worker := goalWorker(t, turns)
				running = &worker
			} else {
				waitForCard(t, started, cookie, "Which mark should the greeting end with?")
			}
			// Other work meets the goal while its task is open.
			id := assign(t, started, cookie, greetingTask, repo)
			next(t, checks).print <- typed(`{"questions":[]}`)
			worker := begin(t, turns, id)
			commit(t, worker.dir, "greet.go", greetingCode)

			finish(t, started, cookie, worker)

			// The merge has the goals read again, and the check passes: the goal's task closes, its worker stopped and its
			// card gone. No task is added for the goal.
			readings(t, counted, 2)
			require.Eventually(t, func() bool {
				return strings.Contains(page(started, cookie, "/tasks").body, `<p class="answer">The greeting ends with an exclamation mark</p>
    <header data-state="met"><span>#1</span> <span>met</span></header>`)
			}, patience, tick)
			if running != nil {
				stopped(t, *running)
			}
			assert.NotContains(t, page(started, cookie, "/").body, "Which mark should the greeting end with?")
			assert.Empty(t, checks)
			assert.Empty(t, turns)
		})
	}
}

func TestGoalsTaskWithAPullRequestClosesItOnceTheGoalIsMet(t *testing.T) {
	for _, test := range []struct {
		name string
		// merged is whether the goal's own pull request merged on GitHub before hq could close it.
		merged bool
		// answer is how the goal's task closed, as the Tasks page shows it.
		answer string
	}{
		{"StillOpen", false, "closed by hq, as other work met its goal"},
		// A merged pull request cannot be closed, so its task is left to close as merged.
		{"MergedMeanwhile", true, "merged on GitHub"},
	} {
		t.Run(test.name, func(t *testing.T) {
			identity(t)
			turns, checks := readers(t)
			repo, counted := repository(t), filepath.Join(t.TempDir(), "read")
			goals(t, repo, counted, greetingGoal)
			bare := origin(t, repo, "git@github.com:acme/greet.git")
			home := t.TempDir()
			started := start(t, t.TempDir(), home, "-repo", repo)
			cookie := pair(t, started)
			readings(t, counted, 1)
			next(t, checks).print <- typed(`{"questions":[]}`)
			goal, worker := goalWorker(t, turns)
			commit(t, worker.dir, "greeting.txt", "Hello!\n")
			worker.print <- typed(greetingDone)
			waitForCard(t, started, cookie, "<b>acme/greet</b>")
			if test.merged {
				require.NoError(t, os.WriteFile(filepath.Join(bare, "gh.state."+goal), []byte("MERGED "+pullRequest+"\n"), 0o600))
			}
			// A push to GitHub meets the goal while the goal's work waits on its review, and other work then merges.
			met := ahead(t, bare)("greet.go", greetingCode)
			require.NoError(t, exec.Command("git", "--git-dir="+bare, "update-ref", "refs/heads/main", met).Run())
			id := assign(t, started, cookie, "Add a farewell", repo)
			next(t, checks).print <- typed(`{"questions":[]}`)
			other := begin(t, turns, id)
			commit(t, other.dir, "farewell.txt", "Goodbye!\n")
			other.print <- typed(`{"status":"done","report":"Added the farewell.","options":[]}`)
			review := waitForCard(t, started, cookie, "Added the farewell.")
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Accept"}}).status)

			// The merge has the goals read again, and the check passes: hq closes the goal's pull request, then its task.
			readings(t, counted, 2)
			require.Eventually(t, func() bool {
				return strings.Contains(calls(t, bare), "pr close 1 --repo acme/greet\n")
			}, patience, tick)
			assert.Equal(t, http.StatusNoContent, deliver(started, "pull_request", fmt.Sprintf(pullClosed, "closed"), signing(t, home)).status)
			closed := regexp.MustCompile(`<header data-state="closed"><span>#1</span> <b>acme/greet</b>[^\n]* <span>` + regexp.QuoteMeta(test.answer) + `</span> <time>`)
			require.Eventually(t, func() bool {
				return closed.MatchString(page(started, cookie, "/tasks").body)
			}, patience, tick)
			assert.NotContains(t, page(started, cookie, "/").body, "<article ")
			assert.Empty(t, checks)
			assert.Empty(t, turns)
		})
	}
}

func TestTasksPageShowsWhereEachGoalStands(t *testing.T) {
	turns := agents(t)
	repo, counted := repository(t), filepath.Join(t.TempDir(), "read")
	goals(t, repo, counted, greetingGoal)
	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo)
	cookie := pair(t, started)
	readings(t, counted, 1)
	goalWorker(t, turns)

	// Each goal shows by its heading. The one whose check failed stands where its task does; the other is met.
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<b>"+filepath.Base(repo)+"</b> <span>2 goals, 1 met</span>")
	}, patience, tick)
	tasks := page(started, cookie, "/tasks").body
	assert.Contains(t, tasks, `<p class="answer">The greeting ends with an exclamation mark</p>
    <header data-state="open"><span>#1</span> <span>working</span></header>`)
	assert.Contains(t, tasks, `<p class="answer">Each reading is counted</p>
    <header data-state="met"><span></span> <span>met</span></header>`)
}

func TestTasksPageShowsTheLastReadingOfTheGoalsUntilTheyAreReadAgain(t *testing.T) {
	store, home, repo, counted := t.TempDir(), t.TempDir(), repository(t), filepath.Join(t.TempDir(), "read")
	goals(t, repo, counted)
	first := start(t, store, home, "-repo", repo)
	cookie := pair(t, first)
	shown := "<b>" + filepath.Base(repo) + "</b> <span>1 goal, 1 met</span>"
	require.Eventually(t, func() bool { return strings.Contains(page(first, cookie, "/tasks").body, shown) }, patience, tick)
	require.Equal(t, 0, first.stop())
	// The goal's check now waits until the test reads what it writes, so the next reading cannot end before that.
	require.NoError(t, os.Remove(counted))
	require.NoError(t, syscall.Mkfifo(counted, 0o600))

	second := start(t, store, home, "-repo", repo)

	assert.Contains(t, page(second, cookie, "/tasks").body, shown)
	reading, err := os.Open(counted)
	require.NoError(t, err)
	read, err := io.ReadAll(reading)
	require.NoError(t, err)
	require.NoError(t, reading.Close())
	assert.Equal(t, "read\n", string(read))
	assert.Contains(t, page(second, cookie, "/tasks").body, shown)
}

func TestGoalWhoseCheckCannotRunIsWorkedOn(t *testing.T) {
	agents(t)
	store, repo := t.TempDir(), repository(t)
	goals(t, repo, filepath.Join(t.TempDir(), "read"), greetingGoal)
	// A file where the checks' clones go keeps any check from running.
	require.NoError(t, os.WriteFile(filepath.Join(store, "work"), nil, 0o600))

	started := start(t, store, t.TempDir(), "-repo", repo)
	cookie := pair(t, started)

	// Neither goal is met, so each has a task, as a goal whose check fails does.
	worked := func(heading string) *regexp.Regexp {
		return regexp.MustCompile(`<p class="answer">` + heading + `</p>\s*<header data-state="[a-z]+"><span>#[12]</span>`)
	}
	require.Eventually(t, func() bool {
		tasks := page(started, cookie, "/tasks").body
		return worked("The greeting ends with an exclamation mark").MatchString(tasks) &&
			worked("Each reading is counted").MatchString(tasks)
	}, patience, tick)
	assert.Contains(t, page(started, cookie, "/tasks").body, "<b>"+filepath.Base(repo)+"</b> <span>2 goals</span>")
}

func TestGoalWithoutACheckIsMetOnceItsWorkMerges(t *testing.T) {
	turns := agents(t)
	repo, counted := repository(t), filepath.Join(t.TempDir(), "read")
	const french = "The greeting is in French\n\nThe user speaks French."
	goals(t, repo, counted, french)
	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo)
	cookie := pair(t, started)
	readings(t, counted, 1)
	_, worker := goalWorker(t, turns)
	assert.Equal(t, french, worker.stdin)
	commit(t, worker.dir, "greeting.txt", "Bonjour !\n")

	finish(t, started, cookie, worker)

	readings(t, counted, 2)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, `<p class="answer">The greeting is in French</p>
    <header data-state="met"><span>#1</span> <span>met</span></header>`)
	}, patience, tick)
	assert.Contains(t, page(started, cookie, "/tasks").body, "No open tasks.")
	assert.Empty(t, turns)
}

func TestCanceledGoalIsLeftUntilItsWordsChange(t *testing.T) {
	turns := agents(t)
	store, home, repo, counted := t.TempDir(), t.TempDir(), repository(t), filepath.Join(t.TempDir(), "read")
	goals(t, repo, counted, greetingGoal)
	started := start(t, store, home, "-repo", repo)
	cookie := pair(t, started)
	readings(t, counted, 1)
	id, worker := goalWorker(t, turns)

	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)

	stopped(t, worker)
	require.Equal(t, 0, started.stop())
	restarted := start(t, store, home, "-repo", repo)
	readings(t, counted, 2)
	assert.Contains(t, page(restarted, cookie, "/tasks").body, "No open tasks.")
	require.Equal(t, 0, restarted.stop())
	// Goals in other words are another goal.
	changed := strings.Replace(greetingGoal, "welcome", "at home", 1)
	goals(t, repo, counted, changed)
	start(t, store, home, "-repo", repo)
	readings(t, counted, 3)
	_, worker = goalWorker(t, turns)
	assert.Equal(t, changed, worker.stdin)
}

func TestGoalsOfARepositoryOnGitHubAreReadFromItsBranchThere(t *testing.T) {
	turns := agents(t)
	repo, bare := hub(t)
	counted, elsewhere := filepath.Join(t.TempDir(), "read"), t.TempDir()
	// The goals reach GitHub from another clone: the checkout hq is started with has none.
	require.NoError(t, exec.Command("git", "clone", "-q", "-b", "main", bare, elsewhere).Run())
	goals(t, elsewhere, counted, greetingGoal)
	require.NoError(t, exec.Command("git", "-C", elsewhere, "push", "-q", "origin", "main").Run())

	start(t, t.TempDir(), t.TempDir(), "-repo", repo)

	readings(t, counted, 1)
	_, worker := goalWorker(t, turns)
	assert.Equal(t, greetingGoal, worker.stdin)
}

// bank makes a repository whose root goals.md is another team's, and whose folder apps/wallet keeps the goals hq is to
// work, with a README only a check run in that folder finds. A gh first on PATH clones it as any GitHub repository.
func bank(t *testing.T, counted string, written ...string) {
	t.Helper()
	source, bin := repository(t), t.TempDir()
	commit(t, source, "goals.md", "# Goals\n\n## Build a bank\n\nOne that holds what it owes.\n")
	require.NoError(t, os.MkdirAll(filepath.Join(source, "apps", "wallet"), 0o700))
	commit(t, source, "apps/wallet/README.md", "The wallet.\n")
	goals(t, filepath.Join(source, "apps", "wallet"), counted, written...)
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\n"+
		`case "$1 $2" in "repo clone") git clone -q `+source+` "$4" ;; esac`+"\n"), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// pursue sends the Tasks page's form with no task, naming a repository in the box beside the list.
func pursue(started site, header, value, named string) reply {
	form := url.Values{"id": {uuid.New().String()}, "text": {""}, "dir": {"(another)"}, "otherdir": {named}}
	return request(context.Background(), http.MethodPost, started.url+"/tasks", header, value, form.Encode())
}

func TestGoalsOfAFolderOfAGitHubRepositoryAreWorkedWithNoTask(t *testing.T) {
	turns := agents(t)
	counted := filepath.Join(t.TempDir(), "read")
	bank(t, counted, "The wallet has a README\nCheck: `test -f README.md`", greetingGoal)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	// The Tasks page sends the form with its task left empty, as a phone does.
	tab := browser(t, started, cookie)
	limited, stop := context.WithTimeout(tab, patience)
	defer stop()
	require.NoError(t, chromedp.Do(limited, chromedp.Navigate(started.url+"/tasks"),
		chromedp.SendKeys(chromedp.CSS(`input[name=dir]`), "acme/bank/apps/wallet"),
		chromedp.Click(chromedp.CSS(`form:has(textarea[name=text]) button`))))

	// Only the wallet's goals are read, and each check runs in its folder: the README is found there, so that goal is
	// met. The other goal is a task whose text says where it is written. The bank's own goal at the root is no task.
	readings(t, counted, 1)
	_, worker := goalWorker(t, turns)
	assert.Equal(t, greetingGoal+"\n\nFrom apps/wallet/goals.md. Its check runs in apps/wallet.", worker.stdin)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<b>bank/apps/wallet</b> <span>3 goals, 2 met</span>")
	}, patience, tick)
	// The Log keeps the start, in words, and not the folder hq keeps it by.
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, `<p class="answer">Started</p>`+"\n"+`      <p class="about">hq works toward the goals in acme/bank/apps/wallet/goals.md.</p>`)
	assert.NotContains(t, log, `<p class="answer">apps/wallet</p>`)
	assert.Empty(t, turns)
}

func TestGoalsStartedWithNoTaskAreReadAgainAtTheNextStart(t *testing.T) {
	turns := agents(t)
	store, home, counted := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "read")
	bank(t, counted)
	started := start(t, store, home)
	cookie := pair(t, started)
	require.Equal(t, http.StatusSeeOther, pursue(started, "Cookie", cookie, "acme/bank/apps/wallet").status)
	readings(t, counted, 1)
	require.Equal(t, 0, started.stop())

	// No task holds the repository, and still hq reads its goals as it starts, from the folder the form named.
	restarted := start(t, store, home)
	readings(t, counted, 2)
	require.Eventually(t, func() bool {
		return strings.Contains(page(restarted, cookie, "/tasks").body, "<b>bank/apps/wallet</b> <span>1 goal, 1 met</span>")
	}, patience, tick)
	assert.Empty(t, turns)
}

func TestTasksPageStartsNoGoalsItCannotWork(t *testing.T) {
	for _, test := range []struct {
		name   string
		form   url.Values
		token  bool
		reason string
	}{
		{"FromAnAgentWithTheToken", url.Values{"dir": {"(another)"}, "otherdir": {"acme/bank"}}, true, "the task is empty"},
		{"OnAnotherMachine", url.Values{
			"dir": {"(another)"}, "otherdir": {"acme/bank"}, "machine": {"(another)"}, "othermachine": {"box"},
		}, false, "the task is empty"},
		{"InAFolderWithNoGoals", url.Values{"dir": {"(another)"}, "otherdir": {"acme/bank/apps/none"}}, false, "has no apps/none/goals.md"},
		{"InAFolderOutsideTheRepository", url.Values{"dir": {"(another)"}, "otherdir": {"acme/bank/../shop"}}, false, "is not a folder inside"},
		// A folder says where a repository's goals are, so a task, which is done once, names none.
		{"InAFolderWithATask", url.Values{
			"text": {"Fix the wallet"}, "dir": {"(another)"}, "otherdir": {"acme/bank/apps/wallet"},
		}, false, "acme/bank/apps/wallet"},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			bank(t, filepath.Join(t.TempDir(), "read"))
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			header, value := "Cookie", cookie
			if test.token {
				header, value = "Authorization", "Bearer "+started.token
			}
			test.form.Set("id", uuid.New().String())

			got := request(context.Background(), http.MethodPost, started.url+"/tasks", header, value, test.form.Encode())

			require.Equal(t, http.StatusBadRequest, got.status)
			assert.Contains(t, got.body, test.reason)
			// The reason is in the user's words: no exit status of git's shows.
			assert.NotContains(t, got.body, "exit status")
			// hq keeps no folder of goals for the repository, so the Log says nothing of them, and no task was added.
			assert.NotContains(t, page(started, cookie, "/log").body, "hq works toward the goals")
			assert.NotContains(t, page(started, cookie, "/tasks").body, "<span>#1</span>")
			assert.Empty(t, turns)
		})
	}
}

func TestGoalsNextTaskKeepsItsBudget(t *testing.T) {
	turns, checks := readers(t)
	repo, counted := repository(t), filepath.Join(t.TempDir(), "read")
	week := time.Now().Add(72 * time.Hour).Truncate(time.Second).UTC()
	goals(t, repo, counted, greetingGoal)
	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo)
	cookie := pair(t, started)
	readings(t, counted, 1)
	next(t, checks).print <- typed(`{"questions":[],"budget":6}`)
	_, worker := goalWorker(t, turns)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")
	// The first try costs $2.
	worker.print <- limits(0.2, week) + "\n" + limits(0.22, week) + "\n" + costing(doneResult, "2")
	review := waitForCard(t, started, cookie, "go test passes")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Accept"}}).status)

	// The check still fails, so the goal is a task again. It is read again, and keeps the goal's budget and what it used.
	readings(t, counted, 2)
	next(t, checks).print <- typed(`{"questions":[],"budget":50}`)

	goalWorker(t, turns)
	// The closed task, the open one and their goal each show it.
	assert.Equal(t, 3, strings.Count(page(started, cookie, "/tasks").body, "<span>used $2 of $6</span>"))
}
