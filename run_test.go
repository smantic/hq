package hq_test

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/smantic/hq"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/workflowservice/v1"
	carrier "go.temporal.io/sdk/client"
)

func TestClaudeIsStartedWithoutHqsTokensAndCannotReadThem(t *testing.T) {
	turns := agents(t)
	repo, bare := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	for _, name := range []string{
		"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "BWS_ACCESS_TOKEN",
		"TEMPORAL_TLS_CLIENT_KEY_DATA",
	} {
		t.Setenv(name, "secret")
	}
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	assert.Empty(t, worker.tokens)
	// Nor can it read them where hq keeps them. A root user still can, as root reads any program's memory.
	assert.Empty(t, worker.environ)
	commit(t, worker.dir, "greet.go", greetingCode)
	worker.print <- typed(greetingDone)
	judge := next(t, turns)
	assert.Empty(t, judge.tokens)
	assert.Empty(t, judge.environ)

	judge.print <- typed(passed)

	// hq's own gh still has the token: it pushes, checks and merges with it.
	require.Eventually(t, func() bool { return strings.Contains(calls(t, bare), "pr merge hq/"+id+" ") }, patience, tick)
	// The fake writes the token just after the call, so a read in between finds the file empty.
	require.Eventually(t, func() bool {
		token, err := os.ReadFile(filepath.Join(bare, "gh.token"))
		return err == nil && string(token) == "secret\n"
	}, patience, tick)
}

func TestCIScriptIsStartedWithoutTemporalsSettings(t *testing.T) {
	turns := agents(t)
	// A test that starts hq, as hq's own do, would take up a certificate without its key and stop at once.
	// The repository's branch has no greet.go, so only the work fails the script.
	repo, _ := scripted(t, "#!/bin/sh\n[ -e greet.go ] || exit 0\necho \"settings:$TEMPORAL_TLS_CLIENT_CERT_DATA$TEMPORAL_TLS_CLIENT_KEY_DATA"+
		"$TEMPORAL_TLS_SERVER_CA_CERT_DATA$TEMPORAL_TLS_SERVER_NAME.\"\nexit 1\n")
	for _, name := range []string{
		"TEMPORAL_TLS_CLIENT_CERT_DATA", "TEMPORAL_TLS_CLIENT_KEY_DATA", "TEMPORAL_TLS_SERVER_CA_CERT_DATA",
		"TEMPORAL_TLS_SERVER_NAME",
	} {
		t.Setenv(name, "hq's")
	}
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greet.go", greetingCode)

	worker.print <- typed(greetingDone)

	assert.Contains(t, next(t, turns).stdin, "and it ended:\nsettings:.\nsh: exit status 1")
}

func TestTaskOnAnotherMachineRunsThroughItsRunnerAndMergesOnATap(t *testing.T) {
	turns := agents(t)
	repo, address := repository(t), temporal(t)
	started := start(t, t.TempDir(), t.TempDir(), "-temporal", address)
	stop := runner(t, address, "lime")
	cookie := pair(t, started)
	id := delegate(t, started, cookie, greetingTask, repo, "lime")
	worker := begin(t, turns, id)
	// The worktree is beside the repository: hq's store is not on the other machine.
	assert.Equal(t, filepath.Join(repo+".hq", id), worker.dir)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")
	worker.print <- typed(greetingDone)
	// The orchestrator's rule reads hq's own disk, so work on another machine always waits for the tap.
	review := waitForCard(t, started, cookie, "Not merged: this work is on lime, where hq cannot yet check a change against your principles folder, so it merges only with you.")
	assert.Contains(t, page(started, cookie, "/").body, "- greeting.txt: 1 line changed")
	assert.Contains(t, page(started, cookie, "/tasks").body, filepath.Base(repo)+" on lime")
	_, err := os.Stat(filepath.Join(repo, "greeting.txt"))
	require.ErrorIs(t, err, os.ErrNotExist)

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Accept"}}).status)

	require.Eventually(t, func() bool {
		stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
		return err == nil && strings.Contains(string(stored), "by: device\nanswer: Accept\n")
	}, patience, tick)
	merged, err := os.ReadFile(filepath.Join(repo, "greeting.txt"))
	require.NoError(t, err)
	assert.Equal(t, "Hello!\n", string(merged))
	assert.Empty(t, turns)
	assert.Equal(t, 0, stop())
}

func TestHqAndItsRunnersReachTemporalOnlyWithACertificateItTrusts(t *testing.T) {
	address := guarded(t, temporal(t))
	trusted := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: authority.Certificate[0]}))
	certificate, key := issue(t, "hq", authority)
	foreign, foreignKey := issue(t, "hq", founded())
	for _, test := range []struct {
		name                        string
		certificate, key, authority string
	}{
		{"with no certificate", "", "", trusted},
		{"with a certificate from another authority", foreign, foreignKey, trusted},
		{"with a key that is not its certificate's", certificate, foreignKey, trusted},
		{"with no certificate in the server's authority", certificate, key, "not a certificate"},
	} {
		t.Run(test.name, func(t *testing.T) {
			certified(t, test.certificate, test.key, test.authority)
			assert.Equal(t, 1, hq.Run(context.Background(), []string{"-temporal", address, "-runner", "lime"}, hq.Options{Stdout: io.Discard, Stderr: io.Discard}))
		})
	}

	// With a certificate the server trusts, hq and its runner carry a task through Temporal as they do without TLS.
	certified(t, certificate, key, trusted)
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir(), "-temporal", address)
	runner(t, address, "lime")
	cookie := pair(t, started)
	id := delegate(t, started, cookie, greetingTask, repo, "lime")
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")
	worker.print <- typed(greetingDone)
	waitForCard(t, started, cookie, "Not merged: this work is on lime, where hq cannot yet check a change against your principles folder, so it merges only with you.")
}

// certified gives hq a client certificate for Temporal by Temporal's own variables, and the authority it checks the
// server's certificate against.
func certified(t *testing.T, certificate, key, authority string) {
	t.Helper()
	t.Setenv("TEMPORAL_TLS_CLIENT_CERT_DATA", certificate)
	t.Setenv("TEMPORAL_TLS_CLIENT_KEY_DATA", key)
	t.Setenv("TEMPORAL_TLS_SERVER_CA_CERT_DATA", authority)
	t.Setenv("TEMPORAL_TLS_SERVER_NAME", "temporal")
}

// issue returns a certificate for name that serves and calls, signed by the authority by, and its key, as PEM.
func issue(t *testing.T, name string, by tls.Certificate) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	signed, err := x509.CreateCertificate(rand.Reader, template, by.Leaf, &key.PublicKey, by.PrivateKey)
	require.NoError(t, err)
	private, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: signed})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}))
}

// guarded puts TLS in front of the Temporal server at address, as the cluster does: it serves as temporal, and takes
// only a client with a certificate from the test's authority. It returns its own address.
func guarded(t *testing.T, address string) string {
	t.Helper()
	certificate, key := issue(t, "temporal", authority)
	pair, err := tls.X509KeyPair([]byte(certificate), []byte(key))
	require.NoError(t, err)
	clients := x509.NewCertPool()
	clients.AddCert(authority.Leaf)
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{pair}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clients,
		NextProtos: []string{"h2"}, MinVersion: tls.VersionTLS12,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			near, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = near.Close() }()
				secured, ok := near.(*tls.Conn)
				if !ok || secured.Handshake() != nil {
					return
				}
				far, err := net.Dial("tcp", address)
				if err != nil {
					return
				}
				defer func() { _ = far.Close() }()
				go func() { _, _ = io.Copy(far, near) }()
				_, _ = io.Copy(near, far)
			}()
		}
	}()
	return listener.Addr().String()
}

func TestTaskWaitsForItsMachineToComeBack(t *testing.T) {
	for _, test := range []struct {
		name string
		// machine is the one the task names, and runs the runner the test stops. flags are hq's own.
		named, machine string
		flags          []string
		card           string
	}{
		{"AMachineItNames", "lime", "lime", nil, "Not merged: this work is on lime"},
		{"TheWorkersMachine", "", "pool", []string{"-workers", "pool"}, "Not merged: no GitHub Actions workflow checks this work"},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			repo, address := repository(t), temporal(t)
			started := start(t, t.TempDir(), t.TempDir(), append([]string{"-temporal", address}, test.flags...)...)
			stop := runner(t, address, test.machine)
			cookie := pair(t, started)
			id := delegate(t, started, cookie, greetingTask, repo, test.named)
			begin(t, turns, id).print <- typed(greetingAsk)
			asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
			require.Equal(t, 0, stop())

			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)

			// A command that no runner took within its time ends as a failed workflow. hq starts the same command again,
			// and again.
			reached, err := carrier.Dial(carrier.Options{HostPort: address})
			require.NoError(t, err)
			defer reached.Close()
			require.Eventually(t, func() bool {
				listed, err := reached.ListWorkflow(context.Background(), &workflowservice.ListWorkflowExecutionsRequest{Query: "WorkflowType = 'run' AND ExecutionStatus = 'Failed'"})
				if err != nil {
					return false
				}
				untaken := map[string]int{}
				for _, execution := range listed.GetExecutions() {
					events := reached.GetWorkflowHistory(context.Background(), execution.GetExecution().GetWorkflowId(), execution.GetExecution().GetRunId(), false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
					first, err := events.Next()
					if err != nil {
						return false
					}
					given := first.GetWorkflowExecutionStartedEventAttributes().GetInput().String()
					if untaken[given]++; untaken[given] == 3 {
						return true
					}
				}
				return false
			}, time.Minute, 100*time.Millisecond)
			assert.NotContains(t, page(started, cookie, "/").body, "<article ")
			// The Tasks page says what the task waits for.
			assert.Contains(t, page(started, cookie, "/tasks").body, "<span>waiting for "+test.machine+" to come on</span>")

			// Once the machine is back, the worker's turn runs there and the task goes on as if it had never been away.
			runner(t, address, test.machine)
			worker := next(t, turns)
			require.Eventually(t, func() bool {
				return strings.Contains(page(started, cookie, "/tasks").body, "<span>working</span>")
			}, patience, tick)
			assert.NotContains(t, page(started, cookie, "/tasks").body, "to come on")
			require.Contains(t, worker.flags, "--resume\n"+id+"\n")
			assert.Equal(t, "Period", worker.stdin)
			commit(t, worker.dir, "greeting.txt", "Hello.\n")
			worker.print <- typed(greetingDone)
			waitForCard(t, started, cookie, test.card)
			assert.Empty(t, turns)
		})
	}
}

func TestWorkerOnTheWorkersRunnerOutlivesHqAndIsJoinedByTheNext(t *testing.T) {
	turns := agents(t)
	repo, address, store, home := repository(t), temporal(t), t.TempDir(), t.TempDir()
	started := start(t, store, home, "-temporal", address, "-workers", "pool")
	runner(t, address, "pool")
	cookie := pair(t, started)
	// The task names no machine, so its worker runs on the runner hq was given, in the worktree hq made in its own store.
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	assert.Equal(t, filepath.Join(store, "work", id), worker.dir)
	reached, err := carrier.Dial(carrier.Options{HostPort: address})
	require.NoError(t, err)
	defer reached.Close()
	require.Equal(t, 1, joins(reached, id))

	require.Equal(t, 0, started.stop())
	// The worker is not hq's child, so it goes on while hq is away.
	select {
	case <-worker.gone:
		require.FailNow(t, "the worker stopped with hq")
	default:
	}
	again := start(t, store, home, "-temporal", address, "-workers", "pool")
	require.Eventually(t, func() bool { return joins(reached, id) == 2 }, patience, tick)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")
	worker.print <- typed(greetingDone)

	// The next hq reads the result of the turn it found running, and started no second worker.
	waitForCard(t, again, cookie, "Not merged: no GitHub Actions workflow checks this work, and nothing merges untested without you.")
	assert.Contains(t, page(again, cookie, "/").body, "- greeting.txt: 1 line changed")
	assert.Empty(t, turns)
}

func TestChatTurnOnTheOrchestratorsRunnerOutlivesHqAndIsJoinedByTheNext(t *testing.T) {
	turns := agents(t)
	address, store, home := temporal(t), t.TempDir(), t.TempDir()
	started := start(t, store, home, "-temporal", address, "-orchestrator", "brain")
	runner(t, address, "brain")
	cookie := pair(t, started)
	message := uuid.New().String()
	posted := request(context.Background(), http.MethodPost, started.url+"/chat", "Cookie", cookie, url.Values{"id": {message}, "message": {"What is open?"}}.Encode())
	require.Equal(t, http.StatusSeeOther, posted.status)
	// The turn runs where its runner was started, whose home keeps the conversation's session.
	turn := next(t, turns)
	here, err := os.Getwd()
	require.NoError(t, err)
	assert.Equal(t, here, turn.dir)
	reached, err := carrier.Dial(carrier.Options{HostPort: address})
	require.NoError(t, err)
	defer reached.Close()
	require.Equal(t, 1, joins(reached, message))

	require.Equal(t, 0, started.stop())
	select {
	case <-turn.gone:
		require.FailNow(t, "the turn stopped with hq")
	default:
	}
	again := start(t, store, home, "-temporal", address, "-orchestrator", "brain")
	require.Eventually(t, func() bool { return joins(reached, message) == 2 }, patience, tick)
	turn.print <- typed(`{"reply":"Nothing is open.","tasks":[]}`)

	// The next hq stores the reply of the turn it found running, and started no second one.
	require.Eventually(t, func() bool {
		return strings.Contains(page(again, cookie, "/chat").body, `<p class="reply">Nothing is open.</p>`)
	}, patience, tick)
	assert.Empty(t, turns)
}

func TestQuietWorkerOnTheWorkersRunnerIsStoppedByRetry(t *testing.T) {
	turns := agents(t)
	repo, address := repository(t), temporal(t)
	started := start(t, t.TempDir(), t.TempDir(), "-temporal", address, "-workers", "pool", "-quiet", "300ms")
	runner(t, address, "pool")
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	quiet := waitForCard(t, started, cookie, "The worker has not read, edited or run anything for under a second.")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {quiet}, "q0": {"Retry"}}).status)

	// The runner stops the worker the way a cancel does, and the same turn runs again there.
	stopped(t, worker)
	again := next(t, turns)
	assert.Contains(t, again.flags, "--resume\n"+id+"\n")
	commit(t, again.dir, "greeting.txt", "Hello!\n")
	again.print <- typed(greetingDone)
	waitForCard(t, started, cookie, "- greeting.txt: 1 line changed")
}

func TestRunnerToldToStopFinishesTheTurnInHand(t *testing.T) {
	turns := agents(t)
	repo, address := repository(t), temporal(t)
	started := start(t, t.TempDir(), t.TempDir(), "-temporal", address, "-workers", "pool")
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	reader, writer := io.Pipe()
	exit := make(chan int, 1)
	go func() {
		exit <- hq.Run(ctx, []string{"-temporal", address, "-runner", "pool"}, hq.Options{Stdout: writer, Stderr: io.Discard})
	}()
	lines := bufio.NewReader(reader)
	line, err := lines.ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "running commands for pool\n", line)
	cookie := pair(t, started)
	worker := begin(t, turns, assign(t, started, cookie, greetingTask, repo))

	// A deploy of the runner tells it to stop in the middle of the worker's turn, and starts the new one beside it.
	stop()
	line, err = lines.ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "stopping once the commands in hand are done\n", line)
	runner(t, address, "pool")
	commit(t, worker.dir, "greeting.txt", "Hello!\n")
	worker.print <- typed(greetingDone)

	// The turn ran to its end and hq read its result, asking the new runner about the worktree. Only then did the old runner go.
	waitForCard(t, started, cookie, "Not merged: no GitHub Actions workflow checks this work, and nothing merges untested without you.")
	assert.Equal(t, 0, <-exit)
}

func TestWorkerLeftRunningOnAnotherMachineIsJoinedNotDoubled(t *testing.T) {
	turns := agents(t)
	repo, address, id := repository(t), temporal(t), uuid.New().String()
	started := start(t, t.TempDir(), t.TempDir(), "-temporal", address)
	runner(t, address, "lime")
	cookie := pair(t, started)
	// An hq that died without a word leaves its worker's turn running on the other machine, under the task's id.
	reached, err := carrier.Dial(carrier.Options{HostPort: address})
	require.NoError(t, err)
	defer reached.Close()
	_, err = reached.ExecuteWorkflow(context.Background(), carrier.StartWorkflowOptions{ID: id, TaskQueue: "hq"}, "run", "lime",
		map[string]any{"Dir": repo, "Input": "the turn that was left running", "Name": "claude", "Args": []string{"--resume", id}})
	require.NoError(t, err)
	left := next(t, turns)
	require.Equal(t, "the turn that was left running", left.stdin)

	added := request(context.Background(), http.MethodPost, started.url+"/tasks", "Cookie", cookie, url.Values{"id": {id}, "text": {greetingTask}, "dir": {repo}, "machine": {"lime"}}.Encode())
	require.NoError(t, added.err)
	require.Equal(t, http.StatusSeeOther, added.status)
	// hq joins that turn where it would have started one, which the turn's history records.
	require.Eventually(t, func() bool { return joins(reached, id) == 1 }, patience, tick)
	// What the turn prints is the task's result, and no second worker was started beside it. The turn committed nothing,
	// which its card says.
	left.print <- typed(greetingDone)

	waitForCard(t, started, cookie, "Not merged: the work changes nothing")
	assert.Empty(t, turns)
}

func TestCancelStopsAWorkerOnAnotherMachine(t *testing.T) {
	turns := agents(t)
	repo, address := repository(t), temporal(t)
	started := start(t, t.TempDir(), t.TempDir(), "-temporal", address)
	runner(t, address, "lime")
	cookie := pair(t, started)
	id := delegate(t, started, cookie, greetingTask, repo, "lime")
	worker := begin(t, turns, id)

	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)

	stopped(t, worker)
	assert.Equal(t, 0, started.stop())
}

func TestPushThatCannotReachGitHubIsTriedAgain(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	bare := origin(t, repo, "git@github.com:acme/greet.git")
	// The first push finds no network, as when the name github.com does not resolve for a moment. The real git runs otherwise.
	real, err := exec.LookPath("git")
	require.NoError(t, err)
	bin, dropped := t.TempDir(), filepath.Join(t.TempDir(), "dropped")
	require.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\n"+
		`case " $* " in *" push "*) if [ ! -f "`+dropped+`" ]; then touch "`+dropped+`"; echo "fatal: unable to access 'https://github.com/acme/greet.git/': Could not resolve host: github.com" >&2; exit 128; fi ;; esac`+"\n"+
		`exec "`+real+`" "$@"`+"\n"), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")
	made, err := exec.Command("git", "-C", worker.dir, "rev-parse", "HEAD").Output()
	require.NoError(t, err)

	worker.print <- typed(greetingDone)

	waitForCard(t, started, cookie, "go test passes")
	_, err = os.Stat(dropped)
	require.NoError(t, err)
	pushed, err := exec.Command("git", "-C", bare, "rev-parse", "refs/heads/hq/"+id).Output()
	require.NoError(t, err)
	assert.Equal(t, string(made), string(pushed))
	queue := page(started, cookie, "/").body
	assert.NotContains(t, queue, "Not pushed for review")
	assert.Contains(t, queue, `<a class="review" href="`+pullRequest+`">Review on GitHub</a>`)
}

func TestFetchThatAnotherFetchRacedIsTriedAgain(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	bare := origin(t, repo, "git@github.com:acme/greet.git")
	// Once the worker is done, the next fetch of origin finds a ref another fetch in the repository moved meanwhile, as
	// fetches that overlap do. The real git runs otherwise.
	real, err := exec.LookPath("git")
	require.NoError(t, err)
	bin, armed, raced := t.TempDir(), filepath.Join(t.TempDir(), "armed"), filepath.Join(t.TempDir(), "raced")
	require.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\n"+
		`case " $* " in *" fetch -q origin "*) if [ -f "`+armed+`" ] && [ ! -f "`+raced+`" ]; then touch "`+raced+`"; echo "error: cannot lock ref 'refs/remotes/origin/main': is at 3c5faa5 but expected c9b34e6" >&2; exit 1; fi ;; esac`+"\n"+
		`exec "`+real+`" "$@"`+"\n"), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")
	made, err := exec.Command("git", "-C", worker.dir, "rev-parse", "HEAD").Output()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(armed, nil, 0o600))

	worker.print <- typed(greetingDone)

	waitForCard(t, started, cookie, "go test passes")
	_, err = os.Stat(raced)
	require.NoError(t, err)
	pushed, err := exec.Command("git", "-C", bare, "rev-parse", "refs/heads/hq/"+id).Output()
	require.NoError(t, err)
	assert.Equal(t, string(made), string(pushed))
	queue := page(started, cookie, "/").body
	assert.NotContains(t, queue, "Not pushed for review")
	assert.Contains(t, queue, `<a class="review" href="`+pullRequest+`">Review on GitHub</a>`)
}

func TestWorkerRefusedAtAUsageLimitRunsTheSameTurnOnceItResets(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	begin(t, turns, id).print <- typed(greetingAsk)
	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)
	resets := time.Now().Add(2 * time.Second).Truncate(time.Second).UTC()

	next(t, turns).print <- refusal(resets) + "\n" + `{"is_error":true,"result":"You've hit your limit"}`

	// The task waits for the limit to reset, with no card and no new session started in place of the refused one.
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "starts "+resets.Local().Format("Jan 2 at 3:04 PM"))
	}, patience, tick)
	assert.Contains(t, page(started, cookie, "/").body, "Nothing is waiting on you.")
	again := next(t, turns)
	assert.Contains(t, again.flags, "--resume\n"+id+"\n")
	assert.Equal(t, "Period", again.stdin)
	again.print <- typed(greetingAsk)
	waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
	require.NoError(t, err)
	// The refused run did no turn's work.
	assert.Contains(t, string(stored), "turns: 2\n")
}

func TestShareFollowsTheWeeksLimitAsHqMeasuresIt(t *testing.T) {
	week := time.Now().Add(72 * time.Hour).Truncate(time.Second).UTC()
	ended := time.Now().Add(-time.Hour).Truncate(time.Second).UTC()
	// run is one run of the worker: the week's meter at its first reply and at its last, when that week ends, the
	// session's cost after it, and the next run's --max-budget-usd, empty for no cap.
	type run struct {
		first, last float64
		ends        time.Time
		cost, limit string
	}
	for _, test := range []struct {
		name string
		runs []run
	}{
		// From 20%, $1 moved the meter at most 3 points: the week is at least $33.33, and the share of 10% is $3.33.
		// From 20% again, $1.50 moved it at most 4 points, which gives $37.50: the larger.
		{"TheMeterClimbs", []run{{0.2, 0.22, week, "1", "2.33"}, {0.22, 0.23, week, "1.5", "2.25"}}},
		// The meter jumped to 40%. From there 50 cents moved it at most 2 points, so the week is $25 now, not $33.33.
		{"TheLimitIsCut", []run{{0.2, 0.22, week, "1", "2.33"}, {0.4, 0.41, week, "1.5", "1.00"}}},
		// The meter fell to 5%, so the week keeps its $33.33 and is measured again from there. From 6%, $2 moved it at
		// most 5 points, which gives $40.
		{"TheMeterFalls", []run{{0.2, 0.22, week, "1", "2.33"}, {0.05, 0.06, week, "1.1", "2.23"}, {0.06, 0.1, week, "3.1", "0.90"}}},
		// A week that has ended caps nothing. The new one is measured from its own runs alone: 20 cents moved its meter at
		// most 2 points, so it is at least $10.
		{"ANewWeekBegins", []run{{0.2, 0.22, ended, "1", ""}, {0.01, 0.02, week, "1.2", "0.80"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			repo := repository(t)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			id := assign(t, started, cookie, greetingTask, repo)
			worker := begin(t, turns, id)
			require.Equal(t, http.StatusSeeOther, allot(started, cookie, repo, "", "10").status)
			asked := ""
			for _, step := range test.runs {
				worker.print <- limits(step.first, step.ends) + "\n" + limits(step.last, step.ends) + "\n" + costing(greetingAsk, step.cost)
				latest := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
				require.NotEqual(t, asked, latest)
				asked = latest
				require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)

				worker = next(t, turns)

				if step.limit == "" {
					assert.NotContains(t, worker.flags, "--max-budget-usd")
				} else {
					assert.Contains(t, worker.flags, "--max-budget-usd\n"+step.limit+"\n")
				}
			}
		})
	}
}

func TestOrchestratorsTurnsMeasureTheWeekToo(t *testing.T) {
	turns, checks := readers(t)
	repo, week := repository(t), time.Now().Add(72*time.Hour).Truncate(time.Second).UTC()
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	read := next(t, checks)
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, repo, "", "10").status)

	// The orchestrator's read of the task cost 50 cents, from 20% to 21%.
	read.print <- limits(0.2, week) + "\n" + limits(0.21, week) + "\n" + costing(`{"questions":[]}`, "0.5")

	// 50 cents moved the meter at most 2 points, so the week is at least $25, and the share of 10% is $2.50. The read
	// used 50 cents of it.
	assert.Contains(t, begin(t, turns, id).flags, "--max-budget-usd\n2.00\n")
}

func TestTaskWaitingForItsShareStartsOnceTheMeasureGivesItRoom(t *testing.T) {
	turns := agents(t)
	repo, other, week := repository(t), repository(t), time.Now().Add(72*time.Hour).Truncate(time.Second).UTC()
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	// Other sessions moved the meter alongside this run: from 10%, $3 moved it at most 7 points, which gives $42.86.
	begin(t, turns, id).print <- limits(0.1, week) + "\n" + limits(0.16, week) + "\n" + costing(greetingAsk, "3")
	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, repo, "", "5").status)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)
	waits := "starts " + week.Local().Format("Jan 2 at 3:04 PM")
	require.Eventually(t, func() bool { return strings.Contains(page(started, cookie, "/tasks").body, waits) }, patience, tick)

	// A task in another repository, run alone, moves the meter at most 2 points for $2: the week is at least $100.
	begin(t, turns, assign(t, started, cookie, "Greet in French", other)).print <- limits(0.16, week) + "\n" + limits(0.17, week) + "\n" + costing(greetingAsk, "2")

	// The share of 5% is $5 now, with room past the $3 used, so the waiting turn runs.
	again := next(t, turns)
	assert.Contains(t, again.flags, "--resume\n"+id+"\n")
	assert.Equal(t, "Period", again.stdin)
	assert.NotContains(t, page(started, cookie, "/tasks").body, waits)
}

func TestRunOnAMachineOfAnotherAccountLeavesTheWeeksMeasureAlone(t *testing.T) {
	turns := agents(t)
	repo, mine, address := repository(t), repository(t), temporal(t)
	week := time.Now().Add(72 * time.Hour).Truncate(time.Second).UTC()
	started := start(t, t.TempDir(), t.TempDir(), "-temporal", address)
	runner(t, address, "lime")
	cookie := pair(t, started)
	// lime may be signed in to another account, whose meter its run reads.
	begin(t, turns, delegate(t, started, cookie, greetingTask, repo, "lime")).print <- limits(0.2, week) + "\n" + limits(0.22, week) + "\n" +
		costing(`{"status":"needs_decision","report":"Which word should the greeting start with?","options":["Hello","Hi"]}`, "1")
	waitForCard(t, started, cookie, "Which word should the greeting start with?")
	id := assign(t, started, cookie, "Greet in French", mine)
	worker := begin(t, turns, id)
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, mine, "", "10").status)
	worker.print <- limits(0.22, week) + "\n" + limits(0.23, week) + "\n" + costing(greetingAsk, "0.5")
	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)

	// Only hq's own run measured the week: 50 cents moved its meter at most 2 points, so it is at least $25. The share
	// of 10% is $2.50, and $2 of it is left.
	assert.Contains(t, next(t, turns).flags, "--max-budget-usd\n2.00\n")
}

func TestSignInPushIsNotSentAgainAfterARestart(t *testing.T) {
	turns := agents(t)
	repo, address, store, home := repository(t), temporal(t), t.TempDir(), t.TempDir()
	started := start(t, store, home, "-temporal", address)
	cookie := pair(t, started)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
	// Each run says on its result line, which Claude Code prints last, that the sign-in ends in five days.
	ends := time.Now().Add(5 * 24 * time.Hour).Truncate(time.Second)
	result := func(report string) string {
		return strings.TrimSuffix(needs(t, report, "Yes"), "}") + `,"credential_expires_at":"` + ends.UTC().Format(time.RFC3339) + `"}`
	}
	alerts := func() []string {
		sent := device.received()
		bodies := make([]string, 0, len(sent))
		for _, push := range sent {
			bodies = append(bodies, device.open(t, push.body)["body"])
		}
		return bodies
	}
	signIn := "The Claude sign-in on hq's machine ends " + ends.Local().Format("Jan 2 at 3:04 PM") +
		": can you sign in again before then?"
	signIns := func() []string { return slices.DeleteFunc(alerts(), func(body string) bool { return body != signIn }) }
	id := assign(t, started, cookie, greeting, repo)
	begin(t, turns, id).print <- result("Blog draft ready.")
	waitForCard(t, started, cookie, "Blog draft ready.")
	recorded(t, filepath.Join(store, "tasks", id+".md"))
	require.Equal(t, []string{signIn}, signIns())
	require.Equal(t, 0, started.stop())

	// The next hq's first run gives the same date. Only the worker's new card is pushed.
	again := start(t, store, home, "-temporal", address)
	asked := waitForCard(t, again, cookie, "Blog draft ready.")
	require.Equal(t, http.StatusSeeOther, tap(again, cookie, url.Values{"id": {asked}, "q0": {"Yes"}}).status)
	next(t, turns).print <- result("Second draft ready.")
	waitForCard(t, again, cookie, "Second draft ready.")
	require.Eventually(t, func() bool {
		return slices.ContainsFunc(alerts(), func(body string) bool { return strings.HasPrefix(body, "Second draft ready") })
	}, patience, tick)
	assert.Len(t, alerts(), 3)
	assert.Equal(t, []string{signIn}, signIns())
	assert.Contains(t, page(again, cookie, "/").body, `<p class="warning">The Claude sign-in ends `+ends.Local().Format("Jan 2 at 3:04 PM"))
}

func TestRunnerCarriesAWorkersUsageAndResultHowEverMuchItPrinted(t *testing.T) {
	turns := agents(t)
	repo, address, store, week := repository(t), temporal(t), t.TempDir(), time.Now().Add(72*time.Hour).Truncate(time.Second).UTC()
	started := start(t, store, t.TempDir(), "-temporal", address, "-workers", "pool")
	runner(t, address, "pool")
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)

	// A file the worker read is in its stream, more than Temporal carries in one result.
	begin(t, turns, id).print <- `{"type":"user","message":{"content":"` + strings.Repeat("x", 2<<20) + `"}}` + "\n" + limits(0.2, week) + "\n" + limits(0.23, week) + "\n" + costing(greetingAsk, "1")

	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, repo, "", "10").status)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)
	// The run on the workers' machine measured the week: $1 moved the meter at most 4 points, so it is at least $25.
	// The share of 10% is $2.50, and $1.50 of it is left.
	assert.Contains(t, next(t, turns).flags, "--max-budget-usd\n1.50\n")
}
