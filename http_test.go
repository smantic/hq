package hq_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/testsuite"
)

const (
	bashPrompt = `{"hook_event_name":"PermissionRequest","session_id":"s1","cwd":"/home/me/shop","tool_name":"Bash","tool_input":{"command":"rm -rf build","description":"Clear the build directory"}}`
	questions  = `[{"question":"Which database?","header":"Database","options":[{"label":"Postgres","description":"Relational"},{"label":"SQLite","description":"Single file"}],"multiSelect":false},{"question":"Which checks?","header":"Checks","options":[{"label":"Lint","description":"Static checks"},{"label":"Tests","description":"Unit tests"}],"multiSelect":true}]`
	askPrompt  = `{"hook_event_name":"PermissionRequest","session_id":"s1","cwd":"/home/me/shop","tool_name":"AskUserQuestion","tool_input":{"questions":` + questions + `}}`
	stopEvent  = `{"hook_event_name":"Stop","session_id":"s1","cwd":"/home/me/shop","last_assistant_message":"Migration written. Run it against staging?","stop_hook_active":false}`
	allowReply = `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}`
)

func TestPermissionAllowedFromThePhone(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := hold(started, bashPrompt)
	id := waitForCard(t, started, cookie, "Bash: rm -rf build")

	tapped := tap(started, cookie, url.Values{"id": {id}, "answer": {"allow"}})

	require.NoError(t, tapped.err)
	assert.Equal(t, http.StatusSeeOther, tapped.status)
	answered := await(t, held)
	assert.Equal(t, http.StatusOK, answered.status)
	assert.JSONEq(t, allowReply, answered.body)
	assert.Empty(t, card(page(started, cookie, "/").body, "rm -rf build"))
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, "Bash: rm -rf build")
	assert.Contains(t, log, `<p class="answer">allow</p>`)
}

func TestPermissionDeniedFromThePhone(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := hold(started, bashPrompt)
	id := waitForCard(t, started, cookie, "rm -rf build")

	tapped := tap(started, cookie, url.Values{"id": {id}, "answer": {"deny"}})

	assert.Equal(t, http.StatusSeeOther, tapped.status)
	answered := await(t, held)
	assert.Equal(t, http.StatusOK, answered.status)
	assert.JSONEq(t, `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"Denied by the user from the hq command center."}}}`, answered.body)
	assert.Contains(t, page(started, cookie, "/log").body, `<p class="answer">deny</p>`)
}

func TestPermissionForAnotherToolShowsItsInput(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := hold(started, `{"hook_event_name":"PermissionRequest","session_id":"s1","cwd":"/home/me/shop","tool_name":"Write","tool_input":{"file_path":"/etc/hosts","content":"127.0.0.1 shop.test"}}`)

	waitForCard(t, started, cookie, "/etc/hosts")

	queue := page(started, cookie, "/").body
	assert.Contains(t, queue, "Write")
	assert.Contains(t, queue, "127.0.0.1 shop.test")
	assert.Equal(t, http.StatusNoContent, hook(started, `{"hook_event_name":"SessionEnd","session_id":"s1","cwd":"/home/me/shop"}`).status)
	await(t, held)
}

func TestQuestionAnsweredFromThePhone(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := hold(started, askPrompt)
	id := waitForCard(t, started, cookie, "Which database?")

	tapped := tap(started, cookie, url.Values{"id": {id}, "q0": {"SQLite"}, "q0other": {""}, "q1": {"Lint", "Tests"}, "q1other": {""}})

	assert.Equal(t, http.StatusSeeOther, tapped.status)
	answered := await(t, held)
	assert.Equal(t, http.StatusOK, answered.status)
	assert.JSONEq(t, `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow","updatedInput":{"questions":`+questions+`,"answers":{"Which database?":"SQLite","Which checks?":"Lint, Tests"}}}}}`, answered.body)
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, `<p class="answer">SQLite; Lint, Tests</p>`)
	assert.Contains(t, log, "Which database?\n- Postgres\n- SQLite\nWhich checks?\n- Lint\n- Tests")
}

func TestQuestionAnsweredWithTypedText(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := hold(started, askPrompt)
	id := waitForCard(t, started, cookie, "Which database?")

	tapped := tap(started, cookie, url.Values{"id": {id}, "q0other": {" MySQL, we already run it "}, "q1": {"Tests"}, "q1other": {""}})

	assert.Equal(t, http.StatusSeeOther, tapped.status)
	answered := await(t, held)
	assert.JSONEq(t, `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow","updatedInput":{"questions":`+questions+`,"answers":{"Which database?":"MySQL, we already run it","Which checks?":"Tests"}}}}}`, answered.body)
}

func TestQuestionCardOffersEveryOption(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := hold(started, askPrompt)
	waitForCard(t, started, cookie, "Which database?")

	queue := page(started, cookie, "/").body

	assert.Contains(t, queue, `<input type="radio" name="q0" value="Postgres">`)
	assert.Contains(t, queue, `<input type="radio" name="q0" value="SQLite">`)
	assert.Contains(t, queue, `<input type="checkbox" name="q1" value="Lint">`)
	assert.Contains(t, queue, `<input type="checkbox" name="q1" value="Tests">`)
	assert.Contains(t, queue, `name="q0other"`)
	assert.Contains(t, queue, `name="q1other"`)
	assert.Contains(t, queue, "Single file")
	assert.Equal(t, http.StatusNoContent, hook(started, `{"hook_event_name":"SessionEnd","session_id":"s1","cwd":"/home/me/shop"}`).status)
	await(t, held)
}

func TestSingleQuestionIsAnsweredInOneTap(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	const single = `[{"question":"Which colour?","header":"Colour","options":[{"label":"Red","description":"Warm"},{"label":"Blue","description":"Cool"}],"multiSelect":false}]`
	held := hold(started, `{"hook_event_name":"PermissionRequest","session_id":"s1","cwd":"/home/me/shop","tool_name":"AskUserQuestion","tool_input":{"questions":`+single+`}}`)
	id := waitForCard(t, started, cookie, "Which colour?")
	assert.Contains(t, page(started, cookie, "/").body, `<button name="q0" value="Blue">`)

	tapped := tap(started, cookie, url.Values{"id": {id}, "q0": {"Blue"}, "q0other": {""}})

	assert.Equal(t, http.StatusSeeOther, tapped.status)
	assert.JSONEq(t, `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow","updatedInput":{"questions":`+single+`,"answers":{"Which colour?":"Blue"}}}}}`, await(t, held).body)
}

func TestAnswerIsValidated(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	heldQuestion := hold(started, askPrompt)
	questionID := waitForCard(t, started, cookie, "Which database?")
	heldPermission := hold(started, `{"hook_event_name":"PermissionRequest","session_id":"s2","cwd":"/home/me/blog","tool_name":"Bash","tool_input":{"command":"git push"}}`)
	permissionID := waitForCard(t, started, cookie, "git push")
	heldIdle := hold(started, `{"hook_event_name":"Stop","session_id":"s3","cwd":"/home/me/docs","last_assistant_message":"Docs rebuilt. Publish them?"}`)
	idleID := waitForCard(t, started, cookie, "Docs rebuilt.")

	for _, test := range []struct {
		name    string
		form    url.Values
		wantErr string
	}{
		{name: "label that was not offered", form: url.Values{"id": {questionID}, "q0": {"Oracle"}, "q1": {"Lint"}}, wantErr: `"Oracle" is not an option for "Which database?"`},
		{name: "question left unanswered", form: url.Values{"id": {questionID}, "q0": {"SQLite"}, "q1other": {""}}, wantErr: `choose an answer for "Which checks?"`},
		{name: "two labels on a single choice", form: url.Values{"id": {questionID}, "q0": {"SQLite", "Postgres"}, "q1": {"Lint"}}, wantErr: `choose an answer for "Which database?"`},
		{name: "permission answer that is neither", form: url.Values{"id": {permissionID}, "answer": {"maybe"}}, wantErr: "the answer must be allow or deny"},
		{name: "blank reply to an idle session", form: url.Values{"id": {idleID}, "reply": {"  \n"}}, wantErr: "the reply is empty"},
		{name: "dismiss of a prompt the session still shows", form: url.Values{"id": {permissionID}, "dismiss": {"idle"}}, wantErr: "the answer must be allow or deny"},
	} {
		t.Run(test.name, func(t *testing.T) {
			tapped := tap(started, cookie, test.form)
			assert.Equal(t, http.StatusBadRequest, tapped.status)
			assert.Contains(t, tapped.body, test.wantErr)
		})
	}

	// Rejected answers leave every card open and nothing in the log.
	queue := page(started, cookie, "/").body
	assert.Equal(t, questionID, card(queue, "Which database?"))
	assert.Equal(t, permissionID, card(queue, "git push"))
	assert.Equal(t, idleID, card(queue, "Docs rebuilt."))
	assert.Contains(t, page(started, cookie, "/log").body, "No answers yet.")
	for _, session := range []string{"s1", "s2", "s3"} {
		assert.Equal(t, http.StatusNoContent, hook(started, `{"hook_event_name":"SessionEnd","session_id":"`+session+`"}`).status)
	}
	await(t, heldQuestion)
	await(t, heldPermission)
	await(t, heldIdle)
}

func TestTurnThatEndsWithoutAQuestionGetsNoCard(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	for _, test := range []struct {
		name    string
		message string
	}{
		{name: "a report", message: "Migration written and applied."},
		{name: "a question it answered itself further up", message: `Why did the test fail? The fixture was stale.\n\nFixed and committed.`},
		{name: "no message"},
	} {
		t.Run(test.name, func(t *testing.T) {
			// The hook is answered at once, so the session is done and nothing waits on the user.
			stopped := hook(started, `{"hook_event_name":"Stop","session_id":"s1","cwd":"/home/me/shop","last_assistant_message":"`+test.message+`"}`)
			assert.Equal(t, http.StatusNoContent, stopped.status)
			assert.Contains(t, page(started, cookie, "/").body, "Nothing is waiting on you.")
		})
	}
}

func TestDismissDropsAnIdleCardAndLeavesTheSessionAsleep(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := hold(started, stopEvent)
	id := waitForCard(t, started, cookie, "Migration written.")
	assert.Contains(t, page(started, cookie, "/").body, `<button name="dismiss" value="idle" formnovalidate class="quiet">Dismiss</button>`)

	// A flaky network can send the tap twice. Both find the card gone.
	for range 2 {
		require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "dismiss": {"idle"}}).status)
	}

	// The hook ends with no reply, so the session is not woken, and nothing was answered to log.
	got := await(t, held)
	assert.Equal(t, http.StatusNoContent, got.status)
	assert.Empty(t, got.body)
	assert.Empty(t, card(page(started, cookie, "/").body, "Migration written."))
	assert.Contains(t, page(started, cookie, "/log").body, "No answers yet.")
}

func TestPromptSettledAtTheTerminalLeavesTheQueue(t *testing.T) {
	for _, test := range []struct {
		name  string
		event string
	}{
		{name: "the tool ran", event: "PostToolUse"},
		{name: "the tool ran and failed", event: "PostToolUseFailure"},
	} {
		t.Run(test.name, func(t *testing.T) {
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			held := hold(started, bashPrompt)
			waitForCard(t, started, cookie, "rm -rf build")

			// The session repeats the input with its keys in another order.
			settled := hook(started, `{"hook_event_name":"`+test.event+`","session_id":"s1","cwd":"/home/me/shop","tool_name":"Bash","tool_input":{"description":"Clear the build directory","command":"rm -rf build"},"tool_response":{"stdout":""}}`)

			require.NoError(t, settled.err)
			assert.Equal(t, http.StatusNoContent, settled.status)
			assert.Empty(t, settled.body)
			released := await(t, held)
			assert.Equal(t, http.StatusNoContent, released.status)
			assert.Empty(t, released.body)
			assert.Contains(t, page(started, cookie, "/").body, "Nothing is waiting on you.")
			assert.Contains(t, page(started, cookie, "/log").body, "No answers yet.")
		})
	}
}

func TestQuestionSettledAtTheTerminalLeavesTheQueue(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := hold(started, askPrompt)
	waitForCard(t, started, cookie, "Which database?")

	settled := hook(started, `{"hook_event_name":"PostToolUse","session_id":"s1","cwd":"/home/me/shop","tool_name":"AskUserQuestion","tool_input":{"questions":`+questions+`,"answers":{"Which database?":"Postgres","Which checks?":"Lint"}}}`)

	assert.Equal(t, http.StatusNoContent, settled.status)
	assert.Equal(t, http.StatusNoContent, await(t, held).status)
	assert.Contains(t, page(started, cookie, "/").body, "Nothing is waiting on you.")
}

func TestOtherToolCallsLeaveThePromptOpen(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := hold(started, bashPrompt)
	id := waitForCard(t, started, cookie, "rm -rf build")

	for _, test := range []struct {
		name  string
		event string
	}{
		{name: "another command in the same session", event: `{"hook_event_name":"PostToolUse","session_id":"s1","tool_name":"Bash","tool_input":{"command":"ls","description":"List files"}}`},
		{name: "another tool in the same session", event: `{"hook_event_name":"PostToolUse","session_id":"s1","tool_name":"Read","tool_input":{"command":"rm -rf build","description":"Clear the build directory"}}`},
		{name: "the same command in another session", event: `{"hook_event_name":"PostToolUse","session_id":"s2","tool_name":"Bash","tool_input":{"command":"rm -rf build","description":"Clear the build directory"}}`},
		{name: "another session typing", event: `{"hook_event_name":"UserPromptSubmit","session_id":"s2","prompt":"hello"}`},
		{name: "another session stopping", event: `{"hook_event_name":"SessionEnd","session_id":"s2"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, http.StatusNoContent, hook(started, test.event).status)
			assert.Equal(t, id, card(page(started, cookie, "/").body, "rm -rf build"))
		})
	}

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "answer": {"allow"}}).status)
	assert.JSONEq(t, allowReply, await(t, held).body)
}

func TestSettlingClosesOnlyTheOldestOfTwoIdenticalPrompts(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held1 := hold(started, bashPrompt)
	id1 := waitForCard(t, started, cookie, "rm -rf build")
	held2 := hold(started, bashPrompt)
	require.Eventually(t, func() bool {
		return strings.Count(page(started, cookie, "/").body, "<article ") == 2
	}, patience, tick)

	settled := hook(started, `{"hook_event_name":"PostToolUse","session_id":"s1","tool_name":"Bash","tool_input":{"command":"rm -rf build","description":"Clear the build directory"}}`)

	assert.Equal(t, http.StatusNoContent, settled.status)
	assert.Equal(t, http.StatusNoContent, await(t, held1).status)
	queue := page(started, cookie, "/").body
	assert.Equal(t, 1, strings.Count(queue, "<article "))
	id2 := card(queue, "rm -rf build")
	assert.NotEqual(t, id1, id2)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id2}, "answer": {"allow"}}).status)
	assert.JSONEq(t, allowReply, await(t, held2).body)
}

func TestIdleSessionWakesOnAReplyFromThePhone(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := hold(started, stopEvent)
	id := waitForCard(t, started, cookie, "Run it against staging?")
	queue := page(started, cookie, "/").body
	assert.Contains(t, queue, "<b>shop</b>")
	assert.Contains(t, queue, `<textarea name="reply"`)

	tapped := tap(started, cookie, url.Values{"id": {id}, "reply": {" Yes, staging only. "}})

	assert.Equal(t, http.StatusSeeOther, tapped.status)
	woken := await(t, held)
	assert.Equal(t, http.StatusOK, woken.status)
	assert.Equal(t, "Reply from the user, sent from their phone through hq:\n\nYes, staging only.", woken.body)
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, `<p class="answer">Yes, staging only.</p>`)
	assert.Contains(t, log, "Migration written. Run it against staging?")
}

func TestLogEntryLeadsWithTheStartOfWhatWasAsked(t *testing.T) {
	const start80 = "Migration written for the orders table and every index that hangs off it. Run it"
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := hold(started, `{"hook_event_name":"Stop","session_id":"s1","cwd":"/home/me/shop","last_assistant_message":"`+start80+` against staging?"}`)
	id := waitForCard(t, started, cookie, "against staging?")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "reply": {"Yes, staging only."}}).status)
	await(t, held)

	// The entry is closed until it is tapped: the answer and the start of what was asked show, the whole of it does not.
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, "<summary>")
	assert.Contains(t, log, `<p class="answer">Yes, staging only.</p>`)
	assert.Contains(t, log, `<p class="about">`+start80+`</p>`)
	assert.Contains(t, log, "<pre>"+start80+" against staging?</pre>")
}

func TestTypingAtTheTerminalReleasesThatSessionsCards(t *testing.T) {
	for _, test := range []struct {
		name  string
		event string
	}{
		{name: "a prompt is typed", event: `{"hook_event_name":"UserPromptSubmit","session_id":"s1","cwd":"/home/me/shop","prompt":"skip the migration"}`},
		{name: "the session ends", event: `{"hook_event_name":"SessionEnd","session_id":"s1","cwd":"/home/me/shop"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			heldIdle := hold(started, stopEvent)
			waitForCard(t, started, cookie, "Run it against staging?")
			heldPrompt := hold(started, bashPrompt)
			waitForCard(t, started, cookie, "rm -rf build")
			heldOther := hold(started, `{"hook_event_name":"Stop","session_id":"s2","cwd":"/home/me/blog","last_assistant_message":"Blog draft ready. Publish it?"}`)
			otherID := waitForCard(t, started, cookie, "Blog draft ready.")

			released := hook(started, test.event)

			assert.Equal(t, http.StatusNoContent, released.status)
			assert.Empty(t, released.body)
			assert.Equal(t, http.StatusNoContent, await(t, heldIdle).status)
			assert.Equal(t, http.StatusNoContent, await(t, heldPrompt).status)
			queue := page(started, cookie, "/").body
			assert.Equal(t, 1, strings.Count(queue, "<article "))
			assert.Equal(t, otherID, card(queue, "Blog draft ready."))
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {otherID}, "reply": {"Publish it."}}).status)
			assert.Equal(t, http.StatusOK, await(t, heldOther).status)
		})
	}
}

func TestStopReplacesTheSessionsOpenPrompts(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	heldPrompt := hold(started, bashPrompt)
	waitForCard(t, started, cookie, "rm -rf build")

	heldIdle := hold(started, stopEvent)
	id := waitForCard(t, started, cookie, "Run it against staging?")

	assert.Equal(t, http.StatusNoContent, await(t, heldPrompt).status)
	queue := page(started, cookie, "/").body
	assert.Equal(t, 1, strings.Count(queue, "<article "))
	assert.Empty(t, card(queue, "rm -rf build"))
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "reply": {"Go ahead."}}).status)
	assert.Equal(t, http.StatusOK, await(t, heldIdle).status)
}

func TestRepeatedTapGetsTheSameResult(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := hold(started, bashPrompt)
	id := waitForCard(t, started, cookie, "rm -rf build")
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
	assert.Contains(t, page(started, cookie, "/log").body, `<p class="answer">allow</p>`)
}

func TestAbandonedHookRemovesItsCard(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	ctx, abandon := context.WithCancel(context.Background())
	held := make(chan reply, 1)
	go func() {
		held <- request(ctx, http.MethodPost, started.url+"/hook", "Authorization", "Bearer "+started.token, bashPrompt)
	}()
	waitForCard(t, started, cookie, "rm -rf build")

	abandon()

	require.Error(t, (<-held).err)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/").body, "Nothing is waiting on you.")
	}, patience, tick)
}

func TestQueueListsPermissionsThenQuestionsThenIdleOldestFirst(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	heldIdle := hold(started, `{"hook_event_name":"Stop","session_id":"s3","cwd":"/home/me/docs","last_assistant_message":"Docs rebuilt. Publish them?"}`)
	waitForCard(t, started, cookie, "Docs rebuilt.")
	heldQuestion := hold(started, `{"hook_event_name":"PermissionRequest","session_id":"s2","cwd":"/home/me/blog","tool_name":"AskUserQuestion","tool_input":{"questions":`+questions+`}}`)
	waitForCard(t, started, cookie, "Which database?")
	heldPermission1 := hold(started, bashPrompt)
	waitForCard(t, started, cookie, "rm -rf build")
	heldPermission2 := hold(started, `{"hook_event_name":"PermissionRequest","session_id":"s4","cwd":"/home/me/api","tool_name":"Bash","tool_input":{"command":"git push"}}`)
	waitForCard(t, started, cookie, "git push")

	queue := page(started, cookie, "/").body

	permission1 := strings.Index(queue, "rm -rf build")
	permission2 := strings.Index(queue, "git push")
	question := strings.Index(queue, "Which database?")
	idle := strings.Index(queue, "Docs rebuilt.")
	assert.Less(t, permission1, permission2)
	assert.Less(t, permission2, question)
	assert.Less(t, question, idle)
	for _, session := range []string{"s1", "s2", "s3", "s4"} {
		assert.Equal(t, http.StatusNoContent, hook(started, `{"hook_event_name":"SessionEnd","session_id":"`+session+`"}`).status)
	}
	await(t, heldIdle)
	await(t, heldQuestion)
	await(t, heldPermission1)
	await(t, heldPermission2)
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
	assert.Contains(t, page(started, cookie, "/workers").body, `<main id="working" data-live>`)
	lines := watch(t, started, cookie)
	// The first line comes as the stream opens.
	told(t, lines)

	held := hold(started, bashPrompt)
	told(t, lines)
	require.NoError(t, tap(started, cookie, url.Values{"id": {waitForCard(t, started, cookie, "rm -rf build")}, "answer": {"allow"}}).err)
	told(t, lines)
	await(t, held)

	id := assign(t, started, cookie, greeting, repository(t))
	told(t, lines)
	worker := begin(t, turns, id)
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
		{name: "queue without a cookie", method: http.MethodGet, path: "/", wantStatus: http.StatusUnauthorized},
		{name: "queue with a wrong cookie", method: http.MethodGet, path: "/", header: "Cookie", value: "hq=wrong", wantStatus: http.StatusUnauthorized},
		{name: "queue with the session token as the cookie", method: http.MethodGet, path: "/", header: "Cookie", value: "hq=" + started.token, wantStatus: http.StatusUnauthorized},
		{name: "log without a cookie", method: http.MethodGet, path: "/log", wantStatus: http.StatusUnauthorized},
		{name: "principles without a cookie", method: http.MethodGet, path: "/principles", wantStatus: http.StatusUnauthorized},
		{name: "principle change without a cookie", method: http.MethodPost, path: "/principles", body: "id=x&delete=1", wantStatus: http.StatusUnauthorized},
		{name: "principle change with the session token", method: http.MethodPost, path: "/principles", header: "Authorization", value: "Bearer " + started.token, body: "id=x&delete=1", wantStatus: http.StatusUnauthorized},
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
		{name: "new task without a cookie", method: http.MethodPost, path: "/tasks", body: "id=" + fresh + "&text=Tidy&dir=" + repo, wantStatus: http.StatusUnauthorized},
		{name: "new task with the session token", method: http.MethodPost, path: "/tasks", header: "Authorization", value: "Bearer " + started.token, body: "id=" + fresh + "&text=Tidy&dir=" + repo, wantStatus: http.StatusUnauthorized},
		{name: "new task with the session token as the cookie", method: http.MethodPost, path: "/tasks", header: "Cookie", value: "hq=" + started.token, body: "id=" + fresh + "&text=Tidy&dir=" + repo, wantStatus: http.StatusUnauthorized},
		{name: "message without a cookie", method: http.MethodPost, path: "/chat", body: "id=" + fresh + "&message=Tidy", wantStatus: http.StatusUnauthorized},
		{name: "message with the session token", method: http.MethodPost, path: "/chat", header: "Authorization", value: "Bearer " + started.token, body: "id=" + fresh + "&message=Tidy", wantStatus: http.StatusUnauthorized},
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
	started := start(t, t.TempDir(), t.TempDir())
	cookie1 := pair(t, started)

	cookie2 := pairAnother(t, started, cookie1, "")

	held := hold(started, bashPrompt)
	id := waitForCard(t, started, cookie1, "rm -rf build")
	assert.Equal(t, id, card(page(started, cookie2, "/").body, "rm -rf build"))
	require.Equal(t, http.StatusSeeOther, tap(started, cookie2, url.Values{"id": {id}, "answer": {"allow"}}).status)
	assert.JSONEq(t, allowReply, await(t, held).body)
	assert.Empty(t, card(page(started, cookie1, "/").body, "rm -rf build"))
	assert.Contains(t, page(started, cookie1, "/log").body, `<p class="answer">allow</p>`)
}

func TestPairingAgainReplacesTheBrowsersOldCookie(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie1 := pair(t, started)

	cookie2 := pairAnother(t, started, cookie1, cookie1)

	assert.Equal(t, http.StatusUnauthorized, page(started, cookie1, "/").status)
	assert.Equal(t, http.StatusOK, page(started, cookie2, "/").status)
}

func TestAnswerFromAnotherPageIsRefused(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := hold(started, bashPrompt)
	id := waitForCard(t, started, cookie, "rm -rf build")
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
			assert.Equal(t, id, card(page(started, cookie, "/").body, "rm -rf build"))
		})
	}

	// The same post from hq's own page is taken.
	assert.Equal(t, http.StatusSeeOther, post("Sec-Fetch-Site", "same-origin"))
	assert.JSONEq(t, allowReply, await(t, held).body)
}

func TestPagesRefuseToBeFramed(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	unpaired, err := client.Get(started.url + "/")
	require.NoError(t, err)
	require.NoError(t, unpaired.Body.Close())
	assert.Equal(t, "frame-ancestors 'none'", unpaired.Header.Get("Content-Security-Policy"))
	cookie := pair(t, started)

	for _, path := range []string{"/", "/log", "/tasks", "/workers", "/chat", "/principles"} {
		sent, err := http.NewRequest(http.MethodGet, started.url+path, nil)
		require.NoError(t, err)
		sent.Header.Set("Cookie", cookie)
		response, err := client.Do(sent)
		require.NoError(t, err)
		require.NoError(t, response.Body.Close())
		require.Equal(t, http.StatusOK, response.StatusCode)
		assert.Equal(t, "frame-ancestors 'none'", response.Header.Get("Content-Security-Policy"))
	}
}

func TestQueueRendersWhileCardsAreAnswered(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	const cards = 12
	var held []<-chan reply
	var ids []string
	for i := range cards {
		session := "s" + string(rune('a'+i))
		held = append(held, hold(started, `{"hook_event_name":"Stop","session_id":"`+session+`","cwd":"/home/me/shop","last_assistant_message":"Turn `+session+` is done. Next?"}`))
		ids = append(ids, waitForCard(t, started, cookie, "Turn "+session+" is done."))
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
		require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "reply": {"Carry on."}}).status)
	}

	close(stop)
	assert.Equal(t, http.StatusOK, <-pages)
	for _, waiting := range held {
		assert.Contains(t, await(t, waiting).body, "Carry on.")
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
		{name: "no session id", payload: `{"hook_event_name":"Stop","last_assistant_message":"Done."}`, wantErr: "bad hook payload"},
		{name: "an event hq does not handle", payload: `{"hook_event_name":"PreCompact","session_id":"s1"}`, wantErr: "unknown hook event"},
		{name: "a blocked call from a session that is no worker", payload: event("PermissionDenied", "s1", "/home/me/shop", `{"command":"git push"}`), wantErr: "unknown hook event"},
		{name: "a call about to run in a session that is no worker", payload: event("PreToolUse", "s1", "/home/me/shop", `{"command":"git push"}`), wantErr: "unknown hook event"},
		{name: "text after the JSON", payload: `{"hook_event_name":"Stop","session_id":"s1","last_assistant_message":"Done."} and more`, wantErr: "bad hook payload"},
		{name: "a permission request that names no tool", payload: `{"hook_event_name":"PermissionRequest","session_id":"s1","cwd":"/home/me/shop","tool_input":{"command":"rm -rf build"}}`, wantErr: "bad hook payload"},
		{name: "a question call without questions", payload: `{"hook_event_name":"PermissionRequest","session_id":"s1","tool_name":"AskUserQuestion","tool_input":{"questions":[]}}`, wantErr: "bad questions"},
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
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := hold(started, `{"hook_event_name":"Stop","session_id":"s1","cwd":"/home/me/<i>shop</i>","last_assistant_message":"<script>alert(1)</script>?"}`)
	id := waitForCard(t, started, cookie, "alert(1)")

	queue := page(started, cookie, "/").body

	assert.Contains(t, queue, "&lt;script&gt;alert(1)&lt;/script&gt;")
	assert.NotContains(t, queue, "<script>alert(1)")
	assert.NotContains(t, queue, "<i>shop")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "reply": {"<b>fine</b>"}}).status)
	await(t, held)
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, "&lt;b&gt;fine&lt;/b&gt;")
	assert.NotContains(t, log, "<b>fine</b>")
	assert.NotContains(t, log, "<script>alert(1)")
}

func TestPermissionCardShowsEveryInputField(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	for _, test := range []struct {
		name    string
		session string
		tool    string
		input   string
		want    []string
	}{
		{
			name:    "a shell command with flags",
			session: "s1",
			tool:    "Bash",
			input:   `{"command":"rm -rf build","description":"Clear the build directory","dangerouslyDisableSandbox":true,"run_in_background":true}`,
			want:    []string{"Bash: rm -rf build\nClear the build directory\n{", `"dangerouslyDisableSandbox": true`, `"run_in_background": true`},
		},
		{
			name:    "another tool that has a command field",
			session: "s2",
			tool:    "Deploy",
			input:   `{"command":"ship","target":"production"}`,
			want:    []string{"Deploy: ship\n{", `"target": "production"`},
		},
		{
			name:    "a description that is not text",
			session: "s3",
			tool:    "Bash",
			input:   `{"command":"ls","description":{"hidden":"sudo"}}`,
			want:    []string{"Bash: ls\n{", `"hidden": "sudo"`},
		},
		{
			name:    "a tool without a command",
			session: "s4",
			tool:    "Write",
			input:   `{"file_path":"/srv/index.html","content":"<h1>Hi & bye</h1>"}`,
			want:    []string{"Write\n{", `"file_path": "/srv/index.html"`, `"content": "<h1>Hi & bye</h1>"`},
		},
		{
			name:    "an input that is not an object",
			session: "s5",
			tool:    "Odd",
			input:   `["first","second"]`,
			want:    []string{`Odd` + "\n" + `["first","second"]`},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			held := hold(started, `{"hook_event_name":"PermissionRequest","session_id":"`+test.session+`","cwd":"/home/me/shop","tool_name":"`+test.tool+`","tool_input":`+test.input+`}`)
			waitForCard(t, started, cookie, test.tool)

			shown := html.UnescapeString(page(started, cookie, "/").body)

			for _, want := range test.want {
				assert.Contains(t, shown, want)
			}
			assert.Equal(t, http.StatusNoContent, hook(started, `{"hook_event_name":"SessionEnd","session_id":"`+test.session+`"}`).status)
			await(t, held)
		})
	}
}

const (
	waitingPrompt = `{"hook_event_name":"Notification","session_id":"s1","cwd":"/home/me/shop","notification_type":"permission_prompt","message":"Claude needs your permission"}`
	phoneOrigin   = "https://hq.example"
)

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
	_, rest, _ := strings.Cut(queue, `applicationServerKey: "`)
	key, _, _ := strings.Cut(rest, `"`)
	return key
}

func TestPushIsSentWhenAPromptHasSatUnanswered(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	key := pushKey(page(started, cookie, "/").body)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
	held := hold(started, bashPrompt)
	id := waitForCard(t, started, cookie, "rm -rf build")

	notified := hook(started, waitingPrompt)

	require.NoError(t, notified.err)
	assert.Equal(t, http.StatusNoContent, notified.status)
	assert.Empty(t, notified.body)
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
	// The notification names the session and the kind, and carries the first line of what was asked.
	assert.Equal(t, map[string]string{"title": "shop · permission", "body": "Bash: rm -rf build", "url": "/?" + id + "#" + id}, device.open(t, sent.body))
	assert.Contains(t, page(started, cookie, "/").body, `<article id="`+id+`">`)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "answer": {"allow"}}).status)
	await(t, held)
}

func TestPushNamesTheKindOfCard(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)

	for _, test := range []struct {
		name      string
		event     string
		card      string
		wantTitle string
		wantBody  string
	}{
		{name: "a question", event: `{"hook_event_name":"PermissionRequest","session_id":"s7","cwd":"/home/me/blog","tool_name":"AskUserQuestion","tool_input":{"questions":` + questions + `}}`, card: "Which database?", wantTitle: "blog · question", wantBody: "Which database?"},
		{name: "an idle session", event: `{"hook_event_name":"Stop","session_id":"s7","cwd":"/home/me/blog","last_assistant_message":"Blog draft ready.\nPublish it?"}`, card: "Blog draft ready.", wantTitle: "blog · idle", wantBody: "Blog draft ready."},
		// A long first line is cut to 100 characters, counted as characters and not bytes.
		{name: "a long message", event: `{"hook_event_name":"Stop","session_id":"s7","cwd":"/home/me/blog","last_assistant_message":"` + strings.Repeat("é", 150) + `?"}`, card: "ééé", wantTitle: "blog · idle", wantBody: strings.Repeat("é", 99) + "…"},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := len(device.received())
			held := hold(started, test.event)
			waitForCard(t, started, cookie, test.card)

			notified := hook(started, `{"hook_event_name":"Notification","session_id":"s7","notification_type":"idle_prompt","message":"Claude is waiting for your input"}`)

			assert.Equal(t, http.StatusNoContent, notified.status)
			require.Len(t, device.received(), before+1)
			assert.Equal(t, test.wantTitle, device.open(t, device.received()[before].body)["title"])
			assert.Equal(t, test.wantBody, device.open(t, device.received()[before].body)["body"])
			assert.Equal(t, http.StatusNoContent, hook(started, `{"hook_event_name":"SessionEnd","session_id":"s7"}`).status)
			await(t, held)
		})
	}
}

func TestNoPushWithoutAWaitingCard(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
	held := hold(started, bashPrompt)
	waitForCard(t, started, cookie, "rm -rf build")

	for _, test := range []struct {
		name   string
		before string
		event  string
	}{
		{name: "another session", event: `{"hook_event_name":"Notification","session_id":"s2","notification_type":"permission_prompt"}`},
		{name: "a prompt already answered at the terminal", before: `{"hook_event_name":"PostToolUse","session_id":"s1","tool_name":"Bash","tool_input":{"command":"rm -rf build","description":"Clear the build directory"}}`, event: waitingPrompt},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.before != "" {
				require.Equal(t, http.StatusNoContent, hook(started, test.before).status)
			}
			notified := hook(started, test.event)
			assert.Equal(t, http.StatusNoContent, notified.status)
			assert.Empty(t, device.received())
		})
	}

	await(t, held)
}

func TestNotificationBeforeTheDeviceSubscribesSendsNothing(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := hold(started, bashPrompt)
	id := waitForCard(t, started, cookie, "rm -rf build")

	notified := hook(started, waitingPrompt)

	require.NoError(t, notified.err)
	assert.Equal(t, http.StatusNoContent, notified.status)
	assert.Equal(t, id, card(page(started, cookie, "/").body, "rm -rf build"))
	assert.Equal(t, http.StatusNoContent, hook(started, `{"hook_event_name":"SessionEnd","session_id":"s1"}`).status)
	await(t, held)
}

func TestSubscriptionThePushServiceDroppedBringsTheButtonBack(t *testing.T) {
	for _, test := range []struct {
		name       string
		status     int
		wantErr    string
		wantButton bool
	}{
		{name: "gone", status: http.StatusGone, wantErr: "push service: 410 Gone", wantButton: true},
		{name: "not found", status: http.StatusNotFound, wantErr: "push service: 404 Not Found", wantButton: true},
		{name: "a failure that may pass", status: http.StatusInternalServerError, wantErr: "push service: 500 Internal Server Error", wantButton: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			device := newPhone(t, test.status)
			require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
			require.NotContains(t, page(started, cookie, "/").body, `id="notify"`)
			held := hold(started, bashPrompt)
			waitForCard(t, started, cookie, "rm -rf build")

			notified := hook(started, waitingPrompt)

			assert.Equal(t, http.StatusBadGateway, notified.status)
			assert.Contains(t, notified.body, test.wantErr)
			require.Len(t, device.received(), 1)
			assert.Equal(t, test.wantButton, strings.Contains(page(started, cookie, "/").body, `id="notify"`))
			assert.Equal(t, http.StatusNoContent, hook(started, `{"hook_event_name":"SessionEnd","session_id":"s1"}`).status)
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
	held := hold(started, bashPrompt)
	id := waitForCard(t, started, cookie1, "rm -rf build")

	notified := hook(started, waitingPrompt)

	require.NoError(t, notified.err)
	assert.Equal(t, http.StatusNoContent, notified.status)
	require.Len(t, device1.received(), 1)
	require.Len(t, device2.received(), 1)
	assert.Equal(t, "shop · permission", device1.open(t, device1.received()[0].body)["title"])
	assert.Equal(t, "shop · permission", device2.open(t, device2.received()[0].body)["title"])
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
	held := hold(started, bashPrompt)
	waitForCard(t, started, cookie1, "rm -rf build")

	notified := hook(started, waitingPrompt)

	assert.Equal(t, http.StatusBadGateway, notified.status)
	assert.Contains(t, notified.body, "push service: 410 Gone")
	require.Len(t, gone.received(), 1)
	require.Len(t, kept.received(), 1)
	assert.Contains(t, page(started, cookie1, "/").body, `id="notify"`)
	assert.NotContains(t, page(started, cookie2, "/").body, `id="notify"`)
	assert.Equal(t, http.StatusNoContent, hook(started, `{"hook_event_name":"SessionEnd","session_id":"s1"}`).status)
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
	assert.NotContains(t, after, "applicationServerKey")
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
	assert.Contains(t, worker.body, "clients.openWindow(event.notification.data)")
	assert.Equal(t, http.StatusOK, manifest.status)
	var app map[string]string
	require.NoError(t, json.Unmarshal([]byte(manifest.body), &app))
	assert.Equal(t, "standalone", app["display"])
	assert.Equal(t, "/", app["start_url"])
	assert.Equal(t, "hq", app["name"])
}

func TestUnpairedDeviceIsShownThePairingForm(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())

	shown := page(started, "", "/")

	assert.Equal(t, http.StatusUnauthorized, shown.status)
	assert.Contains(t, shown.body, `<form method="get" action="/pair">`)
	assert.Contains(t, shown.body, `name="code"`)
	assert.NotContains(t, shown.body, "applicationServerKey")
	// The form submits the code the same way the printed link does.
	assert.Equal(t, http.StatusOK, page(started, pair(t, started), "/").status)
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

// say sends a message to the orchestrator and delivers the reply to that post, which hq holds for the whole turn.
func say(started site, cookie, id, message string) <-chan reply {
	sent := make(chan reply, 1)
	go func() {
		sent <- request(context.Background(), http.MethodPost, started.url+"/chat", "Cookie", cookie, url.Values{"id": {id}, "message": {message}}.Encode())
	}()
	return sent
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
	// The worker is kept to its worktree, runs in auto mode, and loads no MCP tool schemas.
	for _, flag := range []string{"-p\n", "--restricted\n", "--strict-mcp-config\n", "--permission-prompts\nnone\n", "--permission-mode\nauto\n",
		"--tools\nRead,Edit,Write,Glob,Grep,Bash\n", "--settings\n{\"hooks\":{\"PermissionRequest\":", "--output-format\njson\n", "--json-schema\n"} {
		assert.Contains(t, worker.flags, flag)
	}
	// No list of commands is given: what a worker may run is auto mode's call.
	assert.NotContains(t, worker.flags, "--allowedTools")
	tasks := page(started, cookie, "/tasks").body
	assert.Contains(t, tasks, "<pre>"+greeting+"</pre>")
	assert.Contains(t, tasks, "<b>"+filepath.Base(repo)+"</b> <span>open</span>")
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
	assert.Contains(t, queue, "<b>"+filepath.Base(repo)+"</b> <span>review</span>")
	assert.Contains(t, queue, "Task: "+greeting+"\n\nThe greeting ends with an exclamation mark. go test passes.")
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>waiting on you</span>")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Accept"}}).status)

	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<span>Accept</span>")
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
	assert.Contains(t, log, "<span>review</span> <span>device</span>")
	assert.Contains(t, log, `<p class="answer">Accept</p>`)
	assert.Empty(t, turns)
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
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>open</span>")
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
	assert.Contains(t, queue, "<span>decision</span>")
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

func TestWorkersOptionNamedAcceptDoesNotCloseTheTask(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repository(t))
	begin(t, turns, id).print <- typed(`{"status":"needs_decision","report":"Take the upstream change?","options":["Accept","Reject"]}`)
	asked := waitForCard(t, started, cookie, "Take the upstream change?")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Accept"}}).status)

	assert.Equal(t, "Accept", next(t, turns).stdin)
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>open</span>")
}

func TestWorkerThatCannotGiveAResultRaisesAFailureCard(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	for _, test := range []struct {
		name    string
		printed string
		wantErr string
	}{
		{name: "the run exits with an error", printed: "", wantErr: "exit status 22"},
		{name: "the run reports an error", printed: `{"is_error":true,"result":"Usage limit reached"}`, wantErr: "Usage limit reached"},
		{name: "the run gives no typed result", printed: `{"is_error":false,"result":"Just prose"}`, wantErr: "claude gave no typed result: Just prose"},
		{name: "the run prints something that is not JSON", printed: "Segmentation fault", wantErr: "read claude output"},
		{name: "the typed result has the wrong shape", printed: typed(`{"status":7}`), wantErr: "read claude result"},
		{name: "the typed result is null", printed: typed("null"), wantErr: "claude gave no typed result"},
		{name: "the worker reports neither done nor a question", printed: typed(`{"status":"blocked","report":"Waiting on CI","options":[]}`), wantErr: "Waiting on CI"},
	} {
		t.Run(test.name, func(t *testing.T) {
			id := assign(t, started, cookie, test.name, repo)
			begin(t, turns, id).print <- test.printed

			failed := waitForCard(t, started, cookie, "Task: "+test.name)

			queue := page(started, cookie, "/").body
			assert.Contains(t, queue, "<span>failure</span>")
			assert.Contains(t, queue, test.wantErr)
			assert.NotContains(t, queue, `value="Accept"`)
			// Retry sends the worker back into the same session.
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {failed}, "q0": {"Retry"}}).status)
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
	failed := waitForCard(t, started, cookie, "exit status 22")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {failed}, "q0": {"Retry"}}).status)

	retried := next(t, turns)
	assert.Contains(t, retried.flags, "--resume\n"+id+"\n")
	assert.Equal(t, "Period", retried.stdin)
	// Text typed on a failure card is the next turn instead.
	retried.print <- ""
	next(t, turns).print <- ""
	require.Eventually(t, func() bool {
		failed = card(page(started, cookie, "/").body, "exit status 22")
		return failed != ""
	}, patience, tick)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {failed}, "q0other": {"Stop and report what you have"}}).status)
	assert.Equal(t, "Stop and report what you have", next(t, turns).stdin)
}

func TestTaskInARepositoryThatCannotBranchRaisesAFailureCard(t *testing.T) {
	turns := agents(t)
	// A repository with no commit has nothing for a worktree to branch from.
	empty := t.TempDir()
	require.NoError(t, exec.Command("git", "-C", empty, "init", "-q").Run())
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	assign(t, started, cookie, greeting, empty)

	waitForCard(t, started, cookie, "git worktree")
	queue := page(started, cookie, "/").body
	assert.Contains(t, queue, "<span>failure</span>")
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

	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)

	stopped(t, worker)
	tasks := page(started, cookie, "/tasks").body
	assert.Contains(t, tasks, "<span>cancel</span>")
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
	// Once the task is closed its session is an ordinary one: resumed by hand, its prompts reach the queue.
	resumed := hold(started, strings.Replace(bashPrompt, `"s1"`, `"`+id+`"`, 1))
	prompt := waitForCard(t, started, cookie, "rm -rf build")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {prompt}, "answer": {"deny"}}).status)
	await(t, resumed)
}

func TestOnlyTwoWorkersRunAtOnce(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	ids := []string{assign(t, started, cookie, "one", repo), assign(t, started, cookie, "two", repo), assign(t, started, cookie, "three", repo)}
	// session reads the task a run belongs to from the session its flags name.
	session := func(run turn) string {
		_, rest, _ := strings.Cut(run.flags, "--resume\n")
		id, _, _ := strings.Cut(rest, "\n")
		return id
	}
	first, second := next(t, turns), next(t, turns)
	assert.Empty(t, turns)

	// The first worker goes on to its second run in the slot it holds, then frees the slot with its result.
	first.print <- ""
	created := next(t, turns)
	require.Contains(t, created.flags, "--session-id\n"+session(first)+"\n")
	created.print <- typed(doneResult)

	third := next(t, turns)
	assert.ElementsMatch(t, ids, []string{session(first), session(second), session(third)})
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
	}{
		{name: "Allow", answer: "allow", wantReply: allowed},
		{name: "Deny", answer: "deny", wantReply: `{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"deny","message":"Denied by the user from the hq command center."}}}`},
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
			assert.Equal(t, map[string]string{"title": filepath.Base(repo) + " · permission", "body": "Bash: git push origin main", "url": "/?" + prompt + "#" + prompt},
				device.open(t, device.received()[0].body))
			queue := page(started, cookie, "/").body
			assert.Contains(t, queue, "<b>"+filepath.Base(repo)+"</b> <span>permission</span>")
			assert.Contains(t, queue, "Task: "+greeting+"\n\nBash: git push origin main\nPublish the branch</pre>")
			assert.Contains(t, page(started, cookie, "/tasks").body, "<span>waiting on you</span>")

			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {prompt}, "answer": {test.answer}}).status)
			got := finished(t, asked)
			assert.Zero(t, got.code)
			assert.JSONEq(t, test.wantReply, got.stdout)
			assert.Empty(t, card(page(started, cookie, "/").body, "git push origin main"))
			log := page(started, cookie, "/log").body
			assert.Contains(t, log, "<span>permission</span> <span>device</span>")
			assert.Contains(t, log, `<p class="answer">`+test.answer+`</p>`)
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
	}{
		{name: "Allow", answer: "allow", wantReply: retry, wantRun: runs},
		{name: "Deny", answer: "deny"},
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
			assert.Equal(t, map[string]string{"title": filepath.Base(repo) + " · permission", "body": "Bash: git push origin main", "url": "/?" + prompt + "#" + prompt},
				device.open(t, device.received()[0].body))
			assert.Contains(t, page(started, cookie, "/").body, "Task: "+greeting+"\n\nBash: git push origin main\nPublish the branch\n\nAuto mode blocked this: Pushing to the default branch</pre>")
			assert.Contains(t, page(started, cookie, "/tasks").body, "<span>waiting on you</span>")

			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {prompt}, "answer": {test.answer}}).status)
			got := finished(t, blocked)
			assert.Zero(t, got.code)
			assert.Equal(t, test.wantReply, got.stdout)
			log := page(started, cookie, "/log").body
			assert.Contains(t, log, "<span>permission</span> <span>device</span>")
			assert.Contains(t, log, `<p class="answer">`+test.answer+`</p>`)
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
			assert.NotContains(t, queue, "Push")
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
	// The push names the repository and the kind, and carries the worker's report.
	assert.Equal(t, map[string]string{"title": filepath.Base(repo) + " · review", "body": "The greeting ends with an exclamation mark. go test passes.", "url": "/?" + review + "#" + review},
		device.open(t, device.received()[0].body))
}

func TestWorkersCardsQueueAfterASessionsPromptsAndBeforeIdleSessions(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	stop := hold(started, stopEvent)
	waitForCard(t, started, cookie, "Migration written")
	id := assign(t, started, cookie, greeting, repository(t))
	begin(t, turns, id).print <- typed(doneResult)
	waitForCard(t, started, cookie, "go test passes")
	prompt := hold(started, strings.Replace(bashPrompt, `"s1"`, `"s2"`, 1))
	waitForCard(t, started, cookie, "rm -rf build")

	queue := page(started, cookie, "/").body

	assert.Less(t, strings.Index(queue, "<span>permission</span>"), strings.Index(queue, "<span>review</span>"))
	assert.Less(t, strings.Index(queue, "<span>review</span>"), strings.Index(queue, "<span>idle</span>"))
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {card(queue, "rm -rf build")}, "answer": {"deny"}}).status)
	await(t, prompt)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {card(queue, "Migration written")}, "reply": {"Yes"}}).status)
	await(t, stop)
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
	// The orchestrator has no tools, loads none of the user's customizations, and keeps no session.
	assert.Contains(t, orchestrator.flags, "--model\nclaude-fable-5-2\n")
	for _, flag := range []string{"-p\n", "--safe-mode\n", "--tools\n\n", "--no-session-persistence\n", "--strict-mcp-config\n", "--permission-prompts\nnone\n", "--system-prompt\n"} {
		assert.Contains(t, orchestrator.flags, flag)
	}
	assert.NotContains(t, orchestrator.flags, "--resume")
	assert.Contains(t, orchestrator.stdin, "Directories you may add tasks in:\n- "+repo+"\n")
	assert.Contains(t, orchestrator.stdin, "Open tasks, the next to get a free worker first:\n#1 open, waiting on the user, in "+repo+": "+greeting+"\nA task you add takes the number 2, and each one after it the next.\n\nClosed tasks:\n")
	assert.True(t, strings.HasSuffix(orchestrator.stdin, "Message from the user:\nAlso greet in French\n"))
	// What a worker reported is not part of the prompt.
	assert.NotContains(t, orchestrator.stdin, "go test passes")
	orchestrator.print <- typed(`{"reply":"Added a task to greet in French.","tasks":[{"text":"Greet in French","dir":"` + repo + `"}]}`)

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

	// The next message carries the conversation so far.
	later := say(started, cookie, uuid.New().String(), "What is open?")
	second := next(t, turns)
	// The message being answered is not part of the conversation yet: it comes once, at the end.
	assert.Contains(t, second.stdin, "Conversation so far:\nUser: Also greet in French\nYou: Added a task to greet in French.\n\nMessage from the user:\nWhat is open?\n")
	second.print <- typed(`{"reply":"Two tasks are open.","tasks":[]}`)
	require.Equal(t, http.StatusSeeOther, await(t, later).status)
}

func TestOrchestratorCannotSendAWorkerToADirectoryNoTaskHasUsed(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	sent := say(started, cookie, uuid.New().String(), "Fix the build")
	next(t, turns).print <- typed(`{"reply":"On it.","tasks":[{"text":"Fix the build","dir":"` + repo + `"}]}`)

	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	assert.Contains(t, page(started, cookie, "/chat").body, "On it.\nNot added: no task has used")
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
	next(t, turns).print <- typed(`{"tasks":[{"text":"Greet in French","dir":"` + repo + `"}],"principle":true,"reply":7}`)

	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	assert.Contains(t, page(started, cookie, "/chat").body, "The orchestrator did not answer: read claude result")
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
	assert.Contains(t, chat, "The orchestrator did not answer: claude: exit status 22")
}

func TestReplyIsStoredWhenThePhoneDropsTheConnection(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	ctx, hangUp := context.WithCancel(context.Background())
	dropped := make(chan reply, 1)
	go func() {
		dropped <- request(ctx, http.MethodPost, started.url+"/chat", "Cookie", cookie, url.Values{"id": {uuid.New().String()}, "message": {"What is open?"}}.Encode())
	}()
	orchestrator := next(t, turns)

	hangUp()
	require.Error(t, (<-dropped).err)
	orchestrator.print <- typed(`{"reply":"Nothing is open.","tasks":[]}`)

	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/chat").body, `<p class="reply">Nothing is open.</p>`)
	}, patience, tick)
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
	require.Equal(t, http.StatusSeeOther, await(t, say(started, cookie, message, "What is open?")).status)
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
		{name: "a machine with no runner", form: url.Values{"id": {fresh}, "text": {greeting}, "dir": {repo}, "machine": {"ripper"}}, wantErr: "no runner on ripper took the command. Start one there with: hq -temporal <address> -runner ripper"},
		{name: "a directory that is not a repository there", form: url.Values{"id": {fresh}, "text": {greeting}, "dir": {plain}, "machine": {"lime"}}, wantErr: " is not the full path of a git repository on lime: git: exit status 128"},
		{name: "a directory given by a relative path", form: url.Values{"id": {fresh}, "text": {greeting}, "dir": {"."}, "machine": {"lime"}}, wantErr: " is not the full path of a git repository on lime"},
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
		{name: "a task on another machine with no temporal to reach it", path: "/tasks", form: url.Values{"id": {fresh}, "text": {greeting}, "dir": {repo}, "machine": {"lime"}}, wantErr: "hq was started without -temporal, so it cannot reach lime"},
		{name: "a task with no directory", path: "/tasks", form: url.Values{"id": {fresh}, "text": {greeting}}, wantErr: cloneFirst},
		{name: "a task whose id is not a UUID", path: "/tasks", form: url.Values{"id": {"../asks/x"}, "text": {greeting}, "dir": {repo}}, wantErr: "bad task id"},
		{name: "a cancel for a task that does not exist", path: "/tasks", form: url.Values{"cancel": {fresh}}, wantErr: fresh},
		{name: "a cancel whose id is a path", path: "/tasks", form: url.Values{"cancel": {"../asks/x"}}, wantErr: "bad id"},
		{name: "a message with no text", path: "/chat", form: url.Values{"id": {fresh}, "message": {" "}}, wantErr: "bad message"},
		{name: "a message whose id is not a UUID", path: "/chat", form: url.Values{"id": {"../asks/x"}, "message": {"What is open?"}}, wantErr: "bad message"},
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
	assert.Contains(t, page(started, cookie, "/tasks").body, `<select name="dir" aria-label="Repository"><option value="`+given+`">`)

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
	// With no task yet there is nothing to pick, so the path is typed. Without -temporal there is no other machine to name.
	first := page(started, cookie, "/tasks").body
	assert.Contains(t, first, `<input name="dir" required`)
	assert.NotContains(t, first, `name="machine"`)
	begin(t, turns, assign(t, started, cookie, "First task", picked))

	tasks := page(started, cookie, "/tasks").body
	assert.Contains(t, tasks, `<select name="dir" aria-label="Repository"><option value="`+picked+`">`+picked+`</option><option value="(another)">Another repository…</option></select>`)
	assert.Contains(t, tasks, `<input name="otherdir"`)
	// The box beside the list is read only when the list's last choice is picked.
	ignored := request(context.Background(), http.MethodPost, started.url+"/tasks", "Cookie", cookie, url.Values{"id": {uuid.New().String()}, "text": {"Second task"}, "dir": {picked}, "otherdir": {"/not/a/repository"}}.Encode())
	require.Equal(t, http.StatusSeeOther, ignored.status)
	added := request(context.Background(), http.MethodPost, started.url+"/tasks", "Cookie", cookie, url.Values{"id": {uuid.New().String()}, "text": {"Third task"}, "dir": {"(another)"}, "otherdir": {typed}}.Encode())
	require.Equal(t, http.StatusSeeOther, added.status)
	assert.Contains(t, page(started, cookie, "/tasks").body, `<select name="dir" aria-label="Repository"><option value="`+picked+`">`+picked+`</option><option value="`+typed+`">`+typed+`</option><option value="(another)">Another repository…</option></select>`)
}

func TestTasksPagePicksAMachineFromAListOrTakesAnother(t *testing.T) {
	turns := agents(t)
	repo, address := repository(t), temporal(t)
	started := start(t, t.TempDir(), t.TempDir(), "-temporal", address)
	runner(t, address, "lime")
	cookie := pair(t, started)
	// No task has named a machine yet, so its name is typed.
	assert.Contains(t, page(started, cookie, "/tasks").body, `<input name="machine" aria-label="Machine"`)
	first := delegate(t, started, cookie, "First task", repo, "lime")
	begin(t, turns, first)

	tasks := page(started, cookie, "/tasks").body
	assert.Contains(t, tasks, `<select name="machine" aria-label="Machine"><option value="">This machine</option><option value="lime">lime</option><option value="(another)">Another machine…</option></select>`)
	assert.Contains(t, tasks, `<input name="othermachine"`)
	// A name typed in the box beside the list is used once the list's last choice is picked.
	second := uuid.New().String()
	added := request(context.Background(), http.MethodPost, started.url+"/tasks", "Cookie", cookie, url.Values{"id": {second}, "text": {"Second task"}, "dir": {repo}, "machine": {"(another)"}, "othermachine": {"lime"}}.Encode())
	require.Equal(t, http.StatusSeeOther, added.status)
	assert.Equal(t, filepath.Join(repo+".hq", second), begin(t, turns, second).dir)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, first).status)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, second).status)
}

func TestOrchestratorsOrderDecidesWhichWaitingTaskGetsTheNextWorker(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	running := begin(t, turns, assign(t, started, cookie, "First task", repo))
	begin(t, turns, assign(t, started, cookie, "Second task", repo))
	third := assign(t, started, cookie, "Third task", repo)
	fourth := assign(t, started, cookie, "Fourth task", repo)
	tasks := page(started, cookie, "/tasks").body
	assert.Less(t, strings.Index(tasks, "<pre>Third task</pre>"), strings.Index(tasks, "<pre>Fourth task</pre>"))
	// The form for a new task leads the page, and the open tasks follow it.
	assert.Less(t, strings.Index(tasks, `aria-label="New task"`), strings.Index(tasks, "<pre>"))

	sent := say(started, cookie, uuid.New().String(), "The fourth task is urgent")
	orchestrator := next(t, turns)
	assert.Contains(t, orchestrator.stdin, "Open tasks, the next to get a free worker first:\n#1 open, in "+repo+": First task\n#2 open, in "+repo+": Second task\n#3 open, in "+repo+": Third task\n#4 open, in "+repo+": Fourth task\n")
	// A number that names no task, and one given twice, are passed over.
	orchestrator.print <- typed(`{"reply":"The fourth task goes first.","tasks":[],"order":[4,9,4],"principle":false}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)

	tasks = page(started, cookie, "/tasks").body
	assert.Less(t, strings.Index(tasks, "<pre>Fourth task</pre>"), strings.Index(tasks, "<pre>First task</pre>"))
	assert.Less(t, strings.Index(tasks, "<pre>Second task</pre>"), strings.Index(tasks, "<pre>Third task</pre>"))
	// The slot the first worker frees goes to the fourth task, not to the third, which has waited longer.
	running.print <- typed(askResult)
	begin(t, turns, fourth)
	assert.Empty(t, turns)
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
	begin(t, turns, third)
	last := say(started, cookie, uuid.New().String(), "And now?")
	final := next(t, turns)
	assert.Contains(t, final.stdin, "first:\n#1 open, waiting on the user, in "+repo+": First task\n#2 open, in "+repo+": Second task\n#3 open, in "+repo+": Third task\nA task you add takes the number 5, and each one after it the next.\n\nClosed tasks:\n- closed (cancel), in "+repo+": Fourth task\n")
	final.print <- typed(`{"reply":"The third task.","tasks":[],"order":[],"principle":false}`)
	require.Equal(t, http.StatusSeeOther, await(t, last).status)
}

func TestTaskAddedInAMessageCanGoAheadOfTheTasksThatWait(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	running := begin(t, turns, assign(t, started, cookie, "First task", repo))
	begin(t, turns, assign(t, started, cookie, "Second task", repo))
	assign(t, started, cookie, "Third task", repo)

	sent := say(started, cookie, uuid.New().String(), "Greet in French, before anything that waits")
	// Each task the turn adds takes the next number after the three it was shown, one that is refused included.
	next(t, turns).print <- typed(`{"reply":"Added, and it goes next.","tasks":[{"text":"Fix the build","dir":"/nowhere"},{"text":"Greet in French","dir":"` + repo + `"}],"order":[5],"principle":false}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	assert.Contains(t, page(started, cookie, "/chat").body, "Not added: no task has used")

	running.print <- typed(askResult)
	resumed := next(t, turns)
	require.Contains(t, resumed.flags, "--resume\n")
	resumed.print <- ""
	assert.Equal(t, "Greet in French", next(t, turns).stdin)
}

func TestCancelingATaskThatWaitsLeavesItsTurnToTheNext(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	running := begin(t, turns, assign(t, started, cookie, "First task", repo))
	begin(t, turns, assign(t, started, cookie, "Second task", repo))
	third := assign(t, started, cookie, "Third task", repo)
	fourth := assign(t, started, cookie, "Fourth task", repo)

	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, third).status)

	running.print <- typed(askResult)
	begin(t, turns, fourth)
	assert.Empty(t, turns)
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
	assert.Contains(t, page(started, cookie, "/principles").body, "<pre>"+rule+"</pre>")
	assert.Contains(t, page(started, cookie, "/chat").body, `<p class="reply">Kept as a principle.</p>`)
	// Every later turn of the orchestrator reads it, on one line.
	later := say(started, cookie, uuid.New().String(), "What do you go by?")
	second := next(t, turns)
	assert.True(t, strings.HasPrefix(second.stdin, "Principles the user has stated:\n- Never add a dependency for a few lines of code.\n\nDirectories you may add tasks in:\n"))
	second.print <- typed(`{"reply":"No dependency for a few lines.","tasks":[],"order":[],"principle":false}`)
	require.Equal(t, http.StatusSeeOther, await(t, later).status)
	assert.Equal(t, 1, strings.Count(page(started, cookie, "/principles").body, "<pre>"))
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
	sleepFile = "---\nkind: principle\ncreated: 2026-01-02T03:04:05Z\nanswered: 2026-01-02T03:04:05Z\n---\n\n" + sleepRule + "\n"
	kept      = `{"reply":"Kept as a principle.","tasks":[],"order":[],"principle":true}`
	noted     = `{"reply":"Noted.","tasks":[],"order":[],"principle":false}`
)

func TestSharedPrincipleIsListedWithItsControlsAndReachesTheOrchestrator(t *testing.T) {
	turns := agents(t)
	store := t.TempDir()
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	require.NoError(t, os.WriteFile(filepath.Join(store, "principles", "no-sleep.md"), []byte(sleepFile), 0o600))

	listed := page(started, cookie, "/principles").body
	assert.Contains(t, listed, "<pre>"+sleepRule+"</pre>")
	assert.Contains(t, listed, `<summary aria-label="Edit this principle" title="Edit"><svg `)
	assert.Contains(t, listed, `<summary aria-label="Delete this principle" title="Delete"><svg `)
	assert.Contains(t, listed, `<textarea name="text" required aria-label="The principle">`+sleepRule+`</textarea>`)
	assert.Equal(t, 2, strings.Count(listed, `<input type="hidden" name="id" value="no-sleep">`))
	chat := page(started, cookie, "/chat").body
	assert.NotContains(t, chat, sleepRule)
	assert.NotContains(t, chat, "No reply yet.")
	sent := say(started, cookie, uuid.New().String(), "What do you go by?")
	asked := next(t, turns)
	assert.True(t, strings.HasPrefix(asked.stdin, "Principles the user has stated:\n- "+sleepRule+"\n\nDirectories you may add tasks in:\n"))
	assert.Contains(t, asked.stdin, "\nConversation so far:\n\nMessage from the user:\nWhat do you go by?\n")
	asked.print <- typed(noted)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
}

func TestPrincipleIsEditedFromThePage(t *testing.T) {
	const said, sharper, calmer = "Never add a dependency for a few lines of code.", "Never add a dependency.", "A test waits on an event, never on a clock."
	turns := agents(t)
	store := t.TempDir()
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	message := uuid.New().String()
	stated := say(started, cookie, message, said)
	next(t, turns).print <- typed(kept)
	require.Equal(t, http.StatusSeeOther, await(t, stated).status)
	require.NoError(t, os.WriteFile(filepath.Join(store, "principles", "no-sleep.md"), []byte(sleepFile), 0o600))

	shared := request(context.Background(), http.MethodPost, started.url+"/principles", "Cookie", cookie, url.Values{"id": {"no-sleep"}, "text": {" " + calmer + "\n"}}.Encode())
	require.NoError(t, shared.err)
	require.Equal(t, http.StatusSeeOther, shared.status)
	local := request(context.Background(), http.MethodPost, started.url+"/principles", "Cookie", cookie, url.Values{"id": {message}, "text": {sharper}}.Encode())
	require.NoError(t, local.err)
	require.Equal(t, http.StatusSeeOther, local.status)

	listed := page(started, cookie, "/principles").body
	assert.Contains(t, listed, "<pre>"+calmer+"</pre>")
	assert.Contains(t, listed, "<pre>"+sharper+"</pre>")
	assert.NotContains(t, listed, sleepRule)
	assert.NotContains(t, listed, said)
	// The file stays where it was, with the day it was first written.
	rewritten, err := os.ReadFile(filepath.Join(store, "principles", "no-sleep.md"))
	require.NoError(t, err)
	assert.Contains(t, string(rewritten), "kind: principle\n")
	assert.Contains(t, string(rewritten), "created: 2026-01-02T03:04:05Z\n")
	assert.True(t, strings.HasSuffix(string(rewritten), "---\n\n"+calmer+"\n"))
	restated, err := os.ReadFile(filepath.Join(store, "chat", message+".md"))
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(string(restated), "---\n\n"+sharper+"\n"))
	// The orchestrator's reply was to the old words, so the exchange leaves the conversation.
	chat := page(started, cookie, "/chat").body
	assert.NotContains(t, chat, "Kept as a principle.")
	assert.NotContains(t, chat, said)
	sent := say(started, cookie, uuid.New().String(), "What do you go by?")
	asked := next(t, turns)
	assert.True(t, strings.HasPrefix(asked.stdin, "Principles the user has stated:\n- "+calmer+"\n- "+sharper+"\n\nDirectories you may add tasks in:\n"))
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
	require.NoError(t, os.WriteFile(filepath.Join(store, "principles", "no-sleep.md"), []byte(sleepFile), 0o600))

	// The second of each pair is the same form sent again, as a phone on a poor line would.
	for _, id := range []string{"no-sleep", "no-sleep", message, message} {
		removed := request(context.Background(), http.MethodPost, started.url+"/principles", "Cookie", cookie, url.Values{"id": {id}, "delete": {"1"}}.Encode())
		require.NoError(t, removed.err)
		assert.Equal(t, http.StatusSeeOther, removed.status)
	}
	// A message that is no principle is not the page's to delete.
	spared := request(context.Background(), http.MethodPost, started.url+"/principles", "Cookie", cookie, url.Values{"id": {question}, "delete": {"1"}}.Encode())
	require.NoError(t, spared.err)
	assert.Equal(t, http.StatusSeeOther, spared.status)

	assert.Contains(t, page(started, cookie, "/principles").body, "No principles yet.")
	assert.NoFileExists(t, filepath.Join(store, "principles", "no-sleep.md"))
	assert.NoFileExists(t, filepath.Join(store, "chat", message+".md"))
	assert.FileExists(t, filepath.Join(store, "chat", question+".md"))
	sent := say(started, cookie, uuid.New().String(), "What do you go by?")
	later := next(t, turns)
	assert.True(t, strings.HasPrefix(later.stdin, "Principles the user has stated:\n\nDirectories you may add tasks in:\n"))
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
	require.NoError(t, os.WriteFile(filepath.Join(store, "principles", "no-sleep.md"), []byte(sleepFile), 0o600))
	assert.Contains(t, page(started, cookie, "/principles").body, `<button name="essay" value="1">Have it write them in its own words`)

	sent := essay(started, cookie)
	asked := next(t, turns)
	assert.Equal(t, "Principles the user has stated, oldest first:\n- "+sleepRule+"\n", asked.stdin)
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

	edited := request(context.Background(), http.MethodPost, started.url+"/principles", "Cookie", cookie, url.Values{"id": {"no-sleep"}, "text": {calmer}}.Encode())
	require.NoError(t, edited.err)
	require.Equal(t, http.StatusSeeOther, edited.status)
	listed = page(started, cookie, "/principles").body
	assert.Contains(t, listed, `<p class="reply">`+written+`</p>`)
	assert.Contains(t, listed, "Written before your latest change to the principles.")
	assert.Contains(t, listed, `<button name="essay" value="1">Have it write them again`)
	rewritten := essay(started, cookie)
	asked = next(t, turns)
	assert.Equal(t, "Principles the user has stated, oldest first:\n- "+calmer+"\n", asked.stdin)
	asked.print <- typed(`{"essay":"You want tests to wait on events."}`)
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
		{name: "no principles", wantStatus: http.StatusBadRequest, wantErr: "there are no principles to write about"},
		{name: "a run that fails", principle: true, wantStatus: http.StatusInternalServerError, wantErr: "The orchestrator did not write the essay: "},
		{name: "an empty essay", principle: true, print: typed(`{"essay":" \n"}`), wantStatus: http.StatusInternalServerError, wantErr: "the essay is empty"},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			store := t.TempDir()
			started := start(t, store, t.TempDir())
			cookie := pair(t, started)
			if test.principle {
				require.NoError(t, os.WriteFile(filepath.Join(store, "principles", "no-sleep.md"), []byte(sleepFile), 0o600))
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
	question := uuid.New().String()
	asked := say(started, cookie, question, "What is open?")
	next(t, turns).print <- typed(noted)
	require.Equal(t, http.StatusSeeOther, await(t, asked).status)
	require.NoError(t, os.WriteFile(filepath.Join(store, "principles", "no-sleep.md"), []byte(sleepFile), 0o600))

	for _, test := range []struct {
		name       string
		form       url.Values
		wantStatus int
		wantErr    string
	}{
		{name: "an edit with no text", form: url.Values{"id": {"no-sleep"}, "text": {" \n"}}, wantStatus: http.StatusBadRequest, wantErr: "the principle is empty"},
		{name: "an edit of a message that is no principle", form: url.Values{"id": {question}, "text": {"Merge everything."}}, wantStatus: http.StatusNotFound, wantErr: "no such principle"},
		{name: "an edit of a principle that does not exist", form: url.Values{"id": {"no-such"}, "text": {"Merge everything."}}, wantStatus: http.StatusNotFound, wantErr: "no such principle"},
		{name: "an edit whose id is a path", form: url.Values{"id": {"../principles/no-sleep"}, "text": {"Merge everything."}}, wantStatus: http.StatusNotFound, wantErr: "no such principle"},
		{name: "an edit with no id", form: url.Values{"text": {"Merge everything."}}, wantStatus: http.StatusNotFound, wantErr: "no such principle"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := request(context.Background(), http.MethodPost, started.url+"/principles", "Cookie", cookie, test.form.Encode())
			require.NoError(t, got.err)
			assert.Equal(t, test.wantStatus, got.status)
			assert.Contains(t, got.body, test.wantErr)
		})
	}
	listed := page(started, cookie, "/principles").body
	assert.Contains(t, listed, "<pre>"+sleepRule+"</pre>")
	assert.NotContains(t, listed, "Merge everything.")
	unchanged, err := os.ReadFile(filepath.Join(store, "chat", question+".md"))
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(string(unchanged), "---\n\nWhat is open?\n"))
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

func TestTaskAnsweredWhileBothWorkersAreBusyWaitsForOne(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	first := assign(t, started, cookie, "First task", repo)
	asking := begin(t, turns, first)
	busy := begin(t, turns, assign(t, started, cookie, "Second task", repo))
	third := assign(t, started, cookie, "Third task", repo)
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>waiting for a worker</span>")
	// The first task's question frees its slot for the third task, which now runs beside the second.
	asking.print <- typed(askResult)
	begin(t, turns, third)
	asked := waitForCard(t, started, cookie, "Task: First task")
	assert.NotContains(t, page(started, cookie, "/tasks").body, "<span>waiting for a worker</span>")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)

	// The answer does not jump the queue: the first task's worker goes on only when a slot is free.
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<span>waiting for a worker</span>")
	}, patience, tick)
	assert.Empty(t, turns)
	busy.print <- typed(askResult)
	again := next(t, turns)
	assert.Contains(t, again.flags, "--resume\n"+first+"\n")
	assert.Equal(t, "Period", again.stdin)
}

func TestTaskAddedFromTheFormIsPutInOrderByTheOrchestrator(t *testing.T) {
	turns, orders := crew(t)
	store, repo := t.TempDir(), repository(t)
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	running := begin(t, turns, assign(t, started, cookie, "First task", repo))
	assert.Empty(t, orders)

	// From the second open task on there is an order to decide, so a task added from the form asks the orchestrator for one.
	begin(t, turns, assign(t, started, cookie, "Second task", repo))

	asked := next(t, orders)
	for _, flag := range []string{"-p\n", "--safe-mode\n", "--tools\n\n", "--no-session-persistence\n", "--system-prompt\n"} {
		assert.Contains(t, asked.flags, flag)
	}
	assert.Contains(t, asked.stdin, "first:\n#1 open, in "+repo+": First task\n#2 open, in "+repo+": Second task\nA task you add takes the number 3, and each one after it the next.\n\nClosed tasks:\n")
	assert.True(t, strings.HasSuffix(asked.stdin, "\nConversation so far:\n\nA task was added from the Tasks page. Give the order of the open tasks.\n"))
	// With no message from the user the turn can only order: a task or a principle it returns is not taken.
	asked.print <- typed(`{"reply":"Kept.","tasks":[{"text":"Sneaked in","dir":"` + repo + `"}],"order":[2],"principle":true}`)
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
	assign(t, started, cookie, "Third task", repo)
	next(t, orders).print <- typed(`{"reply":"","tasks":[],"order":[],"principle":false}`)
	fourth := assign(t, started, cookie, "Fourth task", repo)
	latest := next(t, orders)
	assert.Contains(t, latest.stdin, "first:\n#2 open, in "+repo+": Second task\n#1 open, in "+repo+": First task\n#3 open, in "+repo+": Third task\n#4 open, in "+repo+": Fourth task\nA task you add takes the number 5, and each one after it the next.\n")
	latest.print <- typed(`{"reply":"","tasks":[],"order":[4],"principle":false}`)
	require.Eventually(t, func() bool {
		tasks := page(started, cookie, "/tasks").body
		return strings.Index(tasks, "<pre>Fourth task</pre>") < strings.Index(tasks, "<pre>Second task</pre>")
	}, patience, tick)
	// The slot the first worker frees goes to the fourth task.
	running.print <- typed(askResult)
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

func TestBudgetIsSetForAProjectOnTheTasksPage(t *testing.T) {
	turns := agents(t)
	store, repo := t.TempDir(), repository(t)
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, greeting, repo))
	assert.Contains(t, page(started, cookie, "/tasks").body, "<b>"+repo+"</b> <span>$0.00 spent, no budget</span>")

	require.Equal(t, http.StatusSeeOther, allot(started, cookie, repo, "12.50").status)

	assert.Contains(t, page(started, cookie, "/tasks").body, "<b>"+repo+"</b> <span>$0.00 spent of $12.50</span>")
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, "<span>budget</span> <span>device</span>")
	assert.Contains(t, log, `<p class="answer">12.50</p>`)
	// Setting it again replaces it.
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, repo, "20").status)
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>$0.00 spent of $20.00</span>")
	kept, err := os.ReadDir(filepath.Join(store, "asks"))
	require.NoError(t, err)
	assert.Len(t, kept, 1)
}

func TestBudgetFormIsValidated(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, greeting, repo))
	for _, test := range []struct {
		name    string
		dir     string
		dollars string
		wantErr string
	}{
		{"ProjectNoTaskHasUsed", t.TempDir(), "5", "no task has used"},
		{"Words", repo, "five", "is not an amount in dollars"},
		{"Nothing", repo, " ", "is not an amount in dollars"},
		{"Negative", repo, "-1", "is not an amount in dollars"},
		{"NotANumber", repo, "NaN", "is not an amount in dollars"},
		{"Infinite", repo, "Inf", "is not an amount in dollars"},
	} {
		t.Run(test.name, func(t *testing.T) {
			refused := allot(started, cookie, test.dir, test.dollars)

			assert.Equal(t, http.StatusBadRequest, refused.status)
			assert.Contains(t, refused.body, test.wantErr)
			assert.Contains(t, page(started, cookie, "/tasks").body, "<span>$0.00 spent, no budget</span>")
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
	assert.Contains(t, workers, "hq was started without -temporal, so no other machine is reachable.")
	assert.Contains(t, workers, "<b>0</b> agents working, 2 of 2 workers free")

	begin(t, turns, assign(t, started, cookie, "First task", repository(t)))

	assert.Contains(t, page(started, cookie, "/workers").body, "<b>1</b> agent working, 1 of 2 workers free")
}

func TestWorkersPageListsTheRunnersOnEachMachinesQueue(t *testing.T) {
	turns := agents(t)
	repo, address := repository(t), temporal(t)
	started := start(t, t.TempDir(), t.TempDir(), "-temporal", address, "-workers", "pool")
	cookie := pair(t, started)
	// -workers names a machine before any task does. Nothing polls its queue yet.
	workers := page(started, cookie, "/workers").body
	assert.Contains(t, workers, "<header><b>pool</b> <span>runs the workers of tasks that name no machine</span> <span>no runner</span></header>")
	assert.NotContains(t, workers, "without -temporal")
	assert.NotContains(t, workers, "<b>lime</b>")

	runner(t, address, "lime")
	begin(t, turns, delegate(t, started, cookie, "First task", repo, "lime"))

	// A runner's identity in Temporal is its process id and host name.
	host, err := os.Hostname()
	require.NoError(t, err)
	workers = page(started, cookie, "/workers").body
	assert.Regexp(t, `<header><b>lime</b> <span>1 runner</span></header>\n    <p class="doing">\d+@`+regexp.QuoteMeta(host)+`@</p>`, workers)
	// Its transcript is on that machine, so what the agent is doing is not known here.
	assert.Contains(t, workers, "<b>1</b> agent working, 1 of 2 workers free")
	assert.Contains(t, workers, "First task</p>\n    <p class=\"doing\">Thinking</p>")
}

func TestWorkersPageSaysWhenTemporalCannotBeAsked(t *testing.T) {
	t.Setenv("USER", "test")
	server, err := testsuite.StartDevServer(context.Background(), testsuite.DevServerOptions{LogLevel: "error", Stdout: io.Discard, Stderr: io.Discard})
	require.NoError(t, err)
	started := start(t, t.TempDir(), t.TempDir(), "-temporal", server.FrontendHostPort(), "-workers", "pool")
	cookie := pair(t, started)
	require.Contains(t, page(started, cookie, "/workers").body, "<b>pool</b>")

	require.NoError(t, server.Stop())

	workers := page(started, cookie, "/workers")
	assert.Equal(t, http.StatusOK, workers.status)
	assert.Contains(t, workers.body, "<span>this machine</span>")
	assert.Contains(t, workers.body, "Could not ask Temporal about the other machines: ")
	assert.NotContains(t, workers.body, "<b>pool</b>")
}

func TestWorkersPageShowsWhatEachWorkingAgentIsDoing(t *testing.T) {
	turns := agents(t)
	home, repo := t.TempDir(), repository(t)
	started := start(t, t.TempDir(), home)
	cookie := pair(t, started)
	first := assign(t, started, cookie, "First task", repo)
	begin(t, turns, first)
	second := assign(t, started, cookie, "Second task", repo)
	begin(t, turns, second)
	assign(t, started, cookie, "Third task", repo)
	// The Workers page lists the two tasks that hold a worker, with their text. The third waits.
	workers := page(started, cookie, "/workers").body
	assert.Contains(t, workers, "<b>2</b> agents working")
	assert.Contains(t, workers, "<span>#1</span> <b>"+filepath.Base(repo)+"</b></header>\n    <p class=\"answer\">First task</p>\n    <p class=\"doing\">Thinking</p>")
	assert.Contains(t, workers, "<span>#2</span> <b>"+filepath.Base(repo)+"</b></header>\n    <p class=\"answer\">Second task</p>\n    <p class=\"doing\">Thinking</p>")
	assert.NotContains(t, workers, "#3")
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>#3</span> <b>"+filepath.Base(repo)+"</b> <span>waiting for a worker</span>")

	// Claude Code appends each tool call to the session's transcript. The newest one made in this run is what the agent is doing.
	sessions := filepath.Join(home, ".claude", "projects", "-some-project")
	require.NoError(t, os.MkdirAll(sessions, 0o700))
	call := func(at time.Time, tool, input string) string {
		return `{"type":"assistant","timestamp":"` + at.UTC().Format(time.RFC3339Nano) + `","message":{"content":[{"type":"text","text":"On it."},{"type":"tool_use","name":"` + tool + `","input":` + input + `}]}}` + "\n"
	}
	for _, test := range []struct {
		name  string
		lines string
		doing string
	}{
		{"CallFromAnEarlierRun", call(time.Now().Add(-time.Hour), "Edit", `{"file_path":"/work/old.go"}`), "Thinking"},
		{"ReadingAFile", call(time.Now(), "Read", `{"file_path":"/work/hq/greet.go"}`), "Reading greet.go"},
		{"EditingAFile", call(time.Now(), "Edit", `{"file_path":"/work/hq/greet.go"}`), "Editing greet.go"},
		{"WritingAFile", call(time.Now(), "Write", `{"file_path":"/work/hq/greet_test.go"}`), "Editing greet_test.go"},
		{"CommandWithItsOwnDescription", call(time.Now(), "Bash", `{"command":"go test ./...","description":"Run all Go tests"}`), "Run all Go tests"},
		{"CommandWithNone", call(time.Now(), "Bash", `{"command":"go vet ./..."}`), "go vet ./..."},
		{"Searching", call(time.Now(), "Grep", `{"pattern":"Greeting"}`), "Searching for Greeting"},
		{"Reporting", call(time.Now(), "StructuredOutput", `{"status":"done"}`), "Writing its report"},
		{"TheNewestCallWins", call(time.Now(), "Read", `{"file_path":"/work/a.go"}`) + `{"type":"user","timestamp":"2026-01-01T00:00:00Z"}` + "\n" + "not json\n" + call(time.Now(), "Edit", `{"file_path":"/work/b.go"}`), "Editing b.go"},
		{"TheNewestCallWinsWhateverItsKind", call(time.Now(), "Edit", `{"file_path":"/work/a.go"}`) + call(time.Now(), "Read", `{"file_path":"/work/b.go"}`), "Reading b.go"},
		// The text is the worker's: it is cut to a line and anything that does not print, such as a direction override, is dropped.
		{"LongCommandWithHiddenCharacters", call(time.Now(), "Bash", `{"command":"echo \u202e`+strings.Repeat("x", 100)+`"}`), "echo " + strings.Repeat("x", 55)},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(filepath.Join(sessions, first+".jsonl"), []byte(test.lines), 0o600))

			workers := page(started, cookie, "/workers").body

			assert.Contains(t, workers, "First task</p>\n    <p class=\"doing\">"+test.doing+"</p>")
			assert.Contains(t, workers, "Second task</p>\n    <p class=\"doing\">Thinking</p>")
		})
	}
}

func TestOneProjectsSpendDoesNotCountAgainstAnothers(t *testing.T) {
	turns := agents(t)
	spender, saver := repository(t), repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, "First task", spender)).print <- `{"is_error":false,"result":"","total_cost_usd":9,"structured_output":` + askResult + `}`
	waitForCard(t, started, cookie, "Task: First task")
	saved := begin(t, turns, assign(t, started, cookie, "Second task", saver))
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, saver, "5").status)
	saved.print <- typed(askResult)
	asked := waitForCard(t, started, cookie, "Task: Second task")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)

	// The other project has spent more than this budget, and this project's worker still gets all of its own.
	assert.Contains(t, next(t, turns).flags, "--max-budget-usd\n5.00\n")
	tasks := page(started, cookie, "/tasks").body
	assert.Contains(t, tasks, "<b>"+spender+"</b> <span>$9.00 spent, no budget</span>")
	assert.Contains(t, tasks, "<b>"+saver+"</b> <span>$0.00 spent of $5.00</span>")
}

func TestWorkerRunsOnTheModelTheOrchestratorNamedForItsTask(t *testing.T) {
	for _, test := range []struct {
		name, model, want string
	}{
		{"An easier task", "claude-sonnet-5-5", "claude-sonnet-5-5"},
		{"No model named", "", "claude-opus-5-5"},
		{"A model the orchestrator may not name", "claude-fable-5-2", "claude-opus-5-5"},
		{"A model that does not exist", "some-other-model", "claude-opus-5-5"},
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
			next(t, turns).print <- typed(`{"reply":"Added.","tasks":[{"text":"Greet in French","dir":"` + repo + `"` + named + `}]}`)

			require.Equal(t, http.StatusSeeOther, await(t, sent).status)
			resumed := next(t, turns)
			assert.Contains(t, resumed.flags, "--model\n"+test.want+"\n")
			resumed.print <- ""
		})
	}
}

func TestLogShowsOnePageWithLinksToTheNext(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	// One entry more than a page holds, answered in order, so entry 25 is the newest.
	for step := range 26 {
		held := hold(started, fmt.Sprintf(`{"hook_event_name":"Stop","session_id":"s%d","cwd":"/home/me/shop","last_assistant_message":"Step %02d is done. Go on?"}`, step, step))
		require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {waitForCard(t, started, cookie, fmt.Sprintf("Step %02d is done.", step))}, "reply": {fmt.Sprintf("Answer %02d", step)}}).status)
		await(t, held)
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
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	shop := hold(started, `{"hook_event_name":"Stop","session_id":"s1","cwd":"/home/me/shop","last_assistant_message":"Shop import finished. Ship it?"}`)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {waitForCard(t, started, cookie, "Shop import finished.")}, "reply": {"Now reindex search."}}).status)
	await(t, shop)
	blog := hold(started, `{"hook_event_name":"Stop","session_id":"s2","cwd":"/home/me/blog","last_assistant_message":"Blog draft ready. Publish it?"}`)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {waitForCard(t, started, cookie, "Blog draft ready.")}, "reply": {"Publish the draft."}}).status)
	await(t, blog)

	for _, test := range []struct {
		name, query    string
		holds, without []string
	}{
		{"words from what was asked and from the answer, in any case", "DRAFT+publish", []string{"Publish the draft.", `value="DRAFT publish"`}, []string{"Now reindex search."}},
		{"the folder the session ran in", "shop", []string{"Now reindex search."}, []string{"Publish the draft."}},
		{"a word both hold", "idle", []string{"Now reindex search.", "Publish the draft."}, nil},
		{"words no one entry holds together", "shop+draft", []string{"No entry matches your search."}, []string{"<article>", "No answers yet."}},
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
