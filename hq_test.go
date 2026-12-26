package hq_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"hq"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"
	carrier "go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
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
	// later carries each line hq prints after the first two.
	later <-chan string
}

type reply struct {
	status int
	body   string
	// kind is the Content-Type the reply was sent as.
	kind string
	// location is where a redirect sends the reply on to.
	location string
	err      error
}

// authority signs the certificate a test puts where hq's machine on a test tailnet keeps it.
var authority = founded()

// founded makes a certificate authority of its own.
func founded() tls.Certificate {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "hq test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	signed, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		panic(err)
	}
	leaf, err := x509.ParseCertificate(signed)
	if err != nil {
		panic(err)
	}
	return tls.Certificate{Certificate: [][]byte{signed}, PrivateKey: key, Leaf: leaf}
}

// TestMain adds authority to the roots the process trusts, which Go reads once: Tailscale keeps a stored certificate only if it verifies.
func TestMain(m *testing.M) {
	bundle := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: authority.Certificate[0]})
	// The system's own roots stay, for the download of Temporal's development server.
	for _, system := range []string{"/etc/ssl/certs/ca-certificates.crt", "/etc/pki/tls/certs/ca-bundle.crt", "/etc/ssl/cert.pem"} {
		roots, err := os.ReadFile(system)
		if err == nil {
			bundle = append(bundle, roots...)
		}
	}
	file := filepath.Join(os.TempDir(), fmt.Sprintf("hq-test-roots-%d.pem", os.Getpid()))
	err := os.WriteFile(file, bundle, 0o600)
	if err != nil {
		panic(err)
	}
	err = os.Setenv("SSL_CERT_FILE", file)
	if err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.Remove(file)
	os.Exit(code)
}

var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// start runs hq on a free port, with any flags given, and reads the two lines it prints.
func start(t *testing.T, store, home string, flags ...string) site {
	t.Helper()
	t.Setenv("HOME", home)
	// The Tasks page asks gh for the user's repositories. With no token and an empty home, the real one asks GitHub nothing.
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	ctx, cancel := context.WithCancel(context.Background())
	reader, writer := io.Pipe()
	exit := make(chan int, 1)
	go func() {
		// No digest goes unless a test asks for one: the evening comes during some runs of the suite.
		exit <- hq.Run(ctx, append(append([]string{"-port", "0", "-digest", "0"}, flags...), store), hq.Options{Stdout: writer, Stderr: io.Discard})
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
	// The rest is read as it comes, so hq never waits to print. A line no test waits for is dropped.
	later := make(chan string, 64)
	go func() {
		for line, err := lines.ReadString('\n'); err == nil; line, err = lines.ReadString('\n') {
			select {
			case later <- strings.TrimSpace(line):
			default:
			}
		}
	}()
	return site{
		url:    strings.TrimSpace(strings.TrimPrefix(listening, "listening on ")),
		notice: strings.TrimSpace(notice),
		token:  strings.TrimSpace(string(token)),
		store:  store,
		stop:   stop,
		later:  later,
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
	return reply{status: response.StatusCode, body: string(text), kind: response.Header.Get("Content-Type"), location: response.Header.Get("Location"), err: err}
}

// hold posts an event the way a worker's hook does, with the workers' key hq wrote under HOME, and delivers the eventual reply.
func hold(ctx context.Context, t *testing.T, started site, payload string) <-chan reply {
	t.Helper()
	key, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".hq", "worker"))
	require.NoError(t, err)
	held := make(chan reply, 1)
	go func() {
		call, err := http.NewRequestWithContext(ctx, http.MethodPost, started.url+"/hook", strings.NewReader(payload))
		if err != nil {
			held <- reply{err: err}
			return
		}
		call.Header.Set("Authorization", "Bearer "+started.token)
		call.Header.Set("Worker", strings.TrimSpace(string(key)))
		response, err := client.Do(call)
		if err != nil {
			held <- reply{err: err}
			return
		}
		defer func() { _ = response.Body.Close() }()
		text, err := io.ReadAll(response.Body)
		held <- reply{status: response.StatusCode, body: string(text), err: err}
	}()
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
func card(html string, wants ...string) string {
	for _, article := range strings.Split(html, "<article ")[1:] {
		if !slices.ContainsFunc(wants, func(want string) bool { return !strings.Contains(article, want) }) {
			_, rest, _ := strings.Cut(article, `name="id" value="`)
			id, _, _ := strings.Cut(rest, `"`)
			return id
		}
	}
	return ""
}

// putUp is when each card on the Queue was put up, in the Queue's order, as the terminal UI reads it.
func putUp(t *testing.T, started site, cookie string) []time.Time {
	t.Helper()
	call, err := http.NewRequestWithContext(context.Background(), http.MethodGet, started.url+"/", nil)
	require.NoError(t, err)
	call.Header.Set("Cookie", cookie)
	call.Header.Set("Accept", "application/json")
	response, err := client.Do(call)
	require.NoError(t, err)
	defer func() { _ = response.Body.Close() }()
	var queue struct {
		Cards []struct {
			Created time.Time `json:"created"`
		} `json:"cards"`
	}
	require.NoError(t, json.NewDecoder(response.Body).Decode(&queue))
	times := make([]time.Time, 0, len(queue.Cards))
	for _, card := range queue.Cards {
		times = append(times, card.Created)
	}
	return times
}

// waitForCard returns the id of a card once hq is holding the request behind it.
func waitForCard(t *testing.T, started site, cookie string, wants ...string) string {
	t.Helper()
	var id string
	require.Eventually(t, func() bool {
		id = card(page(started, cookie, "/").body, wants...)
		return id != ""
	}, patience, tick)
	return id
}

// turn is one run of the fake claude: what hq handed it, and how the test ends it.
type turn struct {
	flags string // one per line
	dir   string
	stdin string
	// tokens is every one of hq's secrets the run could read from its environment, run together, and environ says
	// whether it could read hq's own environment.
	tokens, environ string
	// print takes what the run prints. An empty string makes it exit with an error instead.
	print chan<- string
	// gone is closed when hq stops the run.
	gone <-chan struct{}
}

// agents puts a fake claude first on PATH. Each run of it waits for the test to say what it prints.
// hq starts runs of its own to put tasks in order, to summarize a card, to read a task from the form and to write its checklist. Those get no result here.
func agents(t *testing.T) <-chan turn {
	t.Helper()
	turns, _ := fakes(t)
	return turns
}

// crew is agents for a test about the order of tasks: the runs that only put tasks in order arrive on their own channel.
func crew(t *testing.T) (<-chan turn, <-chan turn) {
	t.Helper()
	return fakes(t, orderAsk)
}

// readers is agents for a test about the orchestrator reading a task from the form: the runs that read one arrive on their own channel.
// Elsewhere such a run finds the task clear.
func readers(t *testing.T) (<-chan turn, <-chan turn) {
	t.Helper()
	return fakes(t, clarifyAsk)
}

// clerks is agents for a test about a task's checklist: the runs that write one arrive on their own channel.
func clerks(t *testing.T) (<-chan turn, <-chan turn) {
	t.Helper()
	return fakes(t, criteriaAsk)
}

// The last line of the prompt of each kind of hq's own runs.
const (
	orderAsk    = "Give the order of the open tasks.\n"
	summaryAsk  = "Summarize this card for the user.\n"
	clarifyAsk  = "Is this task clear enough to start?\n"
	criteriaAsk = "Write the checklist for this task.\n"
	answerAsk   = "Answer the worker's question, or leave it to the user.\n"
	loopAsk     = "Find the one improvement this repository most needs.\n"
)

// fakes is agents, with a second channel for the kinds of hq's own runs the caller asks for, named by their last line.
func fakes(t *testing.T, kinds ...string) (<-chan turn, <-chan turn) {
	t.Helper()
	turns, apart, over := make(chan turn, 16), make(chan turn, 16), make(chan struct{})
	var strays []string
	var straying sync.Mutex
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prompt, unread := io.ReadAll(r.Body)
		flags, _ := base64.StdEncoding.DecodeString(r.Header.Get("Flags"))
		// Only a whole run of the script below is a turn. A run hq stopped before it sent its prompt is not, and anything
		// else that reaches this port is refused and named once the test ends.
		if r.Header.Get("Fake") != "claude" || len(flags) == 0 {
			straying.Lock()
			strays = append(strays, fmt.Sprintf("%s %s from %q with flags %q", r.Method, r.URL, r.UserAgent(), r.Header.Get("Flags")))
			straying.Unlock()
		}
		if r.Header.Get("Fake") != "claude" || len(flags) == 0 || unread != nil {
			http.NotFound(w, r)
			return
		}
		print := make(chan string, 1)
		started := turn{flags: string(flags), dir: r.Header.Get("Dir"), stdin: string(prompt), tokens: r.Header.Get("Tokens"), environ: r.Header.Get("Environ"), print: print, gone: r.Context().Done()}
		kind := slices.IndexFunc([]string{orderAsk, summaryAsk, clarifyAsk, criteriaAsk, answerAsk, loopAsk}, func(last string) bool {
			return strings.HasSuffix(started.stdin, last)
		})
		switch {
		case kind < 0:
			turns <- started
		case slices.ContainsFunc(kinds, func(last string) bool { return strings.HasSuffix(started.stdin, last) }):
			apart <- started
		default:
			// A run the test does not ask for holds no task back, so tasks run side by side, leaves every question to
			// the user and finds nothing worth a task.
			_, _ = io.WriteString(w, typed(`{"reply":"","tasks":[],"order":[],"held":[],"principle":false,"why":"Only you can say."}`))
			return
		}
		select {
		case printed := <-print:
			if printed == "" {
				http.Error(w, "the run failed", http.StatusInternalServerError)
				return
			}
			// Claude Code stops a run at its budget with an error status and still prints its result.
			if result, stopped := strings.CutPrefix(printed, "stopped:"); stopped {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, result)
				return
			}
			_, _ = io.WriteString(w, printed)
		case <-r.Context().Done():
		case <-over:
		}
	}))
	t.Cleanup(func() {
		close(over)
		fake.Close()
		assert.Empty(t, strays)
	})
	bin := t.TempDir()
	// The script hands the test its flags and directory as headers and the prompt as the body, has a child as the real
	// one does, and marks when told to stop. A reply of exit:<status> ends it with that status and the rest on stderr.
	require.NoError(t, os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"+
		`out="$0.$$"`+"\n"+
		`trap 'touch "$0.stopped"; rm -f "$out"; exit 143' TERM`+"\n"+
		// A background command reads /dev/null unless it is handed the prompt on a descriptor saved beforehand.
		"exec 3<&0\n"+
		`curl -sS --fail-with-body --max-time 30 -o "$out" --data-binary @- -H "Fake: claude" -H "Dir: $(pwd)" -H "Tokens: $GH_TOKEN$GITHUB_TOKEN$GH_ENTERPRISE_TOKEN$GITHUB_ENTERPRISE_TOKEN$BWS_ACCESS_TOKEN$TEMPORAL_TLS_CLIENT_KEY_DATA" -H "Environ: $(cat /proc/$PPID/environ >/dev/null 2>&1 && echo readable)" -H "Flags: $(printf '%s\n' "$@" | base64 | tr -d '\n')" `+fake.URL+" <&3 &\n"+
		"wait $!\n"+
		"status=$?\n"+
		`first=$(head -n 1 "$out" 2>/dev/null)`+"\n"+
		`case "$first" in exit:*) tail -n +2 "$out" >&2; rm -f "$out"; exit "${first#exit:}";; esac`+"\n"+
		`cat "$out" 2>/dev/null; rm -f "$out"; exit $status`+"\n"), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return turns, apart
}

// next returns the fake claude's next run, failing the test if hq starts none.
func next(t *testing.T, turns <-chan turn) turn {
	t.Helper()
	select {
	case got := <-turns:
		return got
	case <-time.After(patience):
		require.FailNow(t, "hq did not run claude")
		return turn{}
	}
}

// costing is typed for a run whose session has cost that many dollars so far.
func costing(result, dollars string) string {
	return `{"type":"result","is_error":false,"result":"","total_cost_usd":` + dollars + `,"structured_output":` + result + `}`
}

// allot sets a repository's share of the weekly limit on the Workers page, from the share the page showed for it.
func allot(started site, cookie, dir, shown, share string) reply {
	return request(context.Background(), http.MethodPost, started.url+"/workers", "Cookie", cookie, url.Values{"dir": {dir}, "shown": {shown}, "share": {share}}.Encode())
}

// limits is the line Claude Code prints as a run goes, with the fraction of the weekly limit used and when that week ends.
func limits(used float64, ends time.Time) string {
	return fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":%d,"rateLimitType":"five_hour","unifiedWindows":`+
		`{"five_hour":{"utilization":0.1,"resetsAt":%d,"status":"allowed"},"seven_day":{"utilization":%g,"resetsAt":%d,"status":"allowed"}}}}`,
		ends.Unix(), ends.Unix(), used, ends.Unix())
}

// refusal is the line Claude Code prints when the 5-hour limit refuses a run, with when the limit resets.
func refusal(resets time.Time) string {
	return fmt.Sprintf(`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":%d,"rateLimitType":"five_hour"}}`, resets.Unix())
}

// typed is a typed result the way claude -p prints it.
func typed(result string) string {
	return `{"type":"result","is_error":false,"result":"","structured_output":` + result + `}`
}

// repository makes a git repository with one commit, which a task's worktree branches from.
func repository(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, exec.Command("git", "-C", dir, "init", "-q", "-b", "main").Run())
	require.NoError(t, exec.Command("git", "-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "start").Run())
	return dir
}

// assign adds a task on the Tasks page and returns its id.
func assign(t *testing.T, started site, cookie, text, dir string) string {
	t.Helper()
	id := uuid.New().String()
	added := request(context.Background(), http.MethodPost, started.url+"/tasks", "Cookie", cookie, url.Values{"id": {id}, "text": {text}, "dir": {dir}}.Encode())
	require.NoError(t, added.err)
	require.Equal(t, http.StatusSeeOther, added.status)
	return id
}

// temporal starts a Temporal server for one test and returns its address.
func temporal(t *testing.T) string {
	t.Helper()
	// The server asks who runs it, and in a container that user may have no name.
	t.Setenv("USER", "test")
	server, err := testsuite.StartDevServer(context.Background(), testsuite.DevServerOptions{LogLevel: "error", Stdout: io.Discard, Stderr: io.Discard})
	require.NoError(t, err)
	// Stop leaves open the server's own client, which would go on dialing its port after the test.
	t.Cleanup(func() {
		server.Client().Close()
		_ = server.Stop()
	})
	return server.FrontendHostPort()
}

// runner runs hq as the runner for a machine and returns once it takes commands. What it returns stops the runner and gives its exit code.
func runner(t *testing.T, address, machine string) func() int {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	reader, writer := io.Pipe()
	exit := make(chan int, 1)
	go func() {
		exit <- hq.Run(ctx, []string{"-temporal", address, "-runner", machine}, hq.Options{Stdout: writer, Stderr: io.Discard})
		_ = writer.Close()
	}()
	stop := sync.OnceValue(func() int {
		cancel()
		return <-exit
	})
	t.Cleanup(func() { stop() })
	lines := bufio.NewReader(reader)
	line, err := lines.ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "running commands for "+machine+"\n", line)
	// What it prints later is read too, so it never waits on the pipe.
	go func() { _, _ = io.Copy(io.Discard, lines) }()
	return stop
}

// joins counts how often hq has started or joined the turn now running under a task's id: each leaves a signal in its history.
func joins(reached carrier.Client, id string) int {
	count, events := 0, reached.GetWorkflowHistory(context.Background(), id, "", false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	for events.HasNext() {
		event, err := events.Next()
		if err == nil && event.GetEventType() == enums.EVENT_TYPE_WORKFLOW_EXECUTION_SIGNALED {
			count++
		}
	}
	return count
}

// delegate adds a task for a repository on another machine and returns its id.
func delegate(t *testing.T, started site, cookie, text, dir, machine string) string {
	t.Helper()
	id := uuid.New().String()
	added := request(context.Background(), http.MethodPost, started.url+"/tasks", "Cookie", cookie, url.Values{"id": {id}, "text": {text}, "dir": {dir}, "machine": {machine}}.Encode())
	require.NoError(t, added.err)
	require.Equal(t, http.StatusSeeOther, added.status)
	return id
}

// begin plays the start of a new task's worker: a resume that finds no session, then the run that creates it.
func begin(t *testing.T, turns <-chan turn, id string) turn {
	t.Helper()
	resumed := next(t, turns)
	require.Contains(t, resumed.flags, "--resume\n"+id+"\n")
	resumed.print <- ""
	created := next(t, turns)
	require.Contains(t, created.flags, "--session-id\n"+id+"\n")
	return created
}

// commit writes one file in a repository or a worktree and commits it, the way a worker ends its work.
func commit(t *testing.T, dir, name, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	require.NoError(t, exec.Command("git", "-C", dir, "add", name).Run())
	require.NoError(t, exec.Command("git", "-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "-q", "-m", name).Run())
}

// identity gives git a name to commit under in the empty home a test runs hq in: hq makes merge commits itself.
func identity(t *testing.T) {
	t.Helper()
	for _, name := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(name, "test")
	}
	for _, name := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(name, "test@example.invalid")
	}
}

// origin gives a repository a remote that reads as hosted at url, while fetches and pushes reach a bare repository on disk.
// It returns that bare repository, which already holds the main branch. It also puts a fake gh first on PATH (see github).
func origin(t *testing.T, repo, url string) string {
	t.Helper()
	bare := t.TempDir()
	require.NoError(t, exec.Command("git", "init", "-q", "--bare", bare).Run())
	for _, args := range [][]string{{"remote", "add", "origin", url}, {"config", "url." + bare + ".insteadOf", url}, {"push", "-q", "origin", "main"}} {
		require.NoError(t, exec.Command("git", append([]string{"-C", repo}, args...)...).Run())
	}
	github(t, bare)
	return bare
}

// pullRequest is the address the fake gh gives every pull request it opens.
const pullRequest = "https://github.com/acme/greet/pull/1"

// github puts a fake gh first on PATH, which adds each call's arguments as a line to <bare>/gh.calls and its GH_TOKEN
// to gh.token. A test steers it with the gh.* files in bare, each described where the script reads it.
func github(t *testing.T, bare string) {
	t.Helper()
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\n"+
		"at="+bare+"/gh\n"+
		`echo "$*" >> "$at.calls"`+"\n"+
		`echo "$GH_TOKEN" > "$at.token"`+"\n"+
		// A pull request is named by its branch, owner:branch from a fork, or by the number gh.number.<number> maps.
		`task() { case "$1" in *hq/*) echo "${1#*hq/}" ;; *) cat "$at.number.$1" ;; esac; }`+"\n"+
		`case "$1 $2" in`+"\n"+
		// gh.required lists the branch's required checks, gh.repo the repository's owner type and whether the login is
		// its admin, gh.fork the name of the login's fork, and gh.pulls the open pull requests, one a line.
		`"api "*) case "$2" in */rules/*) ;; */branches/*) cat "$at.required" 2>/dev/null || : ;; */forks) cat "$at.fork" ;; */pulls\?*) cat "$at.pulls" 2>/dev/null || : ;; repos/*) cat "$at.repo" 2>/dev/null || : ;; esac ;;`+"\n"+
		// A merged pull request cannot be closed, as on GitHub.
		`"pr close") case "$(cat "$at.state.$(task "$3")" 2>/dev/null)" in MERGED*) echo "X Pull request acme/greet#$3 can't be closed because it was already merged" >&2; exit 1 ;; esac ;;`+"\n"+
		// Each pull request opened is numbered in turn, and comes from the repository its head names. As on GitHub, a branch
		// with no commit beyond its base gets none.
		`"pr create") if [ "$(git --git-dir="`+bare+`" rev-list --count "$6..${4#*:}" 2>/dev/null)" = 0 ]; then echo "pull request create failed: GraphQL: No commits between $6 and $4 (createPullRequest)" >&2; exit 1; fi`+"\n"+
		`cat > "$at.body"; n=$(($(ls "$at".number.* 2>/dev/null | wc -l) + 1)); echo "${4#*hq/}" > "$at.number.$n"`+"\n"+
		`from=acme/greet; case "$4" in *:*) from=${4%%:*}/greet ;; esac; echo "OPEN https://github.com/acme/greet/pull/$n $from" > "$at.state.${4#*hq/}"; echo https://github.com/acme/greet/pull/$n ;;`+"\n"+
		// gh.clash points main at the commit it names and fails the merge as GitHub does on a conflict; gh.refused fails it.
		`"pr merge") if [ -f "$at.clash" ]; then git --git-dir="`+bare+`" update-ref refs/heads/main "$(cat "$at.clash")"; rm "$at.clash"; echo "X Pull request acme/greet#1 is not mergeable: the merge commit cannot be cleanly created." >&2; exit 1; fi`+"\n"+
		`if [ -f "$at.refused" ]; then cat "$at.refused" >&2; exit 1; fi; echo "MERGED `+pullRequest+`" > "$at.state.$(task "$3")" ;;`+"\n"+
		// A reopened pull request has its runs started, as GitHub starts them, unless it conflicts with its branch.
		`"pr reopen") case "$(cat "$at.mergeable" 2>/dev/null)" in CONFLICTING*) ;; *) echo 7 > "$at.runs" ;; esac ;;`+"\n"+
		// gh.state.<task id> is the state of that task's pull request, which a merge marks merged.
		// gh.mergeable is whether GitHub would merge the pull request, as pr view prints it.
		`"pr view") case "$*" in *mergeable*) cat "$at.mergeable" 2>/dev/null || echo "MERGEABLE CLEAN" ;; *) cat "$at.state.$(task "$3")" 2>/dev/null || { echo "no pull requests found" >&2; exit 1; } ;; esac ;;`+"\n"+
		// gh.methods says whether a merge commit, a squash and a rebase are allowed, as repo view prints it.
		`"repo view") cat "$at.methods" 2>/dev/null || echo "true true true" ;;`+"\n"+
		// A cancel of a run changes nothing here: the watch that follows it ends at once.
		`"run cancel") ;;`+"\n"+
		// gh.runs lists the commit's Actions runs, 7 otherwise; gh.base is how the latest run of workflow 11 on another
		// commit ended, with no run there unless it is given.
		`"run list") case "$*" in *--workflow*) cat "$at.base" 2>/dev/null ;; *) cat "$at.runs" 2>/dev/null || echo 7 ;; esac ;;`+"\n"+
		// gh.pending is how many more times the run is still going when watched. Each rerun takes one off.
		`"run rerun") n=$(cat "$at.pending" 2>/dev/null || echo 0); [ "$n" -eq 0 ] || echo $((n - 1)) > "$at.pending" ;;`+"\n"+
		// gh.conclusion is how the run ended, success otherwise, gh.jobs.<run> or gh.jobs its jobs and how each ended, one
		// named test that ended so otherwise, and gh.log what --log-failed prints. gh.pending keeps it in_progress.
		`"run view") case "$*" in *--log-failed*) cat "$at.log" ;; *workflowDatabaseId*) echo 11 ;; *) if [ "$(cat "$at.pending" 2>/dev/null || echo 0)" -gt 0 ]; then echo in_progress; else echo completed; fi; ended=$(cat "$at.conclusion" 2>/dev/null || echo success); echo "$ended"; cat "$at.jobs.$3" 2>/dev/null || cat "$at.jobs" 2>/dev/null || printf 'test\t%s\n' "$ended" ;; esac ;;`+"\n"+
		// gh.moves lists commits already in bare: each watch points main at the next, as another merge would, and one
		// marked unstarted empties gh.runs too.
		`"run watch") if [ -s "$at.moves" ]; then line=$(head -n 1 "$at.moves"); git --git-dir="`+bare+`" update-ref refs/heads/main "${line%% *}"; tail -n +2 "$at.moves" > "$at.moves.next"; mv "$at.moves.next" "$at.moves"; case "$line" in *" unstarted") : > "$at.runs" ;; esac; fi`+"\n"+
		// gh.later is runs GitHub lists only once a watch has begun, as it can list a run of a push after the others.
		`if [ -f "$at.later" ]; then cat "$at.later" >> "$at.runs"; rm "$at.later"; fi`+"\n"+
		// gh.offline makes that many watches find GitHub out of reach; gh.unreadable makes one fail with what it holds.
		`if [ -s "$at.offline" ]; then n=$(cat "$at.offline"); if [ "$n" -gt 0 ]; then echo $((n - 1)) > "$at.offline"; printf "error connecting to api.github.com\ncheck your internet connection or https://githubstatus.com\n" >&2; exit 1; fi; fi`+"\n"+
		`if [ -f "$at.unreadable" ]; then cat "$at.unreadable" >&2; exit 1; fi ;;`+"\n"+
		"esac\n"), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// bitwarden puts a fake bws first on PATH and returns where it keeps its files: bws.calls has each call's arguments,
// a line each, bws.token its BWS_ACCESS_TOKEN and bws.value the last value it was given.
func bitwarden(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	at := filepath.Join(bin, "bws")
	require.NoError(t, os.WriteFile(at, []byte("#!/bin/sh\n"+
		"at="+at+"\n"+
		`echo "$*" >> "$at.calls"`+"\n"+
		`echo "$BWS_ACCESS_TOKEN" > "$at.token"`+"\n"+
		// bws.fail fails every call with what it holds, and bws.projects lists the projects the token reaches.
		`if [ -f "$at.fail" ]; then cat "$at.fail" >&2; exit 1; fi`+"\n"+
		`case "$1 $2" in`+"\n"+
		`"secret list") cat "$at.secrets" 2>/dev/null || echo '[]' ;;`+"\n"+
		`"project list") cat "$at.projects" 2>/dev/null || echo '[{"id":"p-1","organizationId":"o-1","name":"homelab"}]' ;;`+"\n"+
		// Each secret made is numbered in turn, and the list then holds the last one.
		`"secret create") echo "$4" > "$at.value"; n=$(($(cat "$at.made" 2>/dev/null || echo 0) + 1)); echo $n > "$at.made"`+"\n"+
		`made="{\"id\":\"s-$n\",\"organizationId\":\"o-1\",\"projectId\":\"$5\",\"key\":\"$3\",\"value\":\"$4\",\"note\":\"$7\"}"`+"\n"+
		`echo "[$made]" > "$at.secrets"; echo "$made" ;;`+"\n"+
		"esac\n"), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return at
}

// calls is what hq asked of the fake gh for the repository whose origin is bare, one line per call.
func calls(t *testing.T, bare string) string {
	t.Helper()
	made, err := os.ReadFile(filepath.Join(bare, "gh.calls"))
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	require.NoError(t, err)
	return string(made)
}

// hub makes a repository on GitHub whose Actions workflow is its tests, and returns it with the bare repository
// behind its origin (see origin).
func hub(t *testing.T) (string, string) {
	t.Helper()
	repo := repository(t)
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".github", "workflows"), 0o700))
	commit(t, repo, ".github/workflows/ci.yml", "on: pull_request\n")
	return repo, origin(t, repo, "git@github.com:acme/greet.git")
}

// stopped fails the test unless hq has stopped the run.
func stopped(t *testing.T, run turn) {
	t.Helper()
	select {
	case <-run.gone:
	case <-time.After(patience):
		require.FailNow(t, "the run was left going")
	}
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
	// A port nothing listens on: it was free a moment ago, and is closed again before it is used.
	freed, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	_, closed, err := net.SplitHostPort(freed.Addr().String())
	require.NoError(t, err)
	require.NoError(t, freed.Close())
	const usage = "usage: hq [-port 8700] [-listen 127.0.0.1] [-tailscale <machine>] [-repo /full/path/to/repository]... [-evaluate 24h] [-digest 18h] [-quiet 30m] [-poll 1m] [-temporal host:7233 [-workers <machine>] [-orchestrator <machine>] [-temporal-ui https://host]] <store>\n       hq -temporal host:7233 -runner <machine>"

	for _, test := range []struct {
		name     string
		args     []string
		wantCode int
		wantErr  string
	}{
		{name: "no store", args: nil, wantCode: 2, wantErr: usage},
		{name: "two stores", args: []string{"one", "two"}, wantCode: 2, wantErr: usage},
		{name: "unknown flag", args: []string{"-nope", "store"}, wantCode: 2, wantErr: "flag provided but not defined"},
		{name: "evaluate not a duration", args: []string{"-evaluate", "daily", t.TempDir()}, wantCode: 2, wantErr: `invalid value "daily" for flag -evaluate`},
		{name: "digest not a duration", args: []string{"-digest", "evening", t.TempDir()}, wantCode: 2, wantErr: `invalid value "evening" for flag -digest`},
		{name: "quiet not a duration", args: []string{"-quiet", "long", t.TempDir()}, wantCode: 2, wantErr: `invalid value "long" for flag -quiet`},
		{name: "store under a file", args: []string{file}, wantCode: 1, wantErr: "create store"},
		{name: "repository not cloned", args: []string{"-repo", t.TempDir(), t.TempDir()}, wantCode: 1, wantErr: "is not the full path of a git repository on this machine"},
		{name: "repository not a full path", args: []string{"-repo", "project", t.TempDir()}, wantCode: 1, wantErr: "is not the full path of a git repository on this machine"},
		{name: "repository for a runner", args: []string{"-temporal", "127.0.0.1:" + closed, "-runner", "lime", "-repo", t.TempDir()}, wantCode: 2, wantErr: usage},
		{name: "port in use", args: []string{"-port", port, t.TempDir()}, wantCode: 1, wantErr: "listen"},
		{name: "workers with no temporal", args: []string{"-workers", "pool", t.TempDir()}, wantCode: 2, wantErr: usage},
		{name: "workers for a runner", args: []string{"-temporal", "127.0.0.1:" + closed, "-runner", "lime", "-workers", "pool"}, wantCode: 2, wantErr: usage},
		{name: "orchestrator with no temporal", args: []string{"-orchestrator", "brain", t.TempDir()}, wantCode: 2, wantErr: usage},
		{name: "orchestrator for a runner", args: []string{"-temporal", "127.0.0.1:" + closed, "-runner", "lime", "-orchestrator", "brain"}, wantCode: 2, wantErr: usage},
		{name: "runner with no temporal", args: []string{"-runner", "lime"}, wantCode: 2, wantErr: usage},
		{name: "tailnet for a runner", args: []string{"-temporal", "127.0.0.1:" + closed, "-runner", "lime", "-tailscale", "hq"}, wantCode: 2, wantErr: usage},
		{name: "temporal ui with no temporal", args: []string{"-temporal-ui", "http://temporal.example:8233", t.TempDir()}, wantCode: 2, wantErr: usage},
		{name: "temporal ui for a runner", args: []string{"-temporal", "127.0.0.1:" + closed, "-runner", "lime", "-temporal-ui", "http://temporal.example:8233"}, wantCode: 2, wantErr: usage},
		{name: "temporal ui not an address", args: []string{"-temporal", "127.0.0.1:" + closed, "-temporal-ui", "javascript:alert(1)", t.TempDir()}, wantCode: 2, wantErr: "not an http or https address"},
		{name: "runner with a store", args: []string{"-temporal", "127.0.0.1:" + closed, "-runner", "lime", t.TempDir()}, wantCode: 2, wantErr: usage},
		{name: "runner with no temporal to reach", args: []string{"-temporal", "127.0.0.1:" + closed, "-runner", "lime"}, wantCode: 1, wantErr: "reach temporal at 127.0.0.1:" + closed},
		{name: "store with no temporal to reach", args: []string{"-port", "0", "-temporal", "127.0.0.1:" + closed, t.TempDir()}, wantCode: 1, wantErr: "reach temporal at 127.0.0.1:" + closed},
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

func TestAPIKeyInTheEnvironmentIsRefused(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")

	ctx, cancel := context.WithTimeout(context.Background(), patience)
	defer cancel()
	var stderr bytes.Buffer
	code := hq.Run(ctx, []string{"-port", "0", t.TempDir()}, hq.Options{Stdout: io.Discard, Stderr: &stderr})

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), "ANTHROPIC_API_KEY is set")
}

func TestOpenTaskIsAskedAgainAfterARestart(t *testing.T) {
	turns := agents(t)
	store, home, repo := t.TempDir(), t.TempDir(), repository(t)
	started := start(t, store, home)
	cookie := pair(t, started)
	closed := assign(t, started, cookie, "Name the binary in the usage line", repo)
	begin(t, turns, closed).print <- typed(doneResult)
	review := waitForCard(t, started, cookie, "go test passes")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Accept"}}).status)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<span>merged ")
	}, patience, tick)
	open := assign(t, started, cookie, "End the greeting with punctuation", repo)
	begin(t, turns, open).print <- typed(askResult)
	waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.Equal(t, 0, started.stop())

	restarted := start(t, store, home)

	// The open task's worker is resumed in its session; the closed task gets no run.
	again := next(t, turns)
	assert.Contains(t, again.flags, "--resume\n"+open+"\n")
	assert.Contains(t, again.stdin, "hq restarted")
	assert.Equal(t, filepath.Join(store, "work", open), again.dir)
	again.print <- typed(askResult)
	assert.NotEmpty(t, waitForCard(t, restarted, cookie, "Which mark should the greeting end with?"))
	assert.Empty(t, turns)
}

func TestTaskWhoseSessionWasNeverCreatedStartsFromItsText(t *testing.T) {
	turns := agents(t)
	store, home := t.TempDir(), t.TempDir()
	started := start(t, store, home)
	cookie := pair(t, started)
	id := assign(t, started, cookie, "End the greeting with punctuation", repository(t))
	// hq stops while the first resume is still running, so no session exists yet.
	interrupted := next(t, turns)
	require.Equal(t, 0, started.stop())
	stopped(t, interrupted)

	start(t, store, home)

	assert.Equal(t, "End the greeting with punctuation", begin(t, turns, id).stdin)
}

func TestRelativeStoreGivesEachWorkerAWorktreeUnderIt(t *testing.T) {
	turns := agents(t)
	repo, home, base := repository(t), t.TempDir(), t.TempDir()
	t.Chdir(base)
	started := start(t, "store", home)

	id := assign(t, started, pair(t, started), "End the greeting with punctuation", repo)

	// git reads a relative path against the task's repository, so the worktree is named in full.
	assert.Equal(t, filepath.Join(base, "store", "work", id), begin(t, turns, id).dir)
}

func TestRunStopsItsWorkers(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	id := assign(t, started, pair(t, started), "End the greeting with punctuation", repository(t))
	worker := begin(t, turns, id)
	binary, err := exec.LookPath("claude")
	require.NoError(t, err)

	assert.Equal(t, 0, started.stop())

	// By the time Run returns the worker has been told to stop and has exited, along with its own child.
	assert.FileExists(t, binary+".stopped")
	stopped(t, worker)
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

func TestWorkerKeyIsNewAtEachStartInTheSameFile(t *testing.T) {
	store, home := t.TempDir(), t.TempDir()
	first := start(t, store, home)
	path := filepath.Join(home, ".hq", "worker")
	before, err := os.Stat(path)
	require.NoError(t, err)
	old, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, 0, first.stop())

	start(t, store, home)

	// A workers' container that mounts only this file reads the new key: the file is the same one, with new contents.
	after, err := os.Stat(path)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after))
	key, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotEqual(t, string(old), string(key))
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
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repository(t))
	worker := begin(t, turns, id)
	held := hold(context.Background(), t, started, wants(id, worker.dir, "Bash", push))
	waitForCard(t, started, cookie, "git push origin main")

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

// ran is the outcome of one run of a worker's hook.
type ran struct {
	stdout string
	stderr string
	code   int
	err    error
}

// prompting plays Claude Code for a worker: it runs the hook hq gave the run for the payload's event, with the payload on stdin.
func prompting(t *testing.T, flags, payload string) <-chan ran {
	t.Helper()
	_, settings, found := strings.Cut(flags, "--settings\n")
	require.True(t, found)
	settings, _, _ = strings.Cut(settings, "\n")
	var given struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	require.NoError(t, json.Unmarshal([]byte(settings), &given))
	var sent struct {
		Name string `json:"hook_event_name"`
	}
	require.NoError(t, json.Unmarshal([]byte(payload), &sent))
	require.Len(t, given.Hooks[sent.Name], 1)
	require.Len(t, given.Hooks[sent.Name][0].Hooks, 1)
	done := make(chan ran, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*patience)
		defer cancel()
		command := exec.CommandContext(ctx, "sh", "-c", given.Hooks[sent.Name][0].Hooks[0].Command)
		command.Stdin = strings.NewReader(payload)
		// A curl left holding the pipes must not keep Run from returning once the deadline kills the shell.
		command.WaitDelay = time.Second
		var stdout, stderr bytes.Buffer
		command.Stdout, command.Stderr = &stdout, &stderr
		err := command.Run()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			err = nil
		}
		done <- ran{stdout: stdout.String(), stderr: stderr.String(), code: command.ProcessState.ExitCode(), err: err}
	}()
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

func TestStartPublishesItsAddressForItsWorkers(t *testing.T) {
	home := t.TempDir()
	started := start(t, t.TempDir(), home)

	info, err := os.Stat(filepath.Join(home, ".hq", "url"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	address, err := os.ReadFile(filepath.Join(home, ".hq", "url"))
	require.NoError(t, err)
	assert.Equal(t, started.url+"\n", string(address))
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

	turns := agents(t)
	second := start(t, store, home)

	assert.NotContains(t, page(second, cookie, "/").body, `id="notify"`)
	// The device that never subscribed is still offered notifications.
	assert.Contains(t, page(second, cookie2, "/").body, `id="notify"`)
	repo := repository(t)
	task := assign(t, second, cookie, greeting, repo)
	worker := begin(t, turns, task)
	held := hold(context.Background(), t, second, wants(task, worker.dir, "Bash", push))
	id := waitForCard(t, second, cookie, "git push origin main")
	require.Len(t, device.received(), 1)
	assert.Contains(t, device.received()[0].header.Get("Authorization"), ", k="+key)
	assert.Equal(t, filepath.Base(repo), device.open(t, device.received()[0].body)["title"])
	require.Equal(t, http.StatusSeeOther, tap(second, cookie, url.Values{"id": {id}, "answer": {"allow"}}).status)
	await(t, held)
}

const (
	greetingTask = "End the greeting with punctuation"
	greetingDone = `{"status":"done","report":"The greeting ends with an exclamation mark. go test passes.","options":[]}`
	greetingAsk  = `{"status":"needs_decision","report":"Which mark should the greeting end with?","options":["Exclamation mark","Period"]}`
	// greetingSecret is a worker's ask for a secret, which hq makes in the user's Bitwarden.
	greetingSecret = `{"status":"needs_secret","report":"The greeting is signed with a key.","secret":"GREETING_KEY","options":[]}`
	greetingCode   = "package greet\n\nconst Greeting = \"Hello!\"\n"
	periodRule     = "End every sentence a program prints with a period, never an exclamation mark."
	passed         = `{"meets":true,"nothing_extra":true,"low_risk":true,"certain":true,"why":"greet.go now ends the greeting with an exclamation mark."}`
	// Each kind of card heads its answers with what they do, and what typed words do.
	reviewHeading   = "<legend>Accept this work? Or type what to change, and the worker gets your words.</legend>"
	decisionHeading = "<legend>What should the worker do? Pick an answer, or type your own, and the worker goes on with it.</legend>"
	questionHeading = "<legend>What is your answer? Your task does not say. Pick one, or type your own: it is added to the task.</legend>"
	failureHeading  = "<legend>What should hq do next? Pick an answer, or type what the worker should do instead.</legend>"
)

func TestTaskMarkedDoneHasItsWorktreeRemoved(t *testing.T) {
	turns := agents(t)
	repo, _ := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	done := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, done)
	open := assign(t, started, cookie, "Second task", repo)
	other := begin(t, turns, open)
	commit(t, worker.dir, "greet.go", greetingCode)

	worker.print <- typed(greetingDone)
	next(t, turns).print <- typed(passed)

	require.Eventually(t, func() bool {
		_, err := os.Stat(worker.dir)
		return errors.Is(err, os.ErrNotExist)
	}, patience, tick)
	stored, err := os.ReadFile(filepath.Join(started.store, "tasks", done+".md"))
	require.NoError(t, err)
	assert.Contains(t, string(stored), "answer: Accept\n")
	// The branch outlives the worktree, and the task still open keeps its own.
	require.NoError(t, exec.Command("git", "-C", repo, "rev-parse", "--verify", "-q", "hq/"+done).Run())
	assert.DirExists(t, other.dir)

	// A cancelled task is not marked done, so its worktree stays too.
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, open).status)
	stopped(t, other)
	assert.DirExists(t, other.dir)
	assert.Empty(t, turns)
}

func TestCardOfATaskSurvivesARestartWithTemporal(t *testing.T) {
	turns := agents(t)
	repo, address, store, home := repository(t), temporal(t), t.TempDir(), t.TempDir()
	started := start(t, store, home, "-temporal", address)
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")
	worker.print <- typed(greetingDone)
	waitForCard(t, started, cookie, "Not merged: no GitHub Actions workflow checks this work, and nothing merges untested without you.")
	require.Equal(t, 0, started.stop())

	// The task's workflow holds its place, so the next hq shows the card again and asks the worker nothing.
	again := start(t, store, home, "-temporal", address)
	review := waitForCard(t, again, cookie, "Not merged: no GitHub Actions workflow checks this work, and nothing merges untested without you.")
	assert.Contains(t, page(again, cookie, "/").body, "- greeting.txt: 1 line changed")
	assert.Empty(t, turns)

	require.Equal(t, http.StatusSeeOther, tap(again, cookie, url.Values{"id": {review}, "q0": {"Accept"}}).status)

	require.Eventually(t, func() bool {
		stored, err := os.ReadFile(filepath.Join(store, "tasks", id+".md"))
		return err == nil && strings.Contains(string(stored), "by: device\nanswer: Accept\n")
	}, patience, tick)
	merged, err := os.ReadFile(filepath.Join(repo, "greeting.txt"))
	require.NoError(t, err)
	assert.Equal(t, "Hello!\n", string(merged))
	assert.Empty(t, turns)
}

func TestReviewCardForAFaultOfHqsOwnToolsIsCheckedAgainAfterARestart(t *testing.T) {
	turns, summaries := scribes(t)
	repo, bare := hub(t)
	address, store, home := temporal(t), t.TempDir(), t.TempDir()
	started := start(t, store, home, "-temporal", address)
	cookie := pair(t, started)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greet.go", greetingCode)
	worker.print <- typed(greetingDone)
	// The judge does not answer, and the orchestrator finds no task that would put that right.
	next(t, turns).print <- ""
	next(t, turns).print <- typed(`{"text":"","dir":""}`)
	next(t, summaries).print <- typed(`{"summary":"The judge could not read the work. Should hq merge it?"}`)
	waitForCard(t, started, cookie, "The judge could not read the work. Should hq merge it?", "the judge did not answer")
	recorded(t, filepath.Join(store, "tasks", id+".md"))
	require.Len(t, device.received(), 1)
	require.Equal(t, 0, started.stop())

	// The card came from a fault of hq's own tool, so the next hq checks the work again. The judge fails again, and
	// the same card comes back, summed up in new words, with no second push.
	again := start(t, store, home, "-temporal", address)
	next(t, turns).print <- ""
	next(t, turns).print <- typed(`{"text":"","dir":""}`)
	next(t, summaries).print <- typed(`{"summary":"The work was not judged. Should it merge?"}`)
	waitForCard(t, again, cookie, "The work was not judged. Should it merge?", "the judge did not answer")
	require.Equal(t, 0, again.stop())
	assert.Len(t, device.received(), 1)

	// Once the judge answers, the work merges with no card.
	last := start(t, store, home, "-temporal", address)
	next(t, turns).print <- typed(passed)
	require.Eventually(t, func() bool {
		return strings.Contains(page(last, cookie, "/tasks").body, "<span>merged ")
	}, patience, tick)
	assert.Contains(t, calls(t, bare), "pr merge hq/"+id+" ")
	assert.NotContains(t, page(last, cookie, "/").body, "<article ")
	assert.Len(t, device.received(), 1)
}

func TestTurnHqsOwnProgramsStoppedRunsAgainAfterARestart(t *testing.T) {
	for _, test := range []struct {
		name, printed, card string
		// triaged is set when the failure is hq's own, so the orchestrator is asked for a task to put it right, and fix
		// is the task it adds.
		triaged bool
		fix     string
		// again is set when the next hq runs the turn again instead of showing its card. That run's fresh session then
		// prints rerun, and the card after is pushed only when it differs, to make pushed in all.
		again        bool
		rerun, after string
		pushed       int
	}{
		{name: "a turn claude exited from runs again, with no card", printed: "", card: "exit status 22", triaged: true, again: true, rerun: "", after: "exit status 22", pushed: 1},
		{name: "a turn claude ended before its result runs again, with no card", printed: `{"type":"system","subtype":"session_writes_lost","error_code":"ENOSPC"}`, card: "claude ended without a result", triaged: true, again: true, rerun: `{"type":"system","subtype":"session_writes_lost","error_code":"ENOSPC"}`, after: "claude ended without a result", pushed: 1},
		{name: "a turn run again that fails another way puts up a new card", printed: "", card: "exit status 22", triaged: true, again: true, rerun: `{"type":"system","subtype":"session_writes_lost","error_code":"ENOSPC"}`, after: "claude ended without a result", pushed: 2},
		{name: "a turn that waits on a task to put it right waits for that task", printed: "", card: "hq added a task to unblock this: Make claude start", triaged: true, fix: "Make claude start"},
		{name: "a turn the worker's own output stopped shows its card again", printed: `{"type":"result","is_error":false,"result":"Just prose"}`, card: "claude gave no typed result: Just prose"},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			repo, address, store, home := repository(t), temporal(t), t.TempDir(), t.TempDir()
			started := start(t, store, home, "-temporal", address)
			cookie := pair(t, started)
			device := newPhone(t, http.StatusCreated)
			require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
			id := assign(t, started, cookie, greetingTask, repo)
			begin(t, turns, id).print <- test.printed
			if test.triaged {
				triage := next(t, turns)
				dir := strings.TrimPrefix(strings.Split(triage.stdin, "\n")[4], "- ")
				triage.print <- typed(`{"text":"` + test.fix + `","dir":"` + dir + `"}`)
			}
			waitForCard(t, started, cookie, test.card)
			recorded(t, filepath.Join(store, "tasks", id+".md"))
			require.Len(t, device.received(), 1)
			require.Equal(t, 0, started.stop())

			again := start(t, store, home, "-temporal", address)

			if !test.again {
				// The card is shown again as it was, with no second push. A fix task's worker is at work meanwhile.
				waitForCard(t, again, cookie, test.card)
				assert.Len(t, device.received(), 1)
				return
			}
			// The turn runs again in the same session, as on Retry, and no card is shown while it runs.
			retried := next(t, turns)
			assert.Contains(t, retried.flags, "--resume\n"+id+"\n")
			assert.NotContains(t, page(again, cookie, "/").body, "<article ")
			// A failure as before is the card it put up, which is not pushed again.
			retried.print <- ""
			next(t, turns).print <- test.rerun
			next(t, turns).print <- typed(`{"text":"","dir":""}`)
			waitForCard(t, again, cookie, test.after)
			assert.Len(t, device.received(), test.pushed)
		})
	}
}

func TestWorkThatCouldNotBePushedIsPushedAgainAfterARestart(t *testing.T) {
	// refusing has GitHub refuse every push while the file it returns is there, with an error hq does not try again
	// on the spot.
	refusing := func(t *testing.T) string {
		t.Helper()
		real, err := exec.LookPath("git")
		require.NoError(t, err)
		bin, refused := t.TempDir(), filepath.Join(t.TempDir(), "refused")
		require.NoError(t, os.WriteFile(refused, nil, 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\n"+
			`case " $* " in *" push "*) if [ -f "`+refused+`" ]; then echo "remote: Internal Server Error" >&2; exit 1; fi ;; esac`+"\n"+
			`exec "`+real+`" "$@"`+"\n"), 0o700))
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		return refused
	}

	t.Run("a card for the push that failed is checked again, and the work merges", func(t *testing.T) {
		turns := agents(t)
		repo, bare := hub(t)
		refused := refusing(t)
		address, store, home := temporal(t), t.TempDir(), t.TempDir()
		started := start(t, store, home, "-temporal", address)
		cookie := pair(t, started)
		device := newPhone(t, http.StatusCreated)
		require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
		id := assign(t, started, cookie, greetingTask, repo)
		worker := begin(t, turns, id)
		commit(t, worker.dir, "greet.go", greetingCode)
		worker.print <- typed(greetingDone)
		waitForCard(t, started, cookie, "Not merged: git: exit status 1: remote: Internal Server Error")
		recorded(t, filepath.Join(store, "tasks", id+".md"))
		require.Len(t, device.received(), 1)
		require.Equal(t, 0, started.stop())
		require.NoError(t, os.Remove(refused))

		// The next hq pushes the work, so it is tested and judged again, and merges with no card.
		again := start(t, store, home, "-temporal", address)
		next(t, turns).print <- typed(passed)
		require.Eventually(t, func() bool {
			return strings.Contains(page(again, cookie, "/tasks").body, "<span>merged ")
		}, patience, tick)
		assert.Contains(t, calls(t, bare), "pr merge hq/"+id+" ")
		assert.NotContains(t, page(again, cookie, "/").body, "<article ")
		assert.Len(t, device.received(), 1)
	})

	t.Run("a card left to the user no longer says the work is not pushed, and is summed up anew", func(t *testing.T) {
		turns, summaries := scribes(t)
		repo := repository(t)
		bare := origin(t, repo, "git@example.com:acme/greet.git")
		refused := refusing(t)
		address, store, home := temporal(t), t.TempDir(), t.TempDir()
		started := start(t, store, home, "-temporal", address)
		cookie := pair(t, started)
		device := newPhone(t, http.StatusCreated)
		require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
		id := assign(t, started, cookie, greetingTask, repo)
		worker := begin(t, turns, id)
		commit(t, worker.dir, "greeting.txt", "Hello!\n")
		made, err := exec.Command("git", "-C", worker.dir, "rev-parse", "HEAD").Output()
		require.NoError(t, err)
		worker.print <- typed(greetingDone)
		next(t, summaries).print <- typed(`{"summary":"Accept the greeting? hq could not push it for review."}`)
		waitForCard(t, started, cookie, "Accept the greeting? hq could not push it for review.", "Not pushed for review: git: exit status 1: remote: Internal Server Error")
		recorded(t, filepath.Join(store, "tasks", id+".md"))
		require.Len(t, device.received(), 1)
		require.Equal(t, 0, started.stop())
		require.NoError(t, os.Remove(refused))

		// The next hq pushes the work for review and shows the same card without that line, summed up from what it
		// says now, with no second push.
		again := start(t, store, home, "-temporal", address)
		summary := next(t, summaries)
		assert.NotContains(t, summary.stdin, "Not pushed for review")
		summary.print <- typed(`{"summary":"Accept the greeting, which ends with an exclamation mark?"}`)
		waitForCard(t, again, cookie, "Accept the greeting, which ends with an exclamation mark?", "go test passes")
		pushed, err := exec.Command("git", "-C", bare, "rev-parse", "refs/heads/hq/"+id).Output()
		require.NoError(t, err)
		assert.Equal(t, string(made), string(pushed))
		queue := page(again, cookie, "/").body
		assert.NotContains(t, queue, "Not pushed for review")
		assert.NotContains(t, queue, "hq could not push it for review")
		assert.Len(t, device.received(), 1)
		assert.Empty(t, turns)

		// A later hq shows that card as it is, with no new summary.
		require.Equal(t, 0, again.stop())
		third := start(t, store, home, "-temporal", address)
		waitForCard(t, third, cookie, "Accept the greeting, which ends with an exclamation mark?", "go test passes")
		assert.Empty(t, summaries)
		assert.Len(t, device.received(), 1)
	})

	t.Run("a push hq's own rules refuse is refused again, and its card comes back", func(t *testing.T) {
		const held = "Not merged: .github/workflows/lint.yml is a hidden file, as CI workflows are, and hidden files are not pushed before you read them"
		turns := agents(t)
		repo, bare := hub(t)
		address, store, home := temporal(t), t.TempDir(), t.TempDir()
		started := start(t, store, home, "-temporal", address)
		cookie := pair(t, started)
		device := newPhone(t, http.StatusCreated)
		require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
		id := assign(t, started, cookie, greetingTask, repo)
		worker := begin(t, turns, id)
		commit(t, worker.dir, ".github/workflows/lint.yml", "on: pull_request\n")
		worker.print <- typed(greetingDone)
		waitForCard(t, started, cookie, held)
		recorded(t, filepath.Join(store, "tasks", id+".md"))
		require.Len(t, device.received(), 1)
		require.Equal(t, 0, started.stop())

		again := start(t, store, home, "-temporal", address)
		waitForCard(t, again, cookie, held)
		assert.Error(t, exec.Command("git", "-C", bare, "rev-parse", "--verify", "-q", "refs/heads/hq/"+id).Run())
		assert.NotContains(t, calls(t, bare), "pr merge")
		assert.Empty(t, turns)
		assert.Len(t, device.received(), 1)
	})
}

func TestOpenTaskIsTakenUpByItsWorkflowAfterEachRestart(t *testing.T) {
	turns := agents(t)
	repo, address, store, home := repository(t), temporal(t), t.TempDir(), t.TempDir()
	// The task is added by an hq that has no Temporal, as every task open at the switch was.
	started := start(t, store, home)
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	require.Equal(t, 0, started.stop())
	stopped(t, worker)

	for range 2 {
		// Each hq with Temporal joins the task's workflow, or starts it, and the worker that went with the last hq is asked again.
		started = start(t, store, home, "-temporal", address)
		worker = next(t, turns)
		require.Contains(t, worker.flags, "--resume\n"+id+"\n")
		require.Equal(t, 0, started.stop())
		stopped(t, worker)
	}

	started = start(t, store, home, "-temporal", address)
	worker = next(t, turns)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")
	worker.print <- typed(greetingDone)
	waitForCard(t, started, cookie, "Not merged: no GitHub Actions workflow checks this work, and nothing merges untested without you.")
	assert.Empty(t, turns)
}

func TestCancelEndsATasksWorkflow(t *testing.T) {
	turns := agents(t)
	repo, address := repository(t), temporal(t)
	started := start(t, t.TempDir(), t.TempDir(), "-temporal", address)
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)

	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)

	stopped(t, worker)
	reached, err := carrier.Dial(carrier.Options{HostPort: address})
	require.NoError(t, err)
	defer reached.Close()
	// The workflow finds its task closed at the next step and ends, with no worker started for it.
	require.Eventually(t, func() bool {
		described, err := reached.DescribeWorkflow(context.Background(), "task/"+id, "")
		return err == nil && described.Status == enums.WORKFLOW_EXECUTION_STATUS_COMPLETED
	}, patience, tick)
	assert.Empty(t, turns)
}

// fixFor is the id of the task the orchestrator made to unblock the task id.
func fixFor(t *testing.T, started site, id string) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(started.store, "tasks", "*.md"))
	require.NoError(t, err)
	for _, file := range files {
		stored, err := os.ReadFile(file)
		if err == nil && strings.Contains(string(stored), "unblocks: "+id+"\n") {
			return strings.TrimSuffix(filepath.Base(file), ".md")
		}
	}
	return ""
}

// ahead returns a function that commits a file on top of origin's main in a clone of its own and puts the commit in bare under a branch
// of its own, so a test can move main to it later. Each commit builds on the one before.
func ahead(t *testing.T, bare string) func(name, content string) string {
	t.Helper()
	clone := t.TempDir()
	require.NoError(t, exec.Command("git", "clone", "-q", "-b", "main", bare, clone).Run())
	return func(name, content string) string {
		commit(t, clone, name, content)
		made, err := exec.Command("git", "-C", clone, "rev-parse", "HEAD").Output()
		require.NoError(t, err)
		require.NoError(t, exec.Command("git", "-C", clone, "push", "-q", "origin", "HEAD:refs/heads/later-"+strings.TrimSpace(string(made))).Run())
		return strings.TrimSpace(string(made))
	}
}

// pushedTo is the body of GitHub's push event for acme/greet's main branch.
const pushedTo = `{"ref":"refs/heads/main","repository":{"full_name":"acme/greet"}}`

// deliver posts a GitHub webhook delivery of event to hq, signed with key as GitHub signs it.
func deliver(started site, event, body, key string) reply {
	call, err := http.NewRequest(http.MethodPost, started.url+"/github", strings.NewReader(body))
	if err != nil {
		return reply{err: err}
	}
	signer := hmac.New(sha256.New, []byte(key))
	signer.Write([]byte(body))
	call.Header.Set("X-GitHub-Event", event)
	call.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(signer.Sum(nil)))
	response, err := client.Do(call)
	if err != nil {
		return reply{err: err}
	}
	defer func() { _ = response.Body.Close() }()
	text, err := io.ReadAll(response.Body)
	return reply{status: response.StatusCode, body: string(text), err: err}
}

// signing is the secret hq keeps under home for GitHub to sign its webhook deliveries with.
func signing(t *testing.T, home string) string {
	t.Helper()
	key, err := os.ReadFile(filepath.Join(home, ".hq", "github"))
	require.NoError(t, err)
	return strings.TrimSpace(string(key))
}

// waiting runs a task until its finished work waits on a review card that names where, and returns its worktree and the card.
func waiting(t *testing.T, turns <-chan turn, started site, cookie, repo, where string) (string, string) {
	t.Helper()
	worker := begin(t, turns, assign(t, started, cookie, greetingTask, repo))
	commit(t, worker.dir, "greeting.txt", "Hello!\n")
	worker.print <- typed(greetingDone)
	return worker.dir, waitForCard(t, started, cookie, "<b>"+where+"</b>")
}

func TestPullRequestMergedWhileHQWasDownClosesItsTaskAtStart(t *testing.T) {
	identity(t)
	turns := agents(t)
	repo := repository(t)
	bare := origin(t, repo, "git@github.com:acme/greet.git")
	store, home := t.TempDir(), t.TempDir()
	first := start(t, store, home)
	cookie := pair(t, first)
	waiting(t, turns, first, cookie, repo, "acme/greet")
	require.Equal(t, 0, first.stop())
	states, err := filepath.Glob(filepath.Join(bare, "gh.state.*"))
	require.NoError(t, err)
	require.Len(t, states, 1)
	require.NoError(t, os.WriteFile(states[0], []byte("MERGED "+pullRequest+"\n"), 0o600))

	second := start(t, store, home)

	// No delivery came, so the check hq makes at each start found the merge and closed the task.
	require.Eventually(t, func() bool {
		return strings.Contains(page(second, cookie, "/tasks").body, "<span>merged ")
	}, patience, tick)
	assert.NotContains(t, page(second, cookie, "/").body, "<article ")
}

func TestOldestOpenTasksGetTheWorkersAfterARestart(t *testing.T) {
	turns := agents(t)
	store, home, repo := t.TempDir(), t.TempDir(), repository(t)
	started := start(t, store, home)
	cookie := pair(t, started)
	first := assign(t, started, cookie, "First task", repo)
	begin(t, turns, first)
	second := assign(t, started, cookie, "Second task", repo)
	begin(t, turns, second)
	third := assign(t, started, cookie, "Third task", repo)
	// The third task has waited the whole time, so its worktree does not exist yet.
	require.Equal(t, 0, started.stop())

	start(t, store, home)

	running := next(t, turns).flags + next(t, turns).flags
	assert.Contains(t, running, "--resume\n"+first+"\n")
	assert.Contains(t, running, "--resume\n"+second+"\n")
	assert.NotContains(t, running, third)
	assert.Empty(t, turns)
}

func TestTaskTheOrchestratorHoldsWaitsForTheWorkAheadOfItNotForATaskThatUnblocksThatWork(t *testing.T) {
	identity(t)
	turns, orders := crew(t)
	repo, _ := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	first := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, first)
	second := assign(t, started, cookie, "Say goodbye", repo)
	next(t, orders).print <- typed(`{"reply":"","tasks":[],"order":[],"held":[2],"principle":false}`)

	// The first task's work stops on hq's own judge, and the orchestrator adds a task to unblock it, which goes first.
	commit(t, worker.dir, "greet.go", greetingCode)
	worker.print <- typed(greetingDone)
	next(t, turns).print <- ""
	next(t, turns).print <- typed(`{"text":"Make the judge answer","dir":"` + repo + `"}`)
	waitForCard(t, started, cookie, "hq added a task to unblock this")
	begin(t, turns, fixFor(t, started, first))

	// The held task waits for the work the orchestrator put ahead of it, and starts once that work closes, while the
	// task added to unblock it is still open.
	tasks := page(started, cookie, "/tasks").body
	assert.Contains(t, tasks, "<span>waiting for #1 to close</span>")
	assert.NotContains(t, tasks, "waiting for #3")
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, first).status)
	begin(t, turns, second)
}

func TestSessionsAreGivenTheAddressHqListensOn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ctx, cancel := context.WithCancel(context.Background())
	reader, writer := io.Pipe()
	exit := make(chan int, 1)
	go func() {
		exit <- hq.Run(ctx, []string{"-listen", "127.0.0.2", "-port", "0", t.TempDir()}, hq.Options{Stdout: writer, Stderr: io.Discard})
		_ = writer.Close()
	}()
	t.Cleanup(func() {
		cancel()
		<-exit
	})
	lines := bufio.NewReader(reader)
	for range 2 {
		// Both lines are read: hq blocks on printing the second until someone does.
		_, err := lines.ReadString('\n')
		require.NoError(t, err)
	}

	// A worker in another container has a loopback of its own, so the file names the one address hq is on.
	address, err := os.ReadFile(filepath.Join(home, ".hq", "url"))
	require.NoError(t, err)
	assert.Regexp(t, `^http://127\.0\.0\.2:\d+\n$`, string(address))
}

func TestListenFlagWidensTheAddressButSessionsKeepLoopback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ctx, cancel := context.WithCancel(context.Background())
	reader, writer := io.Pipe()
	exit := make(chan int, 1)
	go func() {
		exit <- hq.Run(ctx, []string{"-listen", "0.0.0.0", "-port", "0", t.TempDir()}, hq.Options{Stdout: writer, Stderr: io.Discard})
		_ = writer.Close()
	}()
	t.Cleanup(func() {
		cancel()
		<-exit
	})
	lines := bufio.NewReader(reader)
	listening, err := lines.ReadString('\n')
	require.NoError(t, err)
	// Go reports an all-addresses listener as [::] when the machine has IPv6.
	assert.Regexp(t, `(\[::\]|0\.0\.0\.0):`, listening)
	assert.NotContains(t, listening, "127.0.0.1")
	// The second line must be read too: hq blocks on printing it until someone does.
	_, err = lines.ReadString('\n')
	require.NoError(t, err)

	// A listener on every address is on loopback too, which is where sessions and workers beside hq reach it.
	address, err := os.ReadFile(filepath.Join(home, ".hq", "url"))
	require.NoError(t, err)
	assert.Regexp(t, `^http://127\.0\.0\.1:\d+\n$`, string(address))
	conn, err := net.Dial("tcp", strings.TrimSpace(strings.TrimPrefix(string(address), "http://")))
	require.NoError(t, err)
	_ = conn.Close()
}

const (
	markItem   = "The greeting ends with a punctuation mark"
	aloneItem  = "Nothing but the greeting changes"
	periodItem = "The greeting ends with a period"
	checked    = `{"criteria":["` + markItem + `","  ` + aloneItem + `  "]}`
)
