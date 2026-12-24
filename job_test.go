package hq_test

import (
	"net/http"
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
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>used 1 of 3 points</span>")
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

	// A task closed while its worker runs keeps the name.
	shop := repository(t)
	origin(t, shop, "git@github.com:acme/shop.git")
	second := assign(t, started, cookie, "Second task", shop)
	stopping := begin(t, turns, second)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, second).status)
	stopped(t, stopping)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<span>1 turn</span> <span>canceled by you</span>")
	}, patience, tick)
	assert.Contains(t, page(started, cookie, "/tasks").body, "<b>acme/shop</b>")
}
