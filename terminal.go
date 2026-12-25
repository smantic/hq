package hq

import (
	"bufio"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
	"uuid"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/term"
	"golang.org/x/crypto/argon2"
)

const (
	terminalUsage = "usage: hq-tui [-pair <code>] <address of hq, such as https://machine.tailnet.ts.net>"
	// cookiesFile, in the user's config folder, holds one line per hq the terminal UI is paired with:
	// its address, then the device cookie.
	cookiesFile = "hq-tui"
	// A call that is not the event stream gets this long, which a round trip across the tailnet never needs.
	callTimeout = 30 * time.Second
	// Without a terminal to measure, the screen is taken to be this size.
	defaultWidth  = 100
	defaultHeight = 30
	// listWidth is the most columns the list of cards takes; the detail pane has the rest.
	listWidth = 44
	// passphraseTries is how many times a wrong passphrase may be typed before hq-tui stops.
	passphraseTries = 3
	// The key a passphrase makes takes about half a second and this much memory, in KiB, to make,
	// for the user and for a guesser alike.
	argonTime    = 3
	argonMemory  = 64 << 10
	argonThreads = 4
	saltLength   = 16
	// typedAnswer is the last row of a card's answers: what the user types in the box under it.
	typedAnswer = "Something else"
)

// pending is one card on the queue as GET / gives it to the terminal UI.
type pending struct {
	ID        string     `json:"id"`
	Kind      string     `json:"kind"`
	Where     string     `json:"where"`
	Number    int        `json:"number"`
	Task      string     `json:"task"`
	Subject   string     `json:"subject"`
	Created   time.Time  `json:"created"`
	Link      string     `json:"link"`
	Notes     []string   `json:"notes"`
	Questions []string   `json:"questions"`
	Options   [][]string `json:"options"`
	Does      [][]string `json:"does"`
	// Recommended is the answer each question's card marks, empty for none.
	Recommended []string `json:"recommended"`
	Artifacts   int      `json:"artifacts"`
}

// name is the card's task, by number, and its repository, as the Queue page heads it.
func (p pending) name() string {
	if p.Number > 0 {
		return fmt.Sprintf("#%d · %s", p.Number, p.Where)
	}
	return p.Where
}

// remote is the running hq the terminal UI talks to, as one paired device.
type remote struct {
	address string
	cookie  string
	client  *http.Client
}

// call makes one request as the paired device and returns the reply's body. A redirect is how hq says a form was taken.
func (r remote) call(ctx context.Context, method, path string, form url.Values) (string, error) {
	limited, stop := context.WithTimeout(ctx, callTimeout)
	defer stop()
	request, err := http.NewRequestWithContext(limited, method, r.address+path, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("build the request: %w", err)
	}
	request.Header.Set("Cookie", cookieName+"="+r.cookie)
	request.Header.Set("Accept", jsonType)
	if form != nil {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	response, err := r.client.Do(request)
	if err != nil {
		return "", fmt.Errorf("hq could not be reached: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return "", fmt.Errorf("read hq's reply: %w", err)
	}
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusSeeOther {
		return "", fmt.Errorf("hq says: %s", strings.TrimSpace(string(body)))
	}
	return string(body), nil
}

// Terminal runs the terminal UI for the hq at the address it is given until the user quits or ctx ends,
// and returns the exit code.
func Terminal(ctx context.Context, args []string, opts Options) int {
	flags := flag.NewFlagSet("hq-tui", flag.ContinueOnError)
	flags.SetOutput(opts.Stderr)
	flags.Usage = func() { _, _ = fmt.Fprintln(opts.Stderr, terminalUsage) }
	code := flags.String("pair", "", "pair with hq first, with a code from the Queue page's Pair another device")
	if flags.Parse(args) != nil || flags.NArg() != 1 {
		flags.Usage()
		return 2
	}
	link := remote{
		address: strings.TrimRight(flags.Arg(0), "/"),
		client:  &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
	// Over the tailnet hq lets in every machine of its own Tailscale user with no cookie, so there no passphrase is asked.
	_, reached := link.call(ctx, http.MethodGet, "/", nil)
	if *code != "" || reached != nil {
		cookie, err := paired(ctx, link, *code, reached, opts)
		if err != nil {
			_, _ = fmt.Fprintln(opts.Stderr, err)
			return 1
		}
		link.cookie = cookie
	}
	program := tea.NewProgram(&console{remote: link, ctx: ctx, width: defaultWidth, height: defaultHeight},
		tea.WithContext(ctx), tea.WithInput(opts.Stdin), tea.WithOutput(opts.Stdout), tea.WithAltScreen())
	watching, stop := context.WithCancel(ctx)
	defer stop()
	go link.watch(watching, program)
	_, err := program.Run()
	if err != nil && !errors.Is(err, tea.ErrProgramKilled) {
		_, _ = fmt.Fprintln(opts.Stderr, err)
		return 1
	}
	return 0
}

// paired returns the cookie this terminal holds for hq, pairing first with a code; reached is how a call without ended.
// A worker may read the user's files, so the file holds the cookie only locked by the user's passphrase.
func paired(ctx context.Context, link remote, code string, reached error, opts Options) (string, error) {
	config, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find the config folder: %w", err)
	}
	path := filepath.Join(config, cookiesFile)
	stored, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("read the device cookie: %w", err)
	}
	again := fmt.Sprintf(
		"On a paired device tap Pair another device at the bottom of the Queue page, then run: hq-tui -pair <code> %s",
		link.address,
	)
	// An hq that did not answer at all has spent no code, and may let this terminal in with none, as over its tailnet.
	var unanswered *url.Error
	lost := errors.As(reached, &unanswered)
	if lost && code != "" {
		return "", fmt.Errorf("hq could not be reached at %s, so this terminal is not paired yet. The pairing code is "+
			"still good: run the same command again once hq answers.\nWhat went wrong: %w", link.address, unanswered)
	}
	var kept []string
	for line := range strings.Lines(string(stored)) {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] != link.address {
			kept = append(kept, strings.TrimSpace(line))
			continue
		}
		if code != "" {
			continue
		}
		return reopen(opts, link.address, fields, again)
	}
	if code == "" && lost {
		return "", fmt.Errorf("hq could not be reached at %s. Run the same command again once it answers. Unless this "+
			"terminal is on hq's tailnet, pair it too. %s\nWhat went wrong: %w", link.address, again, unanswered)
	}
	if code == "" {
		return "", fmt.Errorf("this terminal is not paired with %s. %s", link.address, again)
	}
	// The passphrase comes first, so a mistake in it leaves the pairing code unspent.
	phrase, err := passphrase(opts, "Choose a passphrase to lock this terminal's device cookie: ")
	if err != nil {
		return "", err
	}
	confirmed, err := passphrase(opts, "Type it again: ")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(phrase) == "" || phrase != confirmed {
		return "", errors.New("the passphrase was empty, or the two did not match. " +
			"The pairing code is still good: run the same command again")
	}
	cookie, err := link.pair(ctx, code)
	if err != nil {
		return "", err
	}
	salt := make([]byte, saltLength)
	_, _ = rand.Read(salt)
	box, err := lock(phrase, salt)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, box.NonceSize())
	_, _ = rand.Read(nonce)
	line := link.address + " " + base64.StdEncoding.EncodeToString(salt) + " " +
		base64.StdEncoding.EncodeToString(box.Seal(nonce, nonce, []byte(cookie), []byte(link.address)))
	err = os.MkdirAll(config, 0o700)
	if err != nil {
		return "", fmt.Errorf("create the config folder: %w", err)
	}
	err = replace(path, []byte(strings.Join(append(kept, line), "\n")+"\n"))
	if err != nil {
		return "", fmt.Errorf("keep the device cookie: %w", err)
	}
	return cookie, nil
}

// reopen is the cookie one line of the cookie file holds, opened with the passphrase the user types.
// A wrong passphrase may be typed again, a few times.
func reopen(opts Options, address string, fields []string, again string) (string, error) {
	var salt, sealed []byte
	var err error
	if len(fields) == 3 {
		salt, err = base64.StdEncoding.DecodeString(fields[1])
		if err == nil {
			sealed, err = base64.StdEncoding.DecodeString(fields[2])
		}
	}
	if len(fields) != 3 || err != nil {
		return "", fmt.Errorf("the device cookie for %s cannot be read. %s", address, again)
	}
	for range passphraseTries {
		phrase, err := passphrase(opts, "Passphrase for "+address+": ")
		if err != nil {
			return "", err
		}
		cookie, err := unlock(phrase, address, salt, sealed)
		if err == nil {
			return cookie, nil
		}
		_, _ = fmt.Fprintln(opts.Stderr, "That passphrase does not open the device cookie.")
	}
	return "", fmt.Errorf("no passphrase opened the device cookie. If you have forgotten it: %s", again)
}

// pair trades a pairing code for the device cookie hq sets.
func (r remote) pair(ctx context.Context, code string) (string, error) {
	limited, stop := context.WithTimeout(ctx, callTimeout)
	defer stop()
	request, err := http.NewRequestWithContext(limited, http.MethodGet, r.address+"/pair?code="+url.QueryEscape(code), nil)
	if err != nil {
		return "", fmt.Errorf("build the pairing request: %w", err)
	}
	response, err := r.client.Do(request)
	if err != nil {
		return "", fmt.Errorf("reach hq: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(response.Body)
	cookie := ""
	for _, set := range response.Cookies() {
		if set.Name == cookieName {
			cookie = set.Value
		}
	}
	if response.StatusCode != http.StatusSeeOther || cookie == "" {
		return "", fmt.Errorf("pairing failed: %s", strings.TrimSpace(string(body)))
	}
	return cookie, nil
}

// lock is the cipher a passphrase and salt make. The key is slow to make, so a passphrase is slow to guess.
func lock(phrase string, salt []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(argon2.IDKey([]byte(phrase), salt, argonTime, argonMemory, argonThreads, 32))
	if err != nil {
		return nil, fmt.Errorf("make the cipher: %w", err)
	}
	box, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("make the cipher: %w", err)
	}
	return box, nil
}

// unlock opens a cookie sealed under the passphrase. A wrong passphrase fails the seal's check.
// The address is checked with the seal, so a line moved to another hq's address does not open.
func unlock(phrase, address string, salt, sealed []byte) (string, error) {
	box, err := lock(phrase, salt)
	if err != nil {
		return "", err
	}
	if len(sealed) < box.NonceSize() {
		return "", errors.New("the device cookie is cut short")
	}
	opened, err := box.Open(nil, sealed[:box.NonceSize()], sealed[box.NonceSize():], []byte(address))
	if err != nil {
		return "", fmt.Errorf("open the device cookie: %w", err)
	}
	return string(opened), nil
}

// passphrase asks for one line on the terminal without showing it.
// Input that is not a terminal is read a byte at a time, leaving the rest for the UI.
func passphrase(opts Options, prompt string) (string, error) {
	_, _ = fmt.Fprint(opts.Stderr, prompt)
	defer func() { _, _ = fmt.Fprintln(opts.Stderr) }()
	if file, ok := opts.Stdin.(*os.File); ok && term.IsTerminal(file.Fd()) {
		typed, err := term.ReadPassword(file.Fd())
		if err != nil {
			return "", fmt.Errorf("read the passphrase: %w", err)
		}
		return string(typed), nil
	}
	var line []byte
	for one := make([]byte, 1); ; {
		read, err := opts.Stdin.Read(one)
		if read == 1 && one[0] == '\n' {
			return strings.TrimSuffix(string(line), "\r"), nil
		}
		line = append(line, one[:read]...)
		if err != nil {
			return "", fmt.Errorf("read the passphrase: %w", err)
		}
	}
}

// watch has the cards fetched again each time hq's event stream says they may have changed,
// and opens the stream again when it is lost.
func (r remote) watch(ctx context.Context, program *tea.Program) {
	for ctx.Err() == nil {
		err := r.stream(ctx, program)
		program.Send(fetched{err: fmt.Errorf("hq cannot be reached, so these cards may be out of date: %w", err)})
		select {
		case <-ctx.Done():
		case <-time.After(reconnect):
		}
	}
}

// stream reads hq's event stream until it ends, sending fresh cards for each line.
func (r remote) stream(ctx context.Context, program *tea.Program) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, r.address+"/events", nil)
	if err != nil {
		return fmt.Errorf("build the request: %w", err)
	}
	request.Header.Set("Cookie", cookieName+"="+r.cookie)
	response, err := r.client.Do(request)
	if err != nil {
		return fmt.Errorf("reach hq: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		return fmt.Errorf("hq says: %s", strings.TrimSpace(string(body)))
	}
	lines := bufio.NewScanner(response.Body)
	for lines.Scan() {
		if strings.HasPrefix(lines.Text(), "data:") {
			program.Send(r.fetch(ctx)())
		}
	}
	err = lines.Err()
	if err != nil {
		return fmt.Errorf("read hq's updates: %w", err)
	}
	return errors.New("hq closed the updates")
}

// fetch reads the queue's cards.
func (r remote) fetch(ctx context.Context) tea.Cmd {
	return func() tea.Msg {
		body, err := r.call(ctx, http.MethodGet, "/", nil)
		if err != nil {
			return fetched{err: err}
		}
		var queue struct {
			Cards        []pending `json:"cards"`
			SignIn       string    `json:"signIn"`
			Commandments string    `json:"commandments"`
		}
		err = json.Unmarshal([]byte(body), &queue)
		if err != nil {
			return fetched{err: fmt.Errorf("read the queue: %w", err)}
		}
		// Text from hq is drawn with the marks that would redraw the screen shown instead. An answer is drawn so where it
		// is drawn, as it goes back as the card gave it.
		for at := range queue.Cards {
			card := &queue.Cards[at]
			for _, text := range []*string{&card.Where, &card.Task, &card.Subject, &card.Link} {
				*text = visible(*text)
			}
			for _, texts := range append([][]string{card.Questions, card.Notes}, card.Does...) {
				for each := range texts {
					texts[each] = visible(texts[each])
				}
			}
		}
		return fetched{cards: queue.Cards, signIn: visible(queue.SignIn), commandments: visible(queue.Commandments)}
	}
}

// fetched is the queue as hq last gave it, or why it could not be read.
type fetched struct {
	cards        []pending
	signIn       string
	commandments string
	err          error
}

// sent is the outcome of a form the terminal UI posted, and what the status line then says.
type sent struct {
	note string
	err  error
	// from is the form's mode. It stays open, with what was typed, when the form cannot be sent or hq refuses it.
	from mode
}

// offered is the list of repositories the Tasks page offers: their names, in its order, and the folder of each name.
type offered struct {
	names   []string
	folders map[string]string
}

// second redraws the screen, so how long each card has waited stays true.
type second struct{}

func tick() tea.Cmd { return tea.Tick(time.Second, func(time.Time) tea.Msg { return second{} }) }

type mode int

const (
	browsing mode = iota
	answering
	adding
)

// console is the terminal UI's screen: the queue's cards on the left, the chosen one beside them,
// and a form when one is open.
type console struct {
	remote
	ctx           context.Context
	width, height int
	cards         []pending
	signIn        string
	commandments  string
	chosen        int
	scroll        int
	status        string
	// stale marks a status that says the cards may be out of date, which the next cards from hq put right. Heard is
	// whether hq has sent its cards yet.
	stale, heard bool
	mode         mode
	// For an answer: the question being answered, the row the cursor is on,
	// and the answers given so far as the page's form fields.
	question int
	row      int
	answers  url.Values
	typed    textinput.Model
	// For a new task: its text, its repository, the form's id, which of the two has the cursor, and the repositories
	// offered, whose names the box takes.
	text, repository textinput.Model
	form             string
	onRepository     bool
	known            offered
}

func (c *console) Init() tea.Cmd { return tea.Batch(c.fetch(c.ctx), tick()) }

func (c *console) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch message := message.(type) {
	case tea.WindowSizeMsg:
		c.width, c.height = message.Width, message.Height
	case second:
		return c, tick()
	case fetched:
		c.refresh(message)
	case offered:
		c.known = message
		c.repository.SetSuggestions(message.names)
		if c.repository.Value() == "" && len(message.names) > 0 {
			c.repository.SetValue(message.names[0])
		}
	case sent:
		if message.err != nil {
			c.status = sentence(message.err)
			return c, nil
		}
		// hq took the form, and the cards are fetched again at once.
		c.status, c.stale = message.note, false
		if c.mode == message.from {
			c.mode = browsing
		}
		return c, c.fetch(c.ctx)
	case tea.KeyMsg:
		if message.Type == tea.KeyCtrlC {
			return c, tea.Quit
		}
		switch c.mode {
		case answering:
			return c, c.answer(message)
		case adding:
			return c, c.add(message)
		case browsing:
			return c, c.browse(message)
		}
	}
	return c, nil
}

// refresh shows the cards hq sent, or says they may be out of date when it could not send them.
func (c *console) refresh(message fetched) {
	if message.err != nil {
		c.status, c.stale = sentence(message.err), true
		return
	}
	if c.stale {
		c.status, c.stale = "hq answers again. These cards are up to date.", false
	}
	c.heard = true
	// The cursor stays on the card it was on, wherever the card has moved to.
	chosen := ""
	if c.chosen < len(c.cards) {
		chosen = c.cards[c.chosen].ID
	}
	c.cards, c.signIn, c.commandments = message.cards, message.signIn, message.commandments
	c.chosen = min(c.chosen, max(len(c.cards)-1, 0))
	for at, card := range c.cards {
		if card.ID == chosen {
			c.chosen = at
		}
	}
	if c.mode == answering && (len(c.cards) == 0 || c.cards[c.chosen].ID != chosen) {
		c.mode, c.status = browsing, "That card was settled elsewhere."
	}
	if chosen != "" && (len(c.cards) == 0 || c.cards[c.chosen].ID != chosen) {
		c.scroll = 0
	}
}

// browse moves through the cards, and opens a form.
func (c *console) browse(key tea.KeyMsg) tea.Cmd {
	switch key.String() {
	case "q":
		return tea.Quit
	case "up", "k":
		c.chosen, c.scroll = max(c.chosen-1, 0), 0
	case "down", "j":
		c.chosen, c.scroll = min(c.chosen+1, max(len(c.cards)-1, 0)), 0
	case "pgdown", " ":
		c.scroll += c.height / 2
	case "pgup":
		c.scroll = max(c.scroll-c.height/2, 0)
	case "r":
		return c.fetch(c.ctx)
	case "enter":
		if len(c.cards) > 0 {
			c.mode, c.question, c.row, c.answers, c.status = answering, 0, 0, url.Values{"id": {c.cards[c.chosen].ID}}, ""
			c.typed = textinput.New()
			c.typed.Placeholder = "Type another answer"
		}
	case "n":
		c.mode, c.onRepository, c.status, c.form = adding, false, "", uuid.New().String()
		c.text, c.repository = textinput.New(), textinput.New()
		c.text.Placeholder, c.repository.Placeholder = "In your words. Leave it empty to work on the repository's goals.",
			"Repository name, folder, or owner/name on GitHub"
		c.text.CharLimit, c.repository.CharLimit = 0, 0
		c.repository.ShowSuggestions = true
		c.text.Focus()
		return func() tea.Msg {
			body, err := c.call(c.ctx, http.MethodGet, "/tasks", nil)
			var tasks struct {
				Repositories []project `json:"repositories"`
			}
			listed := offered{folders: map[string]string{}}
			if err != nil || json.Unmarshal([]byte(body), &tasks) != nil {
				return listed
			}
			for _, known := range tasks.Repositories {
				listed.names = append(listed.names, known.Name)
				listed.folders[known.Name] = known.Dir
			}
			return listed
		}
	}
	return nil
}

// choices is what the cursor can pick for the question being answered: Allow and Deny for a permission,
// else the options and a typed answer, then an answer that closes the task apart from them.
func (c *console) choices() []string {
	card := c.cards[c.chosen]
	if card.Kind == permission {
		return []string{allow, deny}
	}
	listed, ending := []string{}, []string{}
	for _, label := range c.options() {
		if apart(card.Kind, label) {
			ending = append(ending, label)
		} else {
			listed = append(listed, label)
		}
	}
	return slices.Concat(listed, []string{typedAnswer}, ending)
}

// options are the answers hq offers to the question being answered, in its order.
func (c *console) options() []string {
	card := c.cards[c.chosen]
	if c.question < len(card.Options) {
		return card.Options[c.question]
	}
	return nil
}

// closingAsked is the status an answer that closes the task asks with. Only a second enter while it shows sends it.
const closingAsked = "Press enter again to close this task. Any other key keeps it."

// answer moves through a card's answers, and sends them once the last question has one.
func (c *console) answer(key tea.KeyMsg) tea.Cmd {
	choices := c.choices()
	typing := choices[c.row] == typedAnswer
	sure := c.status == closingAsked
	if sure {
		c.status = ""
	}
	// Every other key types into the answer box, when it is open.
	//exhaustive:ignore
	switch key.Type {
	case tea.KeyEsc:
		c.mode = browsing
		return nil
	case tea.KeyUp:
		c.row = max(c.row-1, 0)
	case tea.KeyDown:
		c.row = min(c.row+1, len(choices)-1)
	case tea.KeyEnter:
		card := c.cards[c.chosen]
		switch {
		case card.Kind == permission:
			c.answers.Set("answer", strings.ToLower(choices[c.row]))
		case apart(card.Kind, choices[c.row]) && !sure:
			c.status = closingAsked
			return nil
		case typing && strings.TrimSpace(c.typed.Value()) == "":
			c.status = "Type an answer first, or pick one above it."
			return nil
		case typing:
			c.answers.Set(field(c.question)+"other", c.typed.Value())
		default:
			c.answers.Set(field(c.question), choices[c.row])
		}
		if c.question+1 < len(card.Questions) {
			c.question, c.row, c.status = c.question+1, 0, ""
			c.typed.Reset()
			c.typed.Blur()
			return nil
		}
		c.status = "Sending…"
		form := c.answers
		return func() tea.Msg {
			_, err := c.call(c.ctx, http.MethodPost, "/answer", form)
			return sent{note: "Answered.", err: err, from: answering}
		}
	default:
		if typing {
			var command tea.Cmd
			c.typed, command = c.typed.Update(key)
			return command
		}
	}
	if choices[c.row] == typedAnswer {
		return c.typed.Focus()
	}
	c.typed.Blur()
	return nil
}

// add fills in the new-task form, and sends it from its repository box.
func (c *console) add(key tea.KeyMsg) tea.Cmd {
	// Every other key types into the box that has focus.
	//exhaustive:ignore
	switch key.Type {
	case tea.KeyEsc:
		c.mode = browsing
		return nil
	case tea.KeyEnter:
		if !c.onRepository {
			c.onRepository = true
			c.text.Blur()
			return c.repository.Focus()
		}
		if strings.TrimSpace(c.repository.Value()) == "" {
			c.status = "A task needs its repository."
			return nil
		}
		c.status = "Adding the task…"
		// A name the list offers stands for its folder. With no task, hq works on the repository's goals, as from the
		// Tasks page.
		dir := strings.TrimSpace(c.repository.Value())
		if folder, found := c.known.folders[dir]; found {
			dir = folder
		}
		form := url.Values{"id": {c.form}, "text": {c.text.Value()}, "dir": {dir}}
		note := "Task added."
		if strings.TrimSpace(c.text.Value()) == "" {
			note = "hq works toward the repository's goals."
		}
		return func() tea.Msg {
			_, err := c.call(c.ctx, http.MethodPost, "/tasks", form)
			return sent{note: note, err: err, from: adding}
		}
	case tea.KeyShiftTab, tea.KeyUp:
		if c.onRepository {
			c.onRepository = false
			c.repository.Blur()
			return c.text.Focus()
		}
	}
	var command tea.Cmd
	if c.onRepository {
		c.repository, command = c.repository.Update(key)
	} else {
		c.text, command = c.text.Update(key)
	}
	return command
}

var (
	pane     = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).Padding(0, 1)
	selected = lipgloss.NewStyle().Reverse(true)
	faint    = lipgloss.NewStyle().Faint(true)
	bold     = lipgloss.NewStyle().Bold(true)
	red      = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
)

func (c *console) View() string {
	// The status wraps, so a refusal keeps what to do on a narrow screen. Two rows go to the panes' borders, the rest of
	// the status and the help line below them.
	status := lipgloss.NewStyle().Width(c.width).Render(visible(c.status))
	inner := max(c.height-3-lipgloss.Height(status), 3)
	// Each pane's width counts its padding, and its border takes a column on each side.
	left := min(listWidth, c.width/3)
	right := max(c.width-left-4, 20)
	var list []string
	for at, card := range c.cards {
		line := truncate(card.name()+" · "+elapsed(time.Since(card.Created)), left-2)
		if at == c.chosen {
			line = selected.Render(line)
		}
		list = append(list, line)
	}
	heading, empty := fmt.Sprintf("%d waiting on you", len(c.cards)), "Nothing is waiting on you."
	// Until hq first sends its cards, the screen does not know what waits.
	if !c.heard {
		heading, empty = "Waiting for hq", "hq has not sent its cards yet."
	}
	if len(c.cards) == 0 {
		list = append(list, faint.Render(empty))
	}
	list = append([]string{bold.Render(heading), ""}, list...)
	if c.signIn != "" {
		list = append(list, "", "The Claude sign-in ends "+c.signIn+".", "Sign in again on hq's machine.")
	}
	if c.commandments != "" {
		list = append(list, "", c.commandments)
	}
	var detail string
	switch {
	case c.mode == adding:
		detail = c.adding()
	case len(c.cards) == 0:
		detail = faint.Render("Press n to add a task.")
	default:
		detail = c.detail(right - 2)
	}
	lines := strings.Split(lipgloss.NewStyle().Width(right-2).Render(detail), "\n")
	scroll := min(c.scroll, max(len(lines)-inner, 0))
	lines = lines[scroll:min(scroll+inner, len(lines))]
	screen := lipgloss.JoinHorizontal(lipgloss.Top,
		pane.Width(left).Height(inner).Render(strings.Join(list[:min(len(list), inner)], "\n")),
		pane.Width(right).Height(inner).Render(strings.Join(lines, "\n")))
	var help string
	switch c.mode {
	case browsing:
		help = "↑↓ choose · enter answer · n new task · pgup/pgdn scroll · r reload · q quit"
	case answering:
		help = "↑↓ choose · enter send · esc back"
	case adding:
		help = "enter next/add · ↑ back to the text · tab complete the repository · esc cancel"
	}
	return screen + "\n" + status + "\n" + faint.Render(truncate(help, c.width))
}

// detail is the chosen card in full, then its answers.
func (c *console) detail(width int) string {
	card := c.cards[c.chosen]
	var text strings.Builder
	text.WriteString(bold.Render(card.name()) + faint.Render(" · waiting "+elapsed(time.Since(card.Created))) + "\n\n")
	// An approval's text is its task already.
	if card.Task != "" && card.Kind != approval {
		text.WriteString(faint.Render("Task: "+card.Task) + "\n\n")
	}
	// A card leads with its first line in bold, as on the Queue page, and what that page folds under Details is faint.
	shown := entry{Kind: card.Kind, Subject: card.Subject}
	switch {
	case card.Kind == permission:
		text.WriteString(card.Subject + "\n")
	case shown.Rest() == "":
		text.WriteString(bold.Render(shown.Lead()) + "\n")
	case shown.Folded():
		text.WriteString(bold.Render(shown.Lead()) + "\n\n" + faint.Render(shown.Rest()) + "\n")
	default:
		text.WriteString(bold.Render(shown.Lead()) + "\n\n" + shown.Rest() + "\n")
	}
	for _, note := range card.Notes {
		text.WriteString("\n" + faint.Render(note) + "\n")
	}
	if card.Link != "" {
		text.WriteString("\nReview on GitHub: " + card.Link + "\n")
	}
	if card.Artifacts > 0 {
		text.WriteString(faint.Render(fmt.Sprintf(
			"\n%d pictures or videos come with this card. Open the Queue page to see them.",
			card.Artifacts,
		)) + "\n")
	}
	if c.question < len(card.Questions) {
		text.WriteString("\n" + bold.Render(card.Questions[c.question]) + "\n")
	}
	if c.mode != answering {
		text.WriteString("\n" + faint.Render("Press enter to answer."))
		return text.String()
	}
	text.WriteString("\n")
	for at, choice := range c.choices() {
		shown := visible(choice)
		if c.question < len(card.Recommended) && choice == card.Recommended[c.question] {
			shown += " · Recommended"
		}
		row := "  " + shown
		if at == c.row {
			row = selected.Render("> " + shown)
		}
		// An answer that closes the task sits apart, in red, as on the Queue page.
		if apart(card.Kind, choice) {
			row = "\n" + red.Render(row)
		}
		// What an answer does follows it, as under its button on the Queue page.
		if offered := slices.Index(c.options(), choice); offered >= 0 && c.question < len(card.Does) &&
			offered < len(card.Does[c.question]) && card.Does[c.question][offered] != "" {
			row += faint.Render(" · " + card.Does[c.question][offered])
		}
		text.WriteString(row + "\n")
		if choice == typedAnswer {
			c.typed.Width = max(width-4, 10)
			text.WriteString("  " + c.typed.View() + "\n")
		}
	}
	return text.String()
}

// adding is the new-task form.
func (c *console) adding() string {
	var text strings.Builder
	text.WriteString(bold.Render("New task") + "\n\n")
	text.WriteString("What you want\n" + c.text.View() + "\n\n")
	text.WriteString("Repository\n" + c.repository.View() + "\n")
	if known := c.repository.AvailableSuggestions(); len(known) > 0 {
		text.WriteString("\n" + faint.Render("Known repositories:") + "\n")
		for _, name := range known {
			text.WriteString(faint.Render("  "+visible(name)) + "\n")
		}
	}
	return text.String()
}

// truncate cuts a line to width columns.
func truncate(line string, width int) string {
	if runes := []rune(line); len(runes) > width && width > 1 {
		return string(runes[:width-1]) + "…"
	}
	return line
}

// sentence shows an error as the pages show a reason: a capital first, unless it opens with hq's own name, and a full
// stop last.
func sentence(err error) string {
	text := err.Error()
	if first, size := utf8.DecodeRuneInString(text); !strings.HasPrefix(text, "hq ") {
		text = string(unicode.ToUpper(first)) + text[size:]
	}
	if !strings.HasSuffix(text, ".") && !strings.HasSuffix(text, "?") && !strings.HasSuffix(text, "!") {
		text += "."
	}
	return text
}
