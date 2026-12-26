package hq_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/smantic/hq"

	"github.com/google/uuid"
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

// console is a terminal UI that runs against hq: keys typed into it, what it draws, and the cookie of the phone paired beside it.
type console struct {
	keys   io.Writer
	screen *screen
	cookie string
	home   string
	// exit waits for the UI to stop and returns its exit code.
	exit func() int
}

const phrase = "correct horse battery staple"

// terminal pairs a phone with the started hq, has it open pairing for one more device, and pairs a terminal UI with that code.
// The UI runs from a home that holds hq's token, as on a machine where workers run.
func terminal(t *testing.T, started site) console {
	t.Helper()
	cookie := pair(t, started)
	require.Equal(t, http.StatusSeeOther, request(context.Background(), http.MethodPost, started.url+"/pair", "Cookie", cookie, "").status)
	home := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".hq"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".hq", "token"), []byte(started.token+"\n"), 0o600))
	console := run(t, home, []string{"-pair", pairingCode(page(started, cookie, "/").body), started.url}, phrase, phrase)
	console.cookie = cookie
	console.screen.shows(t, "waiting on you")
	return console
}

// run starts a terminal UI from home with args, and types each line given before any key.
func run(t *testing.T, home string, args []string, lines ...string) console {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	// Handed over as a file, the pipe would be polled by a reader that races its own close when the UI quits.
	input, keys, err := os.Pipe()
	require.NoError(t, err)
	drawn := &screen{}
	ctx, cancel := context.WithCancel(context.Background())
	exit := make(chan int, 1)
	go func() {
		exit <- hq.Terminal(ctx, args, hq.Options{Stdin: struct{ io.Reader }{input}, Stdout: drawn, Stderr: drawn})
	}()
	var once sync.Once
	code := 0
	stop := func() int {
		once.Do(func() { code = <-exit })
		return code
	}
	t.Cleanup(func() {
		cancel()
		stop()
		_ = keys.Close()
	})
	for _, line := range lines {
		_, err := io.WriteString(keys, line+"\n")
		require.NoError(t, err)
	}
	return console{keys: keys, screen: drawn, home: home, exit: stop}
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
	cookie := pair(t, started)
	require.Equal(t, http.StatusSeeOther, request(context.Background(), http.MethodPost, started.url+"/pair", "Cookie", cookie, "").status)

	for _, test := range []struct {
		name    string
		args    []string
		typed   string
		wantErr string
	}{
		{name: "no address", args: nil, wantErr: "usage: hq-tui"},
		{name: "two addresses", args: []string{started.url, started.url}, wantErr: "usage: hq-tui"},
		{name: "never paired", args: []string{started.url}, wantErr: "this terminal is not paired with " + started.url},
		{name: "a wrong pairing code", args: []string{"-pair", "WRONG", started.url}, typed: phrase + "\n" + phrase + "\n", wantErr: "pairing failed: That code does not work."},
		{name: "passphrases that differ", args: []string{"-pair", "WRONG", started.url}, typed: phrase + "\nsomething else\n", wantErr: "the two did not match"},
		{name: "an empty passphrase", args: []string{"-pair", "WRONG", started.url}, typed: "\n\n", wantErr: "the passphrase was empty"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", "")
			var errors bytes.Buffer
			code := hq.Terminal(context.Background(), test.args, hq.Options{Stdin: strings.NewReader(test.typed), Stdout: io.Discard, Stderr: &errors})
			assert.NotEqual(t, 0, code)
			assert.Contains(t, errors.String(), test.wantErr)
		})
	}
	// A mistake in the passphrase leaves the pairing code unspent.
	assert.NotEmpty(t, pairingCode(page(started, cookie, "/").body))
}

func TestTerminalStartedWhileHqCannotBeReachedSaysWhatToDo(t *testing.T) {
	// The address of an hq that is down: nothing answers there.
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	for _, test := range []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"never paired", []string{gone.URL}, "hq could not be reached at " + gone.URL + ". Run the same command again once it " +
			"answers. Unless this terminal is on hq's tailnet, pair it too. On a paired device tap Pair another device"},
		{"with a pairing code", []string{"-pair", "CODE", gone.URL}, "hq could not be reached at " + gone.URL + ", so this " +
			"terminal is not paired yet. The pairing code is still good: run the same command again once hq answers."},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", "")
			var errors bytes.Buffer
			code := hq.Terminal(context.Background(), test.args, hq.Options{Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: &errors})
			assert.NotEqual(t, 0, code)
			assert.Contains(t, errors.String(), test.wantErr)
			// No passphrase is asked for, since there is nothing yet to lock or open with it.
			assert.NotContains(t, errors.String(), "Choose a passphrase")
		})
	}
}

func TestTerminalOpensItsCookieOnlyWithThePassphrase(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	paired := terminal(t, started)
	paired.press(t, "q")
	require.Equal(t, 0, paired.exit())
	// Nothing in the file passes for the device cookie: it is only there locked.
	stored, err := os.ReadFile(filepath.Join(paired.home, ".config", "hq-tui"))
	require.NoError(t, err)
	for _, field := range strings.Fields(string(stored)) {
		assert.Equal(t, http.StatusUnauthorized, page(started, "hq="+field, "/").status)
	}

	refused := run(t, paired.home, []string{started.url}, "wrong", "also wrong", "still wrong")
	assert.Equal(t, 1, refused.exit())
	assert.Contains(t, refused.screen.String(), "no passphrase opened the device cookie")

	opened := run(t, paired.home, []string{started.url}, "wrong", phrase)
	opened.screen.shows(t, "Nothing is waiting on you.")
	assert.Contains(t, opened.screen.String(), "That passphrase does not open the device cookie.")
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

func TestTerminalShowsTheMarksInACardsTextThatWouldRedrawTheScreen(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	// The question sets the clipboard, then turns the rest of its line around. The first answer sets the clipboard too.
	held := ask(started, `{"id":"1","question":"\u001b]52;c;ZXZpbA==\u0007Move the media stack \u202eto lime?","options":["Move it\u001b]52;c;b3B0aW9u\u0007","Leave it"]}`)
	console := terminal(t, started)
	console.screen.shows(t, "␛]52;c;ZXZpbA==␇Move the media stack <U+202E>to lime?")

	console.press(t, enter)
	console.screen.shows(t, "Move it␛]52;c;b3B0aW9u␇")
	assert.NotContains(t, console.screen.String(), "\x1b]52")
	assert.NotContains(t, console.screen.String(), "\u202e")

	// The answer is the agent's own option, as it sent it.
	console.press(t, enter)
	answered := await(t, held)
	require.NoError(t, answered.err)
	assert.Equal(t, "Move it\x1b]52;c;b3B0aW9u\x07", answered.body)
}

func TestTerminalShowsACardsTaskAndWhatEachAnswerDoes(t *testing.T) {
	_, checks := readers(t)
	started := start(t, t.TempDir(), t.TempDir())
	console := terminal(t, started)
	assign(t, started, console.cookie, greeting, named(t, "shop"))
	next(t, checks).print <- typed(`{"questions":[{"question":"Which mark should the greeting end with?","options":["Period","Exclamation mark"],"quote":"","why":"","important":true}],"budget":1}`)

	// The card names its task by number and shows its text, then says what its answers are for.
	console.screen.shows(t, "#1 · shop")
	console.screen.shows(t, "Task: "+greeting)
	console.screen.shows(t, "Your task does not say.")

	// Answering, each answer says what it does, and the one the orchestrator recommends is marked.
	console.press(t, enter)
	console.screen.shows(t, "Ends the task. Its other cards go with it.")
	console.screen.shows(t, "Period · Recommended")
}

func TestTerminalLeadsAReviewWithItsSummaryAsTheQueuePageDoes(t *testing.T) {
	turns, summaries := scribes(t)
	started := start(t, t.TempDir(), t.TempDir())
	console := terminal(t, started)
	id := assign(t, started, console.cookie, greetingTask, repository(t))
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")
	worker.print <- typed(greetingDone)
	next(t, summaries).print <- typed(`{"summary":"The greeting now ends with an exclamation mark."}`)

	// The summary leads the card with no label before it, and the worker's own words follow it.
	console.screen.shows(t, "The greeting now ends with an exclamation mark.")
	console.screen.shows(t, "The greeting ends with an exclamation mark. go test passes.")
	assert.NotContains(t, console.screen.String(), "In short:")
}

func TestTerminalSetsClosingTheTaskApartAndAsksOnceMore(t *testing.T) {
	_, checks := readers(t)
	started := start(t, t.TempDir(), t.TempDir())
	console := terminal(t, started)
	assign(t, started, console.cookie, greeting, named(t, "shop"))
	next(t, checks).print <- typed(`{"questions":[{"question":"Which mark should the greeting end with?","options":["Period","Exclamation mark"],"quote":"","why":"","important":true}],"budget":1}`)
	console.screen.shows(t, "Which mark should the greeting end with?")

	// Close task comes after the typed answer, as it sits below the form on the Queue page, and asks once more.
	console.press(t, enter, down, down, down, enter)
	console.screen.shows(t, "Press enter again to close this task. Any other key keeps it.")

	// Any other key keeps the task: up moves to the typed answer, where enter asks for its text.
	console.press(t, "\x1b[A", enter)
	console.screen.shows(t, "Type an answer first, or pick one above it.")
	console.press(t, down, enter)
	console.screen.shows(t, "Press enter again to close this task.", "Type an answer first")
	assert.Contains(t, page(started, console.cookie, "/").body, "Which mark should the greeting end with?")

	console.press(t, enter)
	console.screen.shows(t, "Answered.")
	assert.Contains(t, page(started, console.cookie, "/tasks").body, `<header data-state="closed"><span>#1</span>`)
}

func TestTerminalShowsWhatAProposalSaysUnderItsText(t *testing.T) {
	store := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(store, "asks"), 0o700))
	id := uuid.New().String()
	stored := "---\nid: " + id + "\nkind: proposal\nsession: evaluation-earlier\ndir: " + repository(t) +
		"\ncreated: " + time.Now().UTC().Format(time.RFC3339) + "\nby: orchestrator\nbudget: 3\nstops: Lint fails, 3 of 10" +
		"\nunverified: No task since ran the linter.\n---\n\nAdd a lint step\n"
	require.NoError(t, os.WriteFile(filepath.Join(store, "asks", id+".md"), []byte(stored), 0o600))
	started := start(t, store, t.TempDir())

	console := terminal(t, started)

	// As on its card on the Queue page: what should stop once its task is done, what it may use, and what is not verified.
	console.screen.shows(t, "Add a lint step")
	console.screen.shows(t, "When it is done, this should stop: Lint fails, 3 of 10")
	console.screen.shows(t, "If you add it, it may use 3 points.")
	console.screen.shows(t, "Not verified: the last review could not tell")
	console.screen.shows(t, "No task since ran the linter.")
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

// wire is the link between a terminal UI and hq, which a test can cut and mend. Cut, it closes each connection it has
// and each one it is asked for, with no reply, as when hq's machine goes away.
type wire struct {
	cut    atomic.Bool
	server *httptest.Server
}

func (w *wire) sever() {
	w.cut.Store(true)
	w.server.CloseClientConnections()
}

func (w *wire) mend() { w.cut.Store(false) }

// relayed runs a terminal UI that reaches the started hq over a wire.
func relayed(t *testing.T, started site) (console, *wire) {
	t.Helper()
	address, err := url.Parse(started.url)
	require.NoError(t, err)
	forward := httputil.NewSingleHostReverseProxy(address)
	link := &wire{}
	link.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !link.cut.Load() {
			forward.ServeHTTP(w, r)
			return
		}
		connection, _, err := http.NewResponseController(w).Hijack()
		if err == nil {
			_ = connection.Close()
		}
	}))
	t.Cleanup(link.server.Close)
	cookie := pair(t, started)
	require.Equal(t, http.StatusSeeOther, request(context.Background(), http.MethodPost, started.url+"/pair", "Cookie", cookie, "").status)
	console := run(t, t.TempDir(), []string{"-pair", pairingCode(page(started, cookie, "/").body), link.server.URL}, phrase, phrase)
	console.screen.shows(t, "waiting on you")
	return console, link
}

func TestTerminalSaysWhenHqCannotBeReachedAndWhenItAnswersAgain(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	console, link := relayed(t, started)
	console.screen.shows(t, "Nothing is waiting on you.")

	link.sever()
	console.screen.shows(t, "hq cannot be reached, so these cards may be out of date")

	// A card asked while hq was out of reach shows once it answers again, and the status line says the cards are current.
	held := ask(started, outsideAsk)
	link.mend()
	console.screen.shows(t, "Move the media stack to lime?")
	console.screen.shows(t, "hq answers again. These cards are up to date.")
	console.press(t, enter, enter)
	assert.Equal(t, "Move it", await(t, held).body)
}

func TestTerminalStartedWhileHqCannotBeReachedShowsItsCardsOnceItAnswers(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	first, link := relayed(t, started)
	first.press(t, "q")
	require.Equal(t, 0, first.exit())
	held := ask(started, outsideAsk)

	link.sever()
	console := run(t, first.home, []string{link.server.URL}, phrase)
	console.screen.shows(t, "hq has not sent its cards yet.")
	console.screen.shows(t, "be reached")
	// It cannot know what waits, so it never says that nothing does.
	assert.NotContains(t, console.screen.String(), "Nothing is waiting on you.")

	link.mend()
	console.screen.shows(t, "Move the media stack to lime?")
	console.screen.shows(t, "1 waiting on you")
	console.press(t, enter, enter)
	assert.Equal(t, "Move it", await(t, held).body)
}

func TestTerminalKeepsAnAnswerThatCouldNotBeSent(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	held := ask(started, outsideAsk)
	console, link := relayed(t, started)
	console.screen.shows(t, "Move the media stack to lime?")
	console.press(t, enter, down, down, "Ask me next week")
	console.screen.shows(t, "Ask me next week")

	link.sever()
	console.press(t, enter)
	console.screen.shows(t, "hq could not be reached")

	// The answer is still open with what was typed, so Enter sends it once hq answers.
	link.mend()
	console.press(t, enter)
	assert.Equal(t, "Ask me next week", await(t, held).body)
	console.screen.shows(t, "Answered.")
}

func TestTerminalSaysWhenNoAgentIsGivenTheUsersCommandments(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())

	console := terminal(t, started)

	console.screen.shows(t, "hq finds no COMMANDMENTS.md")
}

func TestTerminalAddsATask(t *testing.T) {
	agents(t)
	for _, test := range []struct {
		name string
		// folder clears the repository box and types the other repository's folder, which no task has named.
		folder bool
		want   string
	}{
		{"the box starts on the name of the first repository the Tasks page offers", false, "greet"},
		{"a folder typed in the box is used as it is typed", true, "shop"},
	} {
		t.Run(test.name, func(t *testing.T) {
			repo, other := named(t, "greet"), named(t, "shop")
			started := start(t, t.TempDir(), t.TempDir(), "-repo", repo)
			console := terminal(t, started)

			// The box names the repository, as the pages do, and not its folder.
			console.press(t, "n")
			console.screen.shows(t, "> greet ")
			console.press(t, "Say hello from the terminal", enter)
			if test.folder {
				console.press(t, "\x15", other)
			}
			console.press(t, enter)

			console.screen.shows(t, "Task added.")
			assert.Regexp(t, `<b>`+test.want+`</b>[^\n]*</header>\s*<pre>Say hello from the terminal</pre>`, page(started, console.cookie, "/tasks").body)
		})
	}
}

func TestTerminalStartsARepositorysGoalsWithNoTask(t *testing.T) {
	agents(t)
	counted := filepath.Join(t.TempDir(), "read")
	bank(t, counted)
	started := start(t, t.TempDir(), t.TempDir())
	console := terminal(t, started)

	// The task is left empty, as on the Tasks page, and the repository is one on GitHub.
	console.press(t, "n", enter, "acme/bank/apps/wallet", enter)

	console.screen.shows(t, "hq works toward the repository's goals.")
	readings(t, counted, 1)
	assert.Contains(t, page(started, console.cookie, "/log").body, "hq works toward the goals in acme/bank/apps/wallet/goals.md.")
}

func TestTerminalShowsAWholeRefusalBelowTheForm(t *testing.T) {
	agents(t)
	started := start(t, t.TempDir(), t.TempDir(), "-repo", named(t, "greet"))
	console := terminal(t, started)

	console.press(t, "n")
	console.screen.shows(t, "> greet ")
	console.press(t, "Say hello from the terminal", enter, "\x15", "notes", enter)

	// The refusal is longer than the screen is wide, so it wraps, and its last words, what to give instead, show.
	console.screen.shows(t, "/home/you/project.")
	assert.NotContains(t, page(started, console.cookie, "/tasks").body, "Say hello from the terminal")
}

func TestTerminalNeedsNoCodeOnAMachineOfHqsOwnTailscaleUser(t *testing.T) {
	control := tailnet(t)
	home := t.TempDir()
	certify(t, home, "hq.tail-scale.ts.net")
	started := start(t, t.TempDir(), home, "-tailscale", "hq")
	joined(t, started)
	laptop := machine(t, control, "laptop", control.AllNodes()[0].User)
	require.Eventually(t, func() bool { return browse(laptop)(http.MethodGet, "/", "", "").status == http.StatusOK }, time.Minute, tick)
	// The terminal reaches hq from the laptop, as it would through the laptop's own Tailscale.
	proxy := httptest.NewServer(&httputil.ReverseProxy{
		Rewrite:   func(r *httputil.ProxyRequest) { r.SetURL(&url.URL{Scheme: "https", Host: "hq.tail-scale.ts.net"}) },
		Transport: tunnel(laptop),
	})
	t.Cleanup(proxy.Close)
	held := ask(started, outsideAsk)

	console := run(t, t.TempDir(), []string{proxy.URL})
	console.screen.shows(t, "Move the media stack to lime?")
	console.press(t, enter, down, enter)

	answered := await(t, held)
	require.NoError(t, answered.err)
	assert.Equal(t, "<i>Leave</i> it", answered.body)
	// It was asked for no passphrase, and keeps no cookie.
	assert.NoFileExists(t, filepath.Join(console.home, ".config", "hq-tui"))
}
