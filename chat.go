package hq

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// A chat turn reads hq through its tools before it answers, which takes longer than a turn with none.
	talkTimeout = 10 * time.Minute
	// orderOnly ends the prompt of a turn that has no message to answer.
	orderOnly  = "\nA task was added from the Tasks page. Give the order of the open tasks.\n"
	chatSchema = `{"type":"object","properties":{"reply":{"type":"string"},"tasks":{"type":"array","items":{` +
		`"type":"object","properties":{"text":{"type":"string"},"dir":{"type":"string"},` +
		`"model":{"type":"string","enum":["` + sonnet + `","` + opus + `"]},"start":{"type":"string"},` +
		`"budget":{"type":"number"},"quote":{"type":"string"}},"required":["text","dir","budget","quote"]}},` +
		`"answers":{"type":"array","items":{"type":"object","properties":{"card":{"type":"string"},` +
		`"labels":{"type":"array","items":{"type":"string"}},"quote":{"type":"string"}},` +
		`"required":["card","labels","quote"]}},` +
		`"cancels":{"type":"array","items":{"type":"object","properties":{"task":{"type":"integer"},` +
		`"quote":{"type":"string"}},"required":["task","quote"]}},` +
		`"order":{"type":"array","items":{"type":"integer"}},` +
		`"held":{"type":"array","items":{"type":"integer"}},"principle":{"type":"boolean"}},` +
		`"required":["reply","tasks","answers","cancels","order","held","principle"]}`
)

// converse answers the oldest message to the orchestrator still waiting for its reply. Each message sent starts one,
// as does each start of hq for each message still waiting, so all are answered in order.
func (s *server) converse() {
	s.turn.Lock()
	defer s.turn.Unlock()
	s.mu.Lock()
	exchanges, err := answered(s.chat)
	s.mu.Unlock()
	exchanges = slices.DeleteFunc(exchanges, func(said entry) bool { return !said.Answered.IsZero() || loaded(said) })
	if err == nil && len(exchanges) > 0 {
		s.orchestrate(s.ctx, slices.MinFunc(exchanges, func(a, b entry) int { return a.Created.Compare(b.Created) }))
	}
}

// reorder runs a turn that only orders the open tasks, as after a task added from the form.
func (s *server) reorder(ctx context.Context) {
	s.turn.Lock()
	defer s.turn.Unlock()
	s.orchestrate(ctx, entry{})
}

// orchestrate runs one orchestrator turn: given a message it answers it, acts on it and stores the reply; given none
// it only orders the open tasks. The caller holds s.turn, so each turn sees the last.
func (s *server) orchestrate(ctx context.Context, said entry) {
	seen, failed := s.agenda()
	// The turn names a task by its number,
	// its place among all tasks by when it was added, which is what the Tasks page shows.
	listed := make([]string, 0, len(seen.tasks))
	for _, task := range slices.SortedFunc(
		slices.Values(seen.tasks),
		func(a, b entry) int { return a.Created.Compare(b.Created) },
	) {
		listed = append(listed, task.ID)
	}
	var turn chatTurn
	limit := chatTimeout
	if said.ID != "" {
		limit = talkTimeout
	}
	limited, stop := context.WithTimeout(ctx, limit)
	defer stop()
	if failed == nil {
		failed = s.think(limited, said, seen, seen.prompt(listed, said.Subject), &turn)
	}
	// A turn cut by hq's stop leaves its message waiting, for the next start to run again or join on its runner.
	if failed != nil && s.ctx.Err() != nil {
		return
	}
	if failed != nil {
		// A result that could not be read in full does nothing, orders nothing, holds nothing back and keeps no principle.
		turn = chatTurn{Reply: "The orchestrator did not answer. Send your message again to ask once more.\n\n" +
			wentWrong + failed.Error()}
	}
	// With no message there is nothing of the user's to act on or to keep: the turn may only order.
	if said.Subject == "" {
		turn.Tasks, turn.Answers, turn.Cancels, turn.Principle = nil, nil, nil, false
	}
	// What the turn answered is done and stored even as hq stops, so a message is never acted on and left waiting.
	listed, notes := s.act(context.WithoutCancel(limited), said, turn, dirs(seen.tasks), listed)
	s.mu.Lock()
	defer s.mu.Unlock()
	// The tasks the turn ordered lead, in its order.
	// One it left out, or that closed meanwhile, keeps its place behind them.
	var ranked []string
	for _, number := range turn.Order {
		if number >= 1 && number <= len(listed) && slices.Contains(s.order, listed[number-1]) &&
			!slices.Contains(ranked, listed[number-1]) {
			ranked = append(ranked, listed[number-1])
		}
	}
	s.order = append(ranked, slices.DeleteFunc(s.order, func(id string) bool { return slices.Contains(ranked, id) })...)
	// The turn names every task it holds back, so the rest may run beside the tasks ahead of them.
	// A task added while the turn ran was not shown to it, so it stays held until a turn has seen it.
	if failed == nil {
		hidden := withheld(seen.tasks)
		maps.DeleteFunc(s.held, func(id string, _ bool) bool { return slices.Contains(listed, id) && !hidden[id] })
		for _, number := range turn.Held {
			if number >= 1 && number <= len(listed) && slices.Contains(s.order, listed[number-1]) {
				s.held[listed[number-1]] = true
			}
		}
	}
	// A reply that cannot be stored leaves its message waiting, and the next start of hq runs it again.
	if said.ID != "" {
		said.Answer, said.Answered, said.By = turn.Reply+notes, time.Now().UTC(), orchestrator
		if turn.Principle {
			said.Kind = principle
		}
		_ = write(s.chat, said)
	}
	s.hand()
	s.touch()
}

// chatTurn is what an orchestrator turn over the task list answers. Tasks, answers and cancels each carry the words of
// the user's message that ask for them.
type chatTurn struct {
	Reply string `json:"reply"`
	Tasks []struct {
		Text   string  `json:"text"`
		Dir    string  `json:"dir"`
		Model  string  `json:"model"`
		Start  string  `json:"start"`
		Budget float64 `json:"budget"`
		Quote  string  `json:"quote"`
	} `json:"tasks"`
	Answers []struct {
		Card   string   `json:"card"`
		Labels []string `json:"labels"`
		Quote  string   `json:"quote"`
	} `json:"answers"`
	Cancels []struct {
		Task  int    `json:"task"`
		Quote string `json:"quote"`
	} `json:"cancels"`
	Order     []int `json:"order"`
	Held      []int `json:"held"`
	Principle bool  `json:"principle"`
}

// think runs the orchestrator's turn. A turn that only orders has no tools. A message is answered by the agent the user
// talks to: one session for the conversation since the last clear, with tools that read hq, on the brain's runner.
func (s *server) think(ctx context.Context, said entry, seen agenda, prompt string, turn *chatTurn) error {
	if said.ID == "" {
		_, err := s.claude(
			ctx, "", "", filepath.Dir(s.chat), prompt, chatSchema, turn, slices.Concat(silent, []string{chatRules})...,
		)
		return err
	}
	// The session is named by the conversation's first message.
	session := said
	for _, earlier := range seen.exchanges {
		if !loaded(earlier) && earlier.Created.After(seen.cleared) && earlier.Created.Before(session.Created) {
			session = earlier
		}
	}
	// A runner on another machine reaches hq at the address HQ_URL names there. The key is good for these tools alone.
	config, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"hq": map[string]any{
		"type": "http", "url": "${HQ_URL:-" + s.address + "}/mcp",
		"headers": map[string]string{"Authorization": "Bearer " + s.reading},
	}}})
	flags := []string{
		modelFlag, orchestratorModel, "--restricted", toolsFlag, "", "--mcp-config", string(config),
		"--allowedTools", "mcp__hq", "--system-prompt", chatRules,
	}
	// A runner on another machine has no store. The turn runs where the runner was started, which keeps the sessions.
	dir := filepath.Dir(s.chat)
	if s.brain != "" {
		dir = ""
	}
	// A turn cut short may have made the session or not, so a turn that finds it made, or missing, tries the other way.
	tries := [][]string{{"--resume", session.ID}, {"--session-id", session.ID}}
	if session.ID == said.ID {
		slices.Reverse(tries)
	}
	var err error
	for _, try := range tries {
		_, err = s.claude(ctx, s.brain, said.ID, dir, prompt, chatSchema, turn, slices.Concat(flags, try)...)
		if err == nil ||
			!strings.Contains(err.Error(), sessionLost) && !strings.Contains(err.Error(), "is already in use") {
			break
		}
	}
	return err
}

// act does what a turn's answer asks when the words it quotes are the user's: it adds each task once, answers cards and
// cancels tasks. It returns listed with each task it added, or an empty id, and a line on each thing it did not do.
func (s *server) act(ctx context.Context, said entry, turn chatTurn, known, listed []string) ([]string, string) {
	notes := ""
	for at, task := range turn.Tasks {
		id, start, err := derived(said.ID, strconv.Itoa(at)), time.Time{}, spoken(said.Subject, task.Quote, 0)
		if err == nil && task.Start != "" {
			start, err = time.Parse(time.RFC3339, task.Start)
			if err != nil {
				err = fmt.Errorf("the start %q is not a time with its offset", task.Start)
			}
		}
		// Only a directory the user typed into the form may be used, so the model cannot send a worker somewhere new.
		if err == nil && !slices.Contains(known, filepath.Clean(task.Dir)) {
			err = fmt.Errorf("no task has used %s yet; add the first one there on the Tasks page", entry{Dir: task.Dir}.Where())
		}
		if err == nil {
			err = s.add(ctx, entry{
				ID: id, Subject: task.Text, Dir: task.Dir, Model: task.Model, Session: said.ID, Start: start,
				Budget: task.Budget,
			})
		}
		// The task the first run of this message added stands, in that run's words.
		if errors.Is(err, errUsed) {
			err = nil
		}
		if err != nil {
			notes += "\nNot added: " + err.Error()
			id = ""
		}
		listed = append(listed, id)
	}
	for _, given := range turn.Answers {
		err := s.respond(said.Subject, given.Card, given.Quote, given.Labels, listed)
		if err != nil {
			notes += "\nNot answered: " + err.Error()
		}
	}
	for _, ended := range turn.Cancels {
		err := spoken(said.Subject, ended.Quote, ended.Task)
		if err == nil && (ended.Task < 1 || ended.Task > len(listed) || listed[ended.Task-1] == "") {
			err = fmt.Errorf("no task has the number %d", ended.Task)
		}
		if err == nil {
			err = s.settle(listed[ended.Task-1], canceled, orchestrator)
		}
		if err != nil {
			notes += "\nNot canceled: " + err.Error()
		}
	}
	return listed, notes
}

// respond gives a card the labels a turn chose for it, when quote is the user's words in message. listed holds the id
// of each task under its number.
func (s *server) respond(message, card, quote string, labels, listed []string) error {
	form := url.Values{"id": {card}}
	for i, label := range labels {
		form.Set(field(i), label)
	}
	// A card's task is named by its number. A card of no task, or of one added since the turn began, has none.
	number := 0
	s.mu.Lock()
	at := slices.IndexFunc(s.open, func(h *held) bool { return h.ID == card })
	if at >= 0 && s.open[at].Session != "" {
		number = slices.Index(listed, s.open[at].Session) + 1
	}
	s.mu.Unlock()
	err := spoken(message, quote, number)
	if err != nil {
		return err
	}
	return s.decide(form, orchestrator, quote)
}

// spoken checks that quote is the user's own words in message. A message too short to quote a part of is quoted whole.
// A quote that names tasks by number must name number, the task it acts on, when that is not 0.
func spoken(message, quote string, number int) error {
	if flat(quote) != flat(message) && !quoted(message, quote) {
		return fmt.Errorf("%q is not in your message", quote)
	}
	numbers := numbered.FindAllStringSubmatch(quote, -1)
	if number > 0 && len(numbers) > 0 &&
		!slices.ContainsFunc(numbers, func(match []string) bool { return match[1] == strconv.Itoa(number) }) {
		return fmt.Errorf("%q does not name #%d", quote, number)
	}
	return nil
}

// agenda is what one orchestrator turn is shown, read under one lock: the tasks, the user's words,
// and where each open task stands.
type agenda struct {
	tasks     []entry
	document  string
	exchanges []entry
	cleared   time.Time
	// waiting marks each task with a card on the Queue. ahead names the task each held one waits for.
	waiting map[string]bool
	order   []string
	ahead   map[string]string
}

// agenda reads what the next orchestrator turn is shown.
func (s *server) agenda() (agenda, error) {
	s.mu.Lock()
	tasks, err := answered(s.tasks)
	document, exchanges, failed := s.said()
	cleared, unread := s.cleared()
	waiting := map[string]bool{}
	for _, card := range s.open {
		waiting[card.Session] = true
	}
	order := slices.Clone(s.order)
	ahead := map[string]string{}
	for _, id := range order {
		ahead[id] = s.ahead(id)
	}
	s.mu.Unlock()
	return agenda{tasks, document, exchanges, cleared, waiting, order, ahead}, errors.Join(err, failed, unread)
}

// prompt writes what the turn reads.
// listed holds the id of each task under its number, and message is the user's, if any.
func (seen agenda) prompt(listed []string, message string) string {
	// The prompt holds the user's words and the orchestrator's own. A worker's report is left out: it could ask for tasks.
	// A message still waiting for its reply, this one included, is not part of the conversation yet.
	exchanges := slices.DeleteFunc(seen.exchanges, func(said entry) bool { return said.Answered.IsZero() })
	slices.SortFunc(exchanges, func(a, b entry) int { return a.Created.Compare(b.Created) })
	var prompt strings.Builder
	prompt.WriteString("Principles the user has stated:\n" + principles(seen.document, exchanges) +
		"\nDirectories you may add tasks in:\n")
	// A cleared exchange stays a principle, but is no longer part of the conversation.
	exchanges = slices.DeleteFunc(exchanges, func(said entry) bool {
		return loaded(said) || !said.Created.After(seen.cleared)
	})
	prompt.WriteString(about(dirs(seen.tasks)))
	now := time.Now()
	prompt.WriteString("\nThe time now is " + now.Format(time.RFC3339) +
		".\nOpen tasks, the next to get a free worker first:\n")
	for _, id := range seen.order {
		at := slices.IndexFunc(seen.tasks, func(task entry) bool { return task.ID == id })
		// A task whose file has been removed by hand is not listed.
		if at < 0 {
			continue
		}
		task, state := seen.tasks[at], stillOpen
		if task.unapproved() {
			continue
		}
		if seen.waiting[id] {
			state = "open, waiting on the user"
		}
		if task.Unblocks != "" && task.Cause != "" {
			state += ", to fix hq's process for #" + strconv.Itoa(slices.Index(listed, task.Unblocks)+1)
		} else if task.Unblocks != "" {
			state += ", to unblock #" + strconv.Itoa(slices.Index(listed, task.Unblocks)+1)
		}
		if seen.ahead[id] != "" {
			state += ", held until #" + strconv.Itoa(slices.Index(listed, seen.ahead[id])+1) + " closes"
		}
		if task.Start.After(now) {
			state += ", starts at " + task.Start.Format(time.RFC3339)
		}
		_, _ = fmt.Fprintf(&prompt, "#%d %s, in %s: %s\n", slices.Index(listed, id)+1, state, task.Dir, flat(task.Subject))
	}
	_, _ = fmt.Fprintf(&prompt, "A task you add takes the number %d, and each one after it the next.\n", len(listed)+1)
	prompt.WriteString("\nClosed tasks:\n")
	for _, task := range seen.tasks {
		used := ""
		if task.Total > 0 {
			used = fmt.Sprintf(", used %.1f points", task.Total)
		}
		if !task.Answered.IsZero() && !task.unapproved() {
			prompt.WriteString("- closed (" + task.Answer + "), in " + task.Dir + used + ": " + flat(task.Subject) + "\n")
		}
	}
	prompt.WriteString("\nConversation so far:\n")
	for _, earlier := range exchanges[max(0, len(exchanges)-shown):] {
		prompt.WriteString("User: " + earlier.Subject + "\nYou: " + earlier.Answer + "\n")
	}
	if message == "" {
		prompt.WriteString(orderOnly)
	} else {
		prompt.WriteString("\nMessage from the user:\n" + message + "\n")
	}
	return prompt.String()
}

// quoted reports whether quote is found in words, which are the user's own, and is long enough to be evidence.
func quoted(words, quote string) bool {
	return len(flat(quote)) >= quoteLength && strings.Contains(flat(words), flat(quote))
}
