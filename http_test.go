package hq_test

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	heldIdle := hold(started, `{"hook_event_name":"Stop","session_id":"s3","cwd":"/home/me/docs","last_assistant_message":"Docs rebuilt."}`)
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
		return strings.Count(page(started, cookie, "/").body, "<article>") == 2
	}, patience, tick)

	settled := hook(started, `{"hook_event_name":"PostToolUse","session_id":"s1","tool_name":"Bash","tool_input":{"command":"rm -rf build","description":"Clear the build directory"}}`)

	assert.Equal(t, http.StatusNoContent, settled.status)
	assert.Equal(t, http.StatusNoContent, await(t, held1).status)
	queue := page(started, cookie, "/").body
	assert.Equal(t, 1, strings.Count(queue, "<article>"))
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
			heldOther := hold(started, `{"hook_event_name":"Stop","session_id":"s2","cwd":"/home/me/blog","last_assistant_message":"Blog draft ready."}`)
			otherID := waitForCard(t, started, cookie, "Blog draft ready.")

			released := hook(started, test.event)

			assert.Equal(t, http.StatusNoContent, released.status)
			assert.Empty(t, released.body)
			assert.Equal(t, http.StatusNoContent, await(t, heldIdle).status)
			assert.Equal(t, http.StatusNoContent, await(t, heldPrompt).status)
			queue := page(started, cookie, "/").body
			assert.Equal(t, 1, strings.Count(queue, "<article>"))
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
	assert.Equal(t, 1, strings.Count(queue, "<article>"))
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
	heldIdle := hold(started, `{"hook_event_name":"Stop","session_id":"s3","cwd":"/home/me/docs","last_assistant_message":"Docs rebuilt."}`)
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

func TestAccessIsChecked(t *testing.T) {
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
		{name: "answer without a cookie", method: http.MethodPost, path: "/answer", body: "id=x&answer=allow", wantStatus: http.StatusUnauthorized},
		{name: "answer with the session token", method: http.MethodPost, path: "/answer", header: "Authorization", value: "Bearer " + started.token, body: "id=x&answer=allow", wantStatus: http.StatusUnauthorized},
		{name: "pairing link used a second time", method: http.MethodGet, path: pairing, wantStatus: http.StatusForbidden},
		{name: "queue with the paired cookie", method: http.MethodGet, path: "/", header: "Cookie", value: cookie, wantStatus: http.StatusOK},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := request(context.Background(), test.method, started.url+test.path, test.header, test.value, test.body)
			require.NoError(t, got.err)
			assert.Equal(t, test.wantStatus, got.status)
		})
	}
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
		{name: "a question call without questions", payload: `{"hook_event_name":"PermissionRequest","session_id":"s1","tool_name":"AskUserQuestion","tool_input":{"questions":[]}}`, wantErr: "bad questions"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := hook(started, test.payload)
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
	held := hold(started, `{"hook_event_name":"Stop","session_id":"s1","cwd":"/home/me/<i>shop</i>","last_assistant_message":"<script>alert(1)</script>"}`)
	id := waitForCard(t, started, cookie, "alert(1)")

	queue := page(started, cookie, "/").body

	assert.Contains(t, queue, "&lt;script&gt;alert(1)&lt;/script&gt;")
	assert.NotContains(t, queue, "<script>")
	assert.NotContains(t, queue, "<i>shop")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "reply": {"<b>fine</b>"}}).status)
	await(t, held)
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, "&lt;b&gt;fine&lt;/b&gt;")
	assert.NotContains(t, log, "<script>")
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
