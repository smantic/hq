package hq_test

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestAnsweredAskIsStoredAsMarkdown(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := hold(started, `{"hook_event_name":"PermissionRequest","session_id":"s1","cwd":"/home/me/shop","tool_name":"Bash","tool_input":{"command":"rm -rf build","description":"Clear the build directory"}}`)
	id := waitForCard(t, started, cookie, "rm -rf build")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "answer": {"allow"}}).status)
	await(t, held)

	path := filepath.Join(started.store, "asks", id+".md")
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	file, err := os.ReadFile(path)
	require.NoError(t, err)
	text, hasFence := strings.CutPrefix(string(file), "---\n")
	require.True(t, hasFence)
	head, body, hasBody := strings.Cut(text, "\n---\n")
	require.True(t, hasBody)
	var fields map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(head), &fields))
	assert.Equal(t, id, fields["id"])
	assert.Equal(t, "permission", fields["kind"])
	assert.Equal(t, "s1", fields["session"])
	assert.Equal(t, "/home/me/shop", fields["dir"])
	assert.Equal(t, "device", fields["by"])
	assert.Equal(t, "allow", fields["answer"])
	assert.NotEmpty(t, fields["created"])
	assert.NotEmpty(t, fields["answered"])
	assert.Equal(t, "\nBash: rm -rf build\nClear the build directory\n", body)
}

func TestSettledAskLeavesNoFile(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := hold(started, `{"hook_event_name":"PermissionRequest","session_id":"s1","cwd":"/home/me/shop","tool_name":"Bash","tool_input":{"command":"rm -rf build"}}`)
	waitForCard(t, started, cookie, "rm -rf build")

	require.Equal(t, http.StatusNoContent, hook(started, `{"hook_event_name":"UserPromptSubmit","session_id":"s1","cwd":"/home/me/shop","prompt":"never mind"}`).status)
	await(t, held)

	files, err := os.ReadDir(filepath.Join(started.store, "asks"))
	require.NoError(t, err)
	assert.Empty(t, files)
}

func TestLogListsNewestAnswerFirst(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held1 := hold(started, `{"hook_event_name":"Stop","session_id":"s1","cwd":"/home/me/shop","last_assistant_message":"Shop import finished. Ship it?"}`)
	id1 := waitForCard(t, started, cookie, "Shop import finished.")
	held2 := hold(started, `{"hook_event_name":"Stop","session_id":"s2","cwd":"/home/me/blog","last_assistant_message":"Blog draft ready. Publish it?"}`)
	id2 := waitForCard(t, started, cookie, "Blog draft ready.")

	// The older card is answered last, so answer time and arrival time disagree.
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id2}, "reply": {"Publish the draft."}}).status)
	await(t, held2)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id1}, "reply": {"Now reindex search."}}).status)
	await(t, held1)

	log := page(started, cookie, "/log")
	require.Equal(t, http.StatusOK, log.status)
	newest := strings.Index(log.body, "Now reindex search.")
	oldest := strings.Index(log.body, "Publish the draft.")
	require.GreaterOrEqual(t, newest, 0)
	require.GreaterOrEqual(t, oldest, 0)
	assert.Less(t, newest, oldest)
	assert.Contains(t, log.body, "<b>shop</b>")
	assert.Contains(t, log.body, "<b>blog</b>")
}

func TestReplyWithAFenceLineStaysOneEntry(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	held := hold(started, `{"hook_event_name":"Stop","session_id":"s1","cwd":"/home/me/shop","last_assistant_message":"Notes:\n---\nall migrations applied?"}`)
	id := waitForCard(t, started, cookie, "all migrations applied")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "reply": {"first line\n---\nlast line"}}).status)
	await(t, held)

	log := page(started, cookie, "/log")

	require.Equal(t, http.StatusOK, log.status)
	assert.Equal(t, 1, strings.Count(log.body, "<article>"))
	assert.Contains(t, log.body, "first line\n---\nlast line")
	assert.Contains(t, log.body, "Notes:\n---\nall migrations applied")
}

func TestReplyWithEdgeWhitespaceIsStoredSoItCanBeReadBack(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	sent := say(started, cookie, uuid.New().String(), "What is open?")
	next(t, turns).print <- typed(`{"reply":"\tNothing is open.\nAdd a task with the form.\u2028","tasks":[]}`)

	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	chat := page(started, cookie, "/chat")
	require.Equal(t, http.StatusOK, chat.status)
	assert.Contains(t, chat.body, `<p class="reply">Nothing is open.`+"\nAdd a task with the form.</p>")
}

func TestAnswerIsNotStoredWhenItCouldNotBeReadBack(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	// A session id no real session has: YAML writes it in a form it cannot read again.
	odd := strings.Replace(bashPrompt, `"s1"`, `"\ts1\nx"`, 1)
	held := hold(started, odd)
	id := waitForCard(t, started, cookie, "rm -rf build")

	got := tap(started, cookie, url.Values{"id": {id}, "answer": {"allow"}})

	// The card stays open and the log stays readable.
	assert.Equal(t, http.StatusInternalServerError, got.status)
	assert.Equal(t, id, card(page(started, cookie, "/").body, "rm -rf build"))
	assert.Equal(t, http.StatusOK, page(started, cookie, "/log").status)
	require.Equal(t, http.StatusNoContent, hook(started, strings.Replace(odd, "PermissionRequest", "SessionEnd", 1)).status)
	assert.Empty(t, await(t, held).body)
}

func TestLogNamesAnAskFileItCannotRead(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	require.NoError(t, os.WriteFile(filepath.Join(started.store, "asks", "handwritten.md"), []byte("no frontmatter here\n"), 0o600))

	log := page(started, cookie, "/log")

	assert.Equal(t, http.StatusInternalServerError, log.status)
	assert.Contains(t, log.body, "entry handwritten has no frontmatter")
}
