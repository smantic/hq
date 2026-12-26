package hq_test

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
	// The weekly limit moved from 20% to 22% while the worker ran, which cost a dollar.
	begin(t, turns, id).print <- limits(0.2, week) + "\n" + limits(0.22, week) + "\n" + costing(doneResult, "1")
	waitForCard(t, started, cookie, "go test passes")
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)

	sent := say(started, cookie, uuid.New().String(), "Also greet in French")

	orchestrator := next(t, turns)
	assert.Contains(t, orchestrator.stdin, "\nClosed tasks:\n- closed (cancel), in "+repo+", used 2.0 points: "+greeting+"\n")
	orchestrator.print <- typed(`{"reply":"Added a task to greet in French.","tasks":[{"text":"Greet in French","dir":"` + repo + `","budget":3,"quote":"greet in French"}]}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>used 0 of 3 points</span>")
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
			assert.NotContains(t, page(started, cookie, "/tasks").body, " points</span>")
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
			name:    "PointsForATaskThatUsedItsBudget",
			message: "Give the greeting task 2 more points",
			kinds:   []string{clarifyAsk},
			ask: func(t *testing.T, turns, reads <-chan turn) (site, string, string, string) {
				started := start(t, t.TempDir(), t.TempDir())
				cookie := pair(t, started)
				id := assign(t, started, cookie, greetingTask, repository(t))
				next(t, reads).print <- typed(`{"questions":[],"budget":2}`)
				// The first run uses 2 points, at a dollar: the whole budget.
				week := time.Now().Add(72 * time.Hour).Truncate(time.Second).UTC()
				begin(t, turns, id).print <- limits(0.2, week) + "\n" + limits(0.22, week) + "\n" + costing(greetingAsk, "1")
				asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
				require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)
				const shows = "Add points to this task?"
				return started, cookie, waitForCard(t, started, cookie, shows), shows
			},
			result: func(card string) string {
				return `{"reply":"Added.","answers":[{"card":"` + card + `","labels":["Add 2 points"],"quote":"Give the greeting task 2 more points"}]}`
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
