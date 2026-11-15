package hq_test

import (
	"context"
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
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	task := assign(t, started, cookie, greeting, repo)
	worker := begin(t, turns, task)
	held := hold(context.Background(), t, started, wants(task, worker.dir, "Bash", push))
	id := waitForCard(t, started, cookie, "git push origin main")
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
	assert.Equal(t, task, fields["session"])
	assert.Equal(t, repo, fields["dir"])
	assert.Equal(t, "device", fields["by"])
	assert.Equal(t, "allow", fields["answer"])
	assert.NotEmpty(t, fields["created"])
	assert.NotEmpty(t, fields["answered"])
	assert.Equal(t, "\nTask: "+greeting+"\n\nBash: git push origin main\nPublish the branch\n", body)
}

func TestWithdrawnAskLeavesNoFile(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	task := assign(t, started, cookie, greeting, repository(t))
	worker := begin(t, turns, task)
	held := hold(context.Background(), t, started, wants(task, worker.dir, "Bash", push))
	waitForCard(t, started, cookie, "git push origin main")

	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, task).status)
	assert.Equal(t, http.StatusNoContent, await(t, held).status)

	files, err := os.ReadDir(filepath.Join(started.store, "asks"))
	require.NoError(t, err)
	assert.Empty(t, files)
}

func TestLogListsNewestAnswerFirst(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, greeting, named(t, "shop"))).print <- needs(t, "Shop import finished. Ship it?", "Yes")
	id1 := waitForCard(t, started, cookie, "Shop import finished.")
	begin(t, turns, assign(t, started, cookie, greeting, named(t, "blog"))).print <- needs(t, "Blog draft ready. Publish it?", "Yes")
	id2 := waitForCard(t, started, cookie, "Blog draft ready.")

	// The older card is answered last, so answer time and arrival time disagree.
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id2}, "q0other": {"Publish the draft."}}).status)
	next(t, turns)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id1}, "q0other": {"Now reindex search."}}).status)
	next(t, turns)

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
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	begin(t, turns, assign(t, started, cookie, greeting, repository(t))).print <- needs(t, "Notes:\n---\nall migrations applied?", "Yes")
	id := waitForCard(t, started, cookie, "all migrations applied")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {id}, "q0other": {"first line\n---\nlast line"}}).status)
	next(t, turns)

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

func TestLogNamesAnAskFileItCannotRead(t *testing.T) {
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	require.NoError(t, os.WriteFile(filepath.Join(started.store, "asks", "handwritten.md"), []byte("no frontmatter here\n"), 0o600))

	log := page(started, cookie, "/log")

	assert.Equal(t, http.StatusInternalServerError, log.status)
	assert.Contains(t, log.body, "entry handwritten has no frontmatter")
}
