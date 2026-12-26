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

func TestOrchestratorsTurnRefusedAtAUsageLimitRunsAgainOnceItResets(t *testing.T) {
	const refused = `{"type":"result","is_error":true,"result":"You've hit your limit"}`
	t.Run("Judge", func(t *testing.T) {
		turns := agents(t)
		repo, _ := hub(t)
		started := start(t, t.TempDir(), t.TempDir())
		cookie := pair(t, started)
		id := assign(t, started, cookie, greetingTask, repo)
		worker := begin(t, turns, id)
		commit(t, worker.dir, "greet.go", greetingCode)
		worker.print <- typed(greetingDone)
		resets := time.Now().Add(2 * time.Second).Truncate(time.Second).UTC()

		next(t, turns).print <- refusal(resets) + "\n" + refused

		// The task waits for the limit to reset, with no card and no task added to unblock it, and is judged again then.
		require.Eventually(t, func() bool {
			return strings.Contains(page(started, cookie, "/tasks").body, "starts "+resets.Local().Format("Jan 2 at 3:04 PM"))
		}, patience, tick)
		assert.Contains(t, page(started, cookie, "/").body, "Nothing is waiting on you.")
		judge := next(t, turns)
		assert.Contains(t, judge.stdin, "diff --git a/greet.go b/greet.go\n")
		judge.print <- typed(passed)
		require.Eventually(t, func() bool {
			stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
			return err == nil && strings.Contains(string(stored), "by: orchestrator\nanswer: Accept\n")
		}, patience, tick)
		tasks, err := os.ReadDir(filepath.Join(started.store, "tasks"))
		require.NoError(t, err)
		assert.Len(t, tasks, 1)
		assert.Empty(t, turns)
	})
	t.Run("AnswerToAWorkersQuestion", func(t *testing.T) {
		turns, answers := advisers(t)
		started := start(t, t.TempDir(), t.TempDir())
		cookie := pair(t, started)
		id := assign(t, started, cookie, greetingTask, repository(t))
		begin(t, turns, id).print <- typed(greetingAsk)
		resets := time.Now().Add(2 * time.Second).Truncate(time.Second).UTC()

		next(t, answers).print <- refusal(resets) + "\n" + refused

		// The question waits for the limit to reset, with no card, and the orchestrator answers it then.
		require.Eventually(t, func() bool {
			return strings.Contains(page(started, cookie, "/tasks").body, "starts "+resets.Local().Format("Jan 2 at 3:04 PM"))
		}, patience, tick)
		assert.Contains(t, page(started, cookie, "/").body, "Nothing is waiting on you.")
		next(t, answers).print <- typed(`{"answer":"Period","quote":"","why":"A period suits a plain greeting."}`)
		again := next(t, turns)
		assert.Contains(t, again.flags, "--resume\n"+id+"\n")
		assert.Equal(t, "Period", again.stdin)
	})
	t.Run("RestartDuringTheWait", func(t *testing.T) {
		turns, answers := advisers(t)
		repo, address, store, home := repository(t), temporal(t), t.TempDir(), t.TempDir()
		started := start(t, store, home, "-temporal", address)
		cookie := pair(t, started)
		id := assign(t, started, cookie, greetingTask, repo)
		begin(t, turns, id).print <- typed(greetingAsk)
		resets := time.Now().Add(time.Hour).Truncate(time.Second).UTC()
		next(t, answers).print <- refusal(resets) + "\n" + refused
		waiting := "starts " + resets.Local().Format("Jan 2 at 3:04 PM")
		require.Eventually(t, func() bool { return strings.Contains(page(started, cookie, "/tasks").body, waiting) }, patience, tick)
		require.Equal(t, 0, started.stop())

		// The next hq takes the wait up where it was, and runs no turn before the limit resets.
		again := start(t, store, home, "-temporal", address)
		require.Eventually(t, func() bool { return strings.Contains(page(again, cookie, "/tasks").body, waiting) }, patience, tick)
		assert.Contains(t, page(again, cookie, "/").body, "Nothing is waiting on you.")
		assert.Empty(t, answers)
		assert.Empty(t, turns)
	})
	t.Run("TurnThatWouldAddATaskToFixCI", func(t *testing.T) {
		turns := agents(t)
		// The script fails on every commit: the repository's branch as well as the work.
		repo, _ := scripted(t, "#!/bin/sh\necho '--- FAIL: TestStart'\nexit 1\n")
		started := start(t, t.TempDir(), t.TempDir())
		cookie := pair(t, started)
		id := assign(t, started, cookie, greetingTask, repo)
		worker := begin(t, turns, id)
		commit(t, worker.dir, "greet.go", greetingCode)
		worker.print <- typed(greetingDone)
		resets := time.Now().Add(2 * time.Second).Truncate(time.Second).UTC()

		next(t, turns).print <- refusal(resets) + "\n" + refused

		// The work is not sent back for it: it waits for the limit to reset, and the task to fix CI is added then.
		require.Eventually(t, func() bool {
			return strings.Contains(page(started, cookie, "/tasks").body, "starts "+resets.Local().Format("Jan 2 at 3:04 PM"))
		}, patience, tick)
		fixing := next(t, turns)
		assert.Contains(t, fixing.flags, "the fault is in the repository's CI or in hq")
		fixing.print <- typed(`{"text":"Make TestStart pass on main","dir":"` + repo + `"}`)
		require.Eventually(t, func() bool { return fixFor(t, started, id) != "" }, patience, tick)
		begin(t, turns, fixFor(t, started, id))
		assert.Contains(t, page(started, cookie, "/log").body, "Waiting, with no card, on a task to fix CI or hq.")
		assert.NotContains(t, page(started, cookie, "/").body, "<article ")
		stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
		require.NoError(t, err)
		assert.NotContains(t, string(stored), "sent: ")
	})
}

func TestCardWhoseSummaryAUsageLimitRefusesComesAtOnce(t *testing.T) {
	turns, summaries := scribes(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repository(t))
	begin(t, turns, id).print <- typed(greetingAsk)
	resets := time.Now().Add(time.Hour).Truncate(time.Second).UTC()

	next(t, summaries).print <- refusal(resets) + "\n" + `{"type":"result","is_error":true,"result":"You've hit your limit"}`

	// The question is the user's either way, so its card comes now, without a summary.
	waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	assert.NotContains(t, page(started, cookie, "/tasks").body, "starts "+resets.Local().Format("Jan 2 at 3:04 PM"))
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
