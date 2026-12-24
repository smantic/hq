package hq_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOrchestratorsTurnsForATaskCountAgainstItsBudget(t *testing.T) {
	turns, checks := readers(t)
	repo, week := repository(t), time.Now().Add(72*time.Hour).Truncate(time.Second).UTC()
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	first := assign(t, started, cookie, greetingTask, repo)
	next(t, checks).print <- typed(`{"questions":[]}`)
	// The first task measures a point: 2 of them cost a dollar.
	begin(t, turns, first).print <- limits(0.2, week) + "\n" + limits(0.22, week) + "\n" + costing(greetingAsk, "1")
	waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	second := assign(t, started, cookie, "Greet in French", repo)

	// The orchestrator's read of the second task costs 50 cents, which is a point.
	next(t, checks).print <- costing(`{"questions":[],"budget":3}`, "0.5")

	begin(t, turns, second)
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>used 1.0 of 3 points</span>")
}

func TestChecklistStoredForATaskHqMadeIsDropped(t *testing.T) {
	turns, lists := clerks(t)
	repo, store := repository(t), t.TempDir()
	blocked, fix := "6f9619ff-8b86-4d11-b42d-00c04fc964ff", "0b6a3c2e-5d1f-4e8a-9c7b-2f4e6d8a1b3c"
	// A task hq made to fix its process for closed work, stored with the checklist of the user's words for that work.
	require.NoError(t, os.MkdirAll(filepath.Join(store, "tasks"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(store, "tasks", blocked+".md"), []byte("---\nid: "+blocked+
		"\nkind: task\ndir: "+repo+"\ncreated: 2026-12-24T04:23:54Z\nanswered: 2026-12-24T22:00:00Z\nby: device\n"+
		"answer: Close task\ncriteria:\n- "+markItem+"\n---\n\n"+greetingTask+"\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(store, "tasks", fix+".md"), []byte("---\nid: "+fix+
		"\nkind: task\ndir: "+repo+"\nunblocks: "+blocked+"\ncause: conflict\ncreated: 2026-12-24T21:40:06Z\n"+
		"criteria:\n- "+markItem+"\n---\n\nCut the merge conflicts\n"), 0o600))
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)

	// Its worker is given its own text alone, and the task keeps no checklist.
	worker := begin(t, turns, fix)
	assert.Equal(t, "Cut the merge conflicts", worker.stdin)
	stored, err := os.ReadFile(filepath.Join(store, "tasks", fix+".md"))
	require.NoError(t, err)
	assert.NotContains(t, string(stored), "criteria:")
	// Only the closed work's checklist is on the Tasks page.
	assert.Equal(t, 1, strings.Count(page(started, cookie, "/tasks").body, "<li>"+markItem+"</li>"))
	assert.Empty(t, lists)
}

func TestTaskOnGitHubIsNamedByItsOwnerAndRepository(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	origin(t, repo, "git@github.com:acme/greet.git")
	// gh lists the same repository among the user's own. It is offered once, by the folder its task used.
	bin := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\n"+
		`case "$1 $2" in "api --cache") printf 'acme/greet false\nacme/shop false\n' ;; esac`+"\n"), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)

	begin(t, turns, id).print <- typed(greetingAsk)

	waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	assert.Contains(t, page(started, cookie, "/").body, "<b>acme/greet</b>")
	tasks := page(started, cookie, "/tasks").body
	assert.Contains(t, tasks, "<b>acme/greet</b>")
	assert.Contains(t, tasks, `<option value="`+repo+`">acme/greet</option><optgroup label="On GitHub"><option value="acme/shop">acme/shop</option></optgroup>`)
	assert.Contains(t, page(started, cookie, "/workers").body, "<label><span>acme/greet</span>")
}
