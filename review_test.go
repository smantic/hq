package hq_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReviewOfClosedTasksProposesTasksForTheUserToAdd(t *testing.T) {
	turns := agents(t)
	repo, _ := hub(t)
	started, cookie, review := evaluating(t, turns, t.TempDir(), t.TempDir(), repo)

	// The review is a turn with no tools. It is shown hq's rules, where it may propose, and each closed task with what it took.
	for _, flag := range []string{"--model\nclaude-fable-5-2\n", "--tools\n\n", "--no-session-persistence\n"} {
		assert.Contains(t, review.flags, flag)
	}
	// A proposal's first line leads its card and its phone alert, so it is asked for as one short plain sentence.
	assert.Contains(t, review.flags, "Begin text with one short sentence, on a line of its own, that tells the user in plain words")
	assert.True(t, strings.HasPrefix(review.stdin, "The rules hq gives its agents, as they are in hq's source, version "))
	assert.Contains(t, review.stdin, "- To each worker: You are a worker for hq")
	assert.Contains(t, review.stdin, "Directories you may propose a task in:\n- "+repo+"\n")
	assert.Contains(t, review.stdin, "Your last report: none, this is the first review.")
	// A repository on GitHub is named by its owner and name.
	assert.Regexp(t, "- In acme/greet, closed cancel by device, rules version [0-9a-f]{12}: 1 turns, sent back 0 times, cards waited 0s, \\$0.00. Task: "+greeting+"\n", review.stdin)
	assert.True(t, strings.HasSuffix(review.stdin, "\nReview hq's recent work.\n"))
	review.print <- typed(`{"report":"Tasks are canceled before their first turn ends.","proposals":[` +
		`{"text":"Say in the worker rules that a task can be canceled","dir":"` + repo + `","stops":"Tasks canceled before their first turn ends, 1 of 1"},{"text":"Somewhere new","dir":"/elsewhere"},` +
		`{"text":"  ","dir":"` + repo + `"},{"text":"Second","dir":"` + repo + `"},{"text":"Third","dir":"` + repo + `"},{"text":"Fourth","dir":"` + repo + `"}]}`)

	// Only a directory a task has used gets a proposal, and only the first three are kept.
	proposed := waitForCard(t, started, cookie, "Say in the worker rules that a task can be canceled")
	queue := page(started, cookie, "/").body
	assert.Contains(t, queue, "<legend>Add this task? Or type changes to it, and it is added with them.</legend>")
	assert.Contains(t, queue, `<button name="q0" value="Add task" class="recommended">Add task <em>Recommended</em><small>Adds it to your tasks.</small></button>`)
	assert.Contains(t, queue, `<button name="q0" value="Dismiss">Dismiss<small>Adds nothing. The next review is told you dismissed it.</small></button>`)
	assert.Contains(t, queue, "Third")
	assert.NotContains(t, queue, "Somewhere new")
	assert.NotContains(t, queue, "Fourth")
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, "<b>all repositories</b> <span>review of hq&#39;s work</span> <span>by the orchestrator</span>")
	assert.Contains(t, log, "Tasks are canceled before their first turn ends.")
	assert.Equal(t, 1, strings.Count(log, "<article>"))
	// What the proposal says should stop shows on its card and in the review's entry, and is no part of the task's text.
	assert.Contains(t, queue, `<p class="about">When it is done, this should stop: Tasks canceled before their first turn ends, 1 of 1</p>`)
	assert.Contains(t, log, "Proposed, in acme/greet:\nSay in the worker rules that a task can be canceled\nWhen it is done, this should stop: Tasks canceled before their first turn ends, 1 of 1")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {proposed}, "q0": {"Add task"}}).status)

	// The task has the proposal's id. Its work comes to the user even when the judge passes it.
	worker := begin(t, turns, proposed)
	assert.Equal(t, "Say in the worker rules that a task can be canceled", worker.stdin)
	commit(t, worker.dir, "greet.go", "package greet\n\nconst Greeting = \"Hello!\"\n")
	worker.print <- typed(doneResult)
	next(t, turns).print <- typed(passed)
	waitForCard(t, started, cookie, "Not merged: hq proposed this task itself, so its work merges only with you.")
	assert.Contains(t, page(started, cookie, "/log").body, "<span>proposal</span> <span>by you</span>")
	assert.Empty(t, turns)
}

func TestReviewIsToldHowManyTasksMergedWithNoHelpFromTheUser(t *testing.T) {
	turns := agents(t)
	repo, _ := hub(t)
	started := start(t, t.TempDir(), t.TempDir(), "-evaluate", "0")
	cookie := pair(t, started)
	merged := func(id string) {
		require.Eventually(t, func() bool {
			stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
			return err == nil && strings.Contains(string(stored), "by: orchestrator\nanswer: Accept\n")
		}, patience, tick)
	}
	// One task hq merges with no card at all.
	alone := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, alone)
	commit(t, worker.dir, "greet.go", greetingCode)
	worker.print <- typed(greetingDone)
	next(t, turns).print <- typed(passed)
	merged(alone)
	// One hq merges after the user answered its worker's question.
	helped := assign(t, started, cookie, greeting, repo)
	begin(t, turns, helped).print <- typed(askResult)
	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)
	worker = next(t, turns)
	commit(t, worker.dir, "farewell.go", "package greet\n\nconst Farewell = \"Bye.\"\n")
	worker.print <- typed(greetingDone)
	next(t, turns).print <- typed(passed)
	merged(helped)
	// And one the user canceled.
	canceled := assign(t, started, cookie, greeting, repo)
	worker = begin(t, turns, canceled)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, canceled).status)
	stopped(t, worker)

	require.Equal(t, http.StatusSeeOther, await(t, reviewNow(started, cookie)).status)
	review := next(t, turns)
	assert.Contains(t, review.stdin, "Of the 3 tasks closed since your last review, 1 merged by hq's own rule with no card the user answered.")
	review.print <- typed(`{"report":"One task needed the user's answer.","proposals":[]}`)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/log").body, `<p class="answer">1 of 3 tasks merged with no help from you. One task needed the user&#39;s answer.</p>`)
	}, patience, tick)
	assert.Empty(t, turns)
}

func TestDigestTellsWhatClosedSinceTheLastOne(t *testing.T) {
	turns := agents(t)
	store, home, repo, counted := t.TempDir(), t.TempDir(), repository(t), filepath.Join(t.TempDir(), "read")
	goals(t, repo, counted, "The greeting is in French")
	started := start(t, store, home, "-repo", repo)
	cookie := pair(t, started)
	readings(t, counted, 1)
	_, worker := goalWorker(t, turns)
	commit(t, worker.dir, "greeting.txt", "Bonjour !\n")
	finish(t, started, cookie, worker)
	readings(t, counted, 2)
	canceled := assign(t, started, cookie, greeting, repo)
	worker = begin(t, turns, canceled)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, canceled).status)
	stopped(t, worker)
	require.Equal(t, 0, started.stop())

	// Started past the digest's time with no digest yet, hq tells of what closed, newest first, and the goal it met.
	started = start(t, store, home, "-repo", repo, "-digest", "1ns")
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/log").body, `<p class="answer">2 tasks closed, 1 goal met</p>`)
	}, patience, tick)
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, "<b>hq</b> <span>digest</span>")
	assert.Contains(t, log, "<pre>#2 "+filepath.Base(repo)+" canceled by you: "+greeting+"\n\n"+
		"#1 "+filepath.Base(repo)+" merged on your Accept: The greeting is in French\nGoal met: The greeting is in French</pre>")
	// A long task is told up to its last whole word that fits.
	long := strings.Repeat("Greet each reader in French. ", 12)
	later := assign(t, started, cookie, long, repo)
	worker = begin(t, turns, later)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, later).status)
	stopped(t, worker)
	require.Equal(t, 0, started.stop())
	// The next digest's time is set to now, after the first digest went.
	midnight := time.Date(time.Now().Year(), time.Now().Month(), time.Now().Day(), 0, 0, 0, 0, time.Local)

	started = start(t, store, home, "-repo", repo, "-digest", time.Since(midnight).String())

	// It tells only of what closed since the first.
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/log").body, `<p class="answer">1 task closed</p>`)
	}, patience, tick)
	assert.Contains(t, page(started, cookie, "/log").body, "<pre>#3 "+filepath.Base(repo)+" canceled by you: "+
		strings.Repeat("Greet each reader in French. ", 10)+"Greet…</pre>")
}

func TestDigestTellsOfEachReviewOfHqsWork(t *testing.T) {
	turns := agents(t)
	store, home, repo := t.TempDir(), t.TempDir(), repository(t)
	started, cookie, review := evaluating(t, turns, store, home, repo)
	review.print <- typed(`{"report":"Tasks are canceled before their first turn ends.","proposals":[` +
		`{"text":"Say in the worker rules that a task can be canceled","dir":"` + repo + `"}]}`)
	waitForCard(t, started, cookie, "Say in the worker rules that a task can be canceled")
	require.Equal(t, 0, started.stop())

	started = start(t, store, home, "-evaluate", "0", "-digest", "1ns")

	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/log").body, `<p class="answer">1 task closed, 1 review ran</p>`)
	}, patience, tick)
	assert.Regexp(t, "Review of hq&#39;s work at [0-9]{1,2}:[0-9]{2} [AP]M: 0 of 1 tasks merged with no help from you. Tasks are canceled before their first turn ends.\n"+
		"Tasks proposed: 1.</pre>", page(started, cookie, "/log").body)
}

func TestDigestTellsOfEachLoopThatRan(t *testing.T) {
	_, loops := fakes(t, loopAsk)
	store, home, repo, counted := t.TempDir(), t.TempDir(), repository(t), filepath.Join(t.TempDir(), "read")
	goals(t, repo, counted)
	started := start(t, store, home, "-repo", repo, "-evaluate", "0")
	cookie := pair(t, started)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<b>"+filepath.Base(repo)+"</b> <span>1 goal, 1 met</span>")
	}, patience, tick)
	require.Equal(t, http.StatusSeeOther, await(t, reviewNow(started, cookie)).status)
	for range 3 {
		next(t, loops).print <- typed(`{"text":"","budget":0}`)
	}
	require.Eventually(t, func() bool { return strings.Count(page(started, cookie, "/log").body, "<span>loop</span>") == 3 }, patience, tick)
	require.Equal(t, 0, started.stop())

	started = start(t, store, home, "-repo", repo, "-evaluate", "0", "-digest", "1ns")

	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/log").body, `<p class="answer">3 loops ran</p>`)
	}, patience, tick)
	assert.Regexp(t, filepath.Base(repo)+" at [0-9]{1,2}:[0-9]{2} [AP]M: The security loop found nothing worth a task.", page(started, cookie, "/log").body)
}

func TestNextReviewIsShownWhatEachProposalWasToStop(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir(), "-evaluate", "0")
	cookie := pair(t, started)
	id := assign(t, started, cookie, greeting, repo)
	begin(t, turns, id).print <- ""
	next(t, turns).print <- typed(`{"text":"","dir":""}`)
	waitForCard(t, started, cookie, "exit status 22")
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)
	require.Equal(t, http.StatusSeeOther, await(t, reviewNow(started, cookie)).status)
	next(t, turns).print <- typed(`{"report":"One task, canceled.","proposals":[{"text":"Add a lint step","dir":"` + repo + `","stops":"Work sent back for lint, 1 of 1 tasks"},{"text":"Drop the old script","dir":"` + repo + `","stops":""}]}`)
	lint, old := waitForCard(t, started, cookie, "Add a lint step"), waitForCard(t, started, cookie, "Drop the old script")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {old}, "q0": {"Dismiss"}}).status)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {lint}, "q0": {"Add task"}}).status)
	begin(t, turns, lint)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, lint).status)

	// A tap while the first review still lets go is told one runs, and starts nothing.
	require.Eventually(t, func() bool { return await(t, reviewNow(started, cookie)).location == "/log?reviewed=started" }, patience, tick)
	review := next(t, turns)

	// Each earlier proposal is shown with what it was to stop and how its task stands.
	assert.Contains(t, review.stdin, "- the user answered Add task, in "+repo+": Add a lint step\n  It was to stop: Work sent back for lint, 1 of 1 tasks. Its task closed with cancel by device.\n")
	assert.Contains(t, review.stdin, "- the user answered Dismiss, in "+repo+": Drop the old script\n")
	review.print <- typed(`{"report":"Lint still fails.","proposals":[]}`)
	require.Eventually(t, func() bool { return strings.Contains(page(started, cookie, "/log").body, "Lint still fails.") }, patience, tick)
	assert.Empty(t, turns)
}

func TestProposalIsOnTheQueueAgainAfterARestart(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	store, home := t.TempDir(), t.TempDir()
	started, cookie, review := evaluating(t, turns, store, home, repo)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
	review.print <- typed(`{"report":"Two fixes.","proposals":[{"text":"Add a lint step","dir":"` + repo + `"},{"text":"Drop the old script","dir":"` + repo + `"}]}`)
	for _, proposed := range []string{waitForCard(t, started, cookie, "Add a lint step"), waitForCard(t, started, cookie, "Drop the old script")} {
		recorded(t, filepath.Join(store, "asks", proposed+".md"))
	}
	require.Len(t, device.received(), 2)
	require.Zero(t, started.stop())

	// The device stays paired across the restart, and its devices were told of both cards once.
	again := start(t, store, home, "-evaluate", "0")
	lint, old := waitForCard(t, again, cookie, "Add a lint step"), waitForCard(t, again, cookie, "Drop the old script")
	assert.Len(t, device.received(), 2)

	require.Equal(t, http.StatusSeeOther, tap(again, cookie, url.Values{"id": {old}, "q0": {"Dismiss"}}).status)
	// A task taken beside another open one in its repository runs once the orchestrator has put them in order.
	begin(t, turns, assign(t, again, cookie, "Rename the script", repo))
	require.Equal(t, http.StatusSeeOther, tap(again, cookie, url.Values{"id": {lint}, "q0other": {"Use golangci-lint"}}).status)

	// Words typed on the card are added to the task as changes asked for. A dismissed proposal adds nothing.
	assert.Equal(t, "Add a lint step\n\nChanges you asked for:\nUse golangci-lint", begin(t, turns, lint).stdin)
	_, err := os.Stat(filepath.Join(store, "tasks", old+".md"))
	require.ErrorIs(t, err, os.ErrNotExist)
	assert.Contains(t, page(again, cookie, "/log").body, `<p class="answer">Dismiss</p>`)
	assert.Empty(t, turns)
}

func TestReviewRunsAtTheUsersTap(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	// With the schedule off, the review runs only at a tap.
	started := start(t, t.TempDir(), t.TempDir(), "-evaluate", "0")
	cookie := pair(t, started)
	assert.Contains(t, page(started, cookie, "/log").body, `<button name="review" value="1" class="quiet">Look for improvements now</button>`)
	nothing := await(t, reviewNow(started, cookie))
	assert.Equal(t, http.StatusConflict, nothing.status)
	assert.Contains(t, nothing.body, "no task has closed and no repository with goals has changed since the last review")

	id := assign(t, started, cookie, greeting, repo)
	begin(t, turns, id).print <- ""
	next(t, turns).print <- typed(`{"text":"","dir":""}`)
	waitForCard(t, started, cookie, "exit status 22")
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)

	// The tap is told the review started while its turn still runs.
	sent := await(t, reviewNow(started, cookie))
	require.Equal(t, http.StatusSeeOther, sent.status)
	assert.Contains(t, page(started, cookie, sent.location).body, `<p class="notice" role="status">The review started. Its report shows here in a few minutes.</p>`)
	review := next(t, turns)
	assert.Contains(t, review.stdin, "closed cancel by device")
	assert.True(t, strings.HasSuffix(review.stdin, "\nReview hq's recent work.\n"))
	// A second tap while the first review runs starts no run of its own, and is told one runs.
	busy := await(t, reviewNow(started, cookie))
	require.Equal(t, http.StatusSeeOther, busy.status)
	assert.Contains(t, page(started, cookie, busy.location).body, `<p class="notice" role="status">A review is already running. Its report shows here when it is done.</p>`)
	review.print <- typed(`{"report":"One task, canceled.","proposals":[{"text":"Add a lint step","dir":"` + repo + `"}]}`)
	waitForCard(t, started, cookie, "Add a lint step")

	log := page(started, cookie, "/log").body
	assert.NotContains(t, log, `class="notice"`)
	assert.Contains(t, log, "<b>all repositories</b> <span>review of hq&#39;s work</span> <span>by the orchestrator</span>")
	assert.Contains(t, log, "One task, canceled.")
	// The task it reviewed is not reviewed again, once that review lets go.
	require.Eventually(t, func() bool { return await(t, reviewNow(started, cookie)).status == http.StatusConflict }, patience, tick)
	assert.Empty(t, turns)
}

func TestLoopsReadEachRepositoryWithGoalsAndProposeAnIdeaWithItsBudget(t *testing.T) {
	turns, loops := fakes(t, loopAsk)
	repo, counted := repository(t), filepath.Join(t.TempDir(), "read")
	goals(t, repo, counted)
	written, err := os.ReadFile(filepath.Join(repo, "goals.md"))
	require.NoError(t, err)
	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo, "-evaluate", "0")
	cookie := pair(t, started)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<b>"+filepath.Base(repo)+"</b> <span>1 goal, 1 met</span>")
	}, patience, tick)
	// A tap while the last run still ends is told one runs, and starts nothing.
	starts := func() bool { return await(t, reviewNow(started, cookie)).location == "/log?reviewed=started" }

	// With no task closed, a tap starts only the loops: one for each of design and UX, readable code and security.
	require.Equal(t, http.StatusSeeOther, await(t, reviewNow(started, cookie)).status)
	read := map[string]turn{}
	for range 3 {
		loop := next(t, loops)
		// Each reads its own clone of the repository's latest commit, with tools that only read, no settings, no saved
		// session and a spend of its own.
		for _, flag := range []string{"--model\nclaude-fable-5-2\n", "--safe-mode\n", "--tools\nRead,Grep,Glob\n", "--no-session-persistence\n", "--max-budget-usd\n2.00\n", "Look only for "} {
			assert.Contains(t, loop.flags, flag)
		}
		assert.Contains(t, loop.flags, "Begin text with one short sentence, on a line of its own, that tells the user in plain words")
		assert.NotEqual(t, repo, loop.dir)
		cloned, err := os.ReadFile(filepath.Join(loop.dir, "goals.md"))
		require.NoError(t, err)
		assert.Equal(t, written, cloned)
		assert.True(t, strings.HasPrefix(loop.stdin, "Repository: "+filepath.Base(repo)+"\n\nThe user's principles:\n"))
		assert.Contains(t, loop.stdin, "Ideas proposed in this repository before, newest first, and what came of them:\nnone yet\n")
		for _, looks := range []string{"harder to use for the person at the screen", "harder to read or change", "could be misused or leak"} {
			if strings.Contains(loop.flags, looks) {
				read[looks] = loop
			}
		}
	}
	require.Len(t, read, 3)
	read["harder to use for the person at the screen"].print <- typed(`{"text":"Say on the Tasks page what each button does","budget":3}`)
	read["harder to read or change"].print <- typed(`{"text":"","budget":0}`)
	read["could be misused or leak"].print <- ""

	// The idea is a card for the user to add, with the budget its loop recommends.
	proposed := waitForCard(t, started, cookie, "Say on the Tasks page what each button does")
	queue := page(started, cookie, "/").body
	assert.Contains(t, queue, "<legend>Add this task? Or type changes to it, and it is added with them.</legend>")
	assert.Contains(t, queue, `<p class="about">If you add it, it may use 3 points.</p>`)
	require.Eventually(t, func() bool { return strings.Count(page(started, cookie, "/log").body, "<span>loop</span>") == 3 }, patience, tick)
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, `<p class="answer">The design and UX loop proposed a task.</p>`)
	assert.Contains(t, log, `<p class="answer">The readable code loop found nothing worth a task.</p>`)
	assert.Contains(t, log, `<p class="answer">The security loop did not run. Its next run reads the same commit.</p>`)
	// A loop's line in the Log says what it read in words. The commit is under it.
	assert.Contains(t, log, `<p class="about">Read the latest commit of the branch.</p>`)
	assert.Contains(t, log, `<p class="about">Tried to read the latest commit of the branch.</p>`)
	assert.Contains(t, log, ".\n\nWhat went wrong: ")

	// Only the loop that did not run reads the same commit again.
	require.Eventually(t, starts, patience, tick)
	again := next(t, loops)
	assert.Contains(t, again.flags, "could be misused or leak")
	again.print <- typed(`{"text":"","budget":0}`)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/log").body, `<p class="answer">The security loop found nothing worth a task.</p>`)
	}, patience, tick)
	assert.Empty(t, loops)

	// A commit each loop has read is not read again, so a tap with nothing new runs nothing.
	require.Eventually(t, func() bool { return await(t, reviewNow(started, cookie)).status == http.StatusConflict }, patience, tick)
	nothing := await(t, reviewNow(started, cookie))
	assert.Contains(t, nothing.body, "no task has closed and no repository with goals has changed since the last review")
	assert.Empty(t, loops)

	// A new commit is read again, and each loop is shown the idea already proposed there.
	commit(t, repo, "README.md", "Greets the user.\n")
	require.Eventually(t, starts, patience, tick)
	for range 3 {
		loop := next(t, loops)
		assert.Contains(t, loop.stdin, "- not answered yet, in "+repo+": Say on the Tasks page what each button does\n")
		loop.print <- typed(`{"text":"","budget":0}`)
	}

	// The task added from the card keeps that budget.
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {proposed}, "q0": {"Add task"}}).status)
	worker := begin(t, turns, proposed)
	assert.Equal(t, "Say on the Tasks page what each button does", worker.stdin)
	assert.Contains(t, page(started, cookie, "/tasks").body, "used 0 of 3 points")
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, proposed).status)
	stopped(t, worker)
	assert.Empty(t, turns)
}

func TestLoopsLookOnlyAtTheFolderWhoseGoalsAreWorked(t *testing.T) {
	_, loops := fakes(t, loopAsk)
	counted := filepath.Join(t.TempDir(), "read")
	bank(t, counted)
	started := start(t, t.TempDir(), t.TempDir(), "-evaluate", "0")
	cookie := pair(t, started)
	require.Equal(t, http.StatusSeeOther, pursue(started, "Cookie", cookie, "acme/bank/apps/wallet").status)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<b>bank/apps/wallet</b> <span>1 goal, 1 met</span>")
	}, patience, tick)

	require.Equal(t, http.StatusSeeOther, await(t, reviewNow(started, cookie)).status)

	// Each loop is told that only the wallet's folder is worked, and where its goals are.
	for range 3 {
		loop := next(t, loops)
		assert.True(t, strings.HasPrefix(loop.stdin, "Repository: bank, only the project in its folder apps/wallet, "+
			"whose goals are in apps/wallet/goals.md\n\nThe user's principles:\n"))
		loop.print <- typed(`{"text":"","budget":0}`)
	}
	require.Eventually(t, func() bool { return strings.Count(page(started, cookie, "/log").body, "<span>loop</span>") == 3 }, patience, tick)
}

func TestLoopsEachReadTheBranchOfARepositoryOnGitHubAsItIsThere(t *testing.T) {
	_, loops := fakes(t, loopAsk)
	repo, bare := hub(t)
	counted, elsewhere := filepath.Join(t.TempDir(), "read"), t.TempDir()
	goals(t, repo, counted)
	require.NoError(t, exec.Command("git", "-C", repo, "push", "-q", "origin", "main").Run())
	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo, "-evaluate", "0")
	cookie := pair(t, started)
	readings(t, counted, 1)
	// The branch moves on GitHub after hq last fetched it.
	require.NoError(t, exec.Command("git", "clone", "-q", "-b", "main", bare, elsewhere).Run())
	commit(t, elsewhere, "README.md", "Greets the user.\n")
	require.NoError(t, exec.Command("git", "-C", elsewhere, "push", "-q", "origin", "main").Run())

	require.Eventually(t, func() bool { return await(t, reviewNow(started, cookie)).status == http.StatusSeeOther }, patience, tick)

	// Every loop reads the branch as it is there now.
	for range 3 {
		loop := next(t, loops)
		assert.FileExists(t, filepath.Join(loop.dir, "README.md"))
		loop.print <- typed(`{"text":"","budget":0}`)
	}
	require.Eventually(t, func() bool { return strings.Count(page(started, cookie, "/log").body, "<span>loop</span>") == 3 }, patience, tick)
}

func TestLoopsWhoseBranchCannotBeFetched(t *testing.T) {
	for _, test := range []struct {
		name string
		// failure is what git prints when a fetch of origin fails, and once whether only the first fetch fails.
		failure string
		once    bool
		logged  string
	}{
		// Git moves a ref only from the value it read, which an overlapping fetch in the same repository may have moved.
		{"a fetch another fetch raced is tried again", "error: cannot lock ref 'refs/remotes/origin/main': is at 3c5faa5 but expected c9b34e6", true, "found nothing worth a task."},
		{"a fetch GitHub refuses is logged", "fatal: unable to access 'https://github.com/acme/greet.git/': The requested URL returned error: 403", false, "did not run, as its branch could not be read. Its next run reads it again."},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, loops := fakes(t, loopAsk)
			repo, _ := hub(t)
			counted := filepath.Join(t.TempDir(), "read")
			goals(t, repo, counted)
			require.NoError(t, exec.Command("git", "-C", repo, "push", "-q", "origin", "main").Run())
			real, err := exec.LookPath("git")
			require.NoError(t, err)
			bin, armed, failed := t.TempDir(), filepath.Join(t.TempDir(), "armed"), filepath.Join(t.TempDir(), "failed")
			again := ""
			if test.once {
				again = ` && [ ! -f "` + failed + `" ]`
			}
			require.NoError(t, os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\n"+
				`case " $* " in *" fetch -q origin "*) if [ -f "`+armed+`" ]`+again+`; then touch "`+failed+`"; echo "`+test.failure+`" >&2; exit 1; fi ;; esac`+"\n"+
				`exec "`+real+`" "$@"`+"\n"), 0o700))
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			started := start(t, t.TempDir(), t.TempDir(), "-repo", repo, "-evaluate", "0")
			cookie := pair(t, started)
			require.Eventually(t, func() bool {
				return strings.Contains(page(started, cookie, "/tasks").body, "<span>1 goal, 1 met</span>")
			}, patience, tick)
			require.NoError(t, os.WriteFile(armed, nil, 0o600))

			// The loops run once, as at the daily review, which comes again only the next day.
			require.Equal(t, "/log?reviewed=started", await(t, reviewNow(started, cookie)).location)

			if test.once {
				for range 3 {
					next(t, loops).print <- typed(`{"text":"","budget":0}`)
				}
			}
			require.Eventually(t, func() bool { return strings.Count(page(started, cookie, "/log").body, "<span>loop</span>") == 3 }, patience, tick)
			log := page(started, cookie, "/log").body
			for _, loop := range []string{"design and UX", "readable code", "security"} {
				assert.Contains(t, log, `<p class="answer">The `+loop+` loop `+test.logged+`</p>`)
			}
			assert.FileExists(t, failed)
			assert.Empty(t, loops)
		})
	}
}

func TestLoopsLeaveARepositoryWhoseShareIsUsedUp(t *testing.T) {
	turns, loops := fakes(t, loopAsk)
	repo, counted, week := repository(t), filepath.Join(t.TempDir(), "read"), time.Now().Add(72*time.Hour).Truncate(time.Second).UTC()
	goals(t, repo, counted)
	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo, "-evaluate", "0")
	cookie := pair(t, started)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<b>"+filepath.Base(repo)+"</b> <span>1 goal, 1 met</span>")
	}, patience, tick)
	// A task there uses 6 points of the week, and stays open on its question.
	id := assign(t, started, cookie, greetingTask, repo)
	begin(t, turns, id).print <- limits(0.1, week) + "\n" + limits(0.16, week) + "\n" + costing(greetingAsk, "3")
	waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, repo, "", "5").status)

	nothing := await(t, reviewNow(started, cookie))
	assert.Equal(t, http.StatusConflict, nothing.status)
	assert.Empty(t, loops)

	// Raised, the share lets the loops read it.
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, repo, "5", "20").status)
	require.Equal(t, "/log?reviewed=started", await(t, reviewNow(started, cookie)).location)
	for range 3 {
		next(t, loops).print <- typed(`{"text":"","budget":0}`)
	}
	assert.Empty(t, turns)
}

func TestReviewThatFailsIsLoggedAndItsTasksAreReviewedNextTime(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started, cookie, review := evaluating(t, turns, t.TempDir(), t.TempDir(), repo)

	review.print <- ""

	again := next(t, turns)
	assert.Contains(t, again.stdin, "Your last report: none, this is the first review.")
	assert.Contains(t, again.stdin, "closed cancel by device")
	assert.Contains(t, page(started, cookie, "/log").body, "<span>review of hq&#39;s work</span> <span>by the orchestrator</span> <span>a tool failed</span>")
	// It says what comes next. What failed is inside the entry.
	failed := page(started, cookie, "/log").body
	assert.Contains(t, failed, `<p class="answer">The review did not run. The next review reads these tasks too.</p>`)
	assert.Contains(t, failed, `<p class="about">Tried to review each task closed since the last review, 1 in all.</p>`)
	assert.Contains(t, failed, "\n\nWhat went wrong: claude: exit status 22")
	again.print <- typed(`{"report":"Nothing recurs.","proposals":[]}`)

	// Once a review has run, the next one waits for a task to close after it.
	require.Eventually(t, func() bool { return strings.Contains(page(started, cookie, "/log").body, "Nothing recurs.") }, patience, tick)
	assert.Empty(t, turns)
}

func TestReviewChecksEachProposalThatHasWaitedMoreThanThreeDays(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	store := t.TempDir()
	lint := waited(t, store, repo, "Add a lint step", "Work sent back for lint, 3 of 10 tasks", 5)
	script := waited(t, store, repo, "Drop the old script", "Tasks that ran the old script, 2 of 10", 5)
	flaky := waited(t, store, repo, "Fix the flaky test", "Work sent back for a flaky test, 2 of 10", 4)
	unnamed := waited(t, store, repo, "Pin the linter", "Lint versions differ, 2 of 10", 4)
	recent := waited(t, store, repo, "Cache the modules", "Slow builds, 2 of 10", 1)
	commit(t, repo, "script.sh", "")
	started, cookie, review := evaluating(t, turns, store, t.TempDir(), repo)

	// Each proposal that has waited more than three days is shown with the tasks closed and the commits made since.
	made, today := time.Now().UTC().AddDate(0, 0, -5).Format(time.DateOnly), time.Now().UTC().Format(time.DateOnly)
	assert.Contains(t, review.stdin, "\nProposals that have waited on the user more than three days:\n")
	assert.Contains(t, review.stdin, "- id "+lint+", in "+repo+", made "+made+": Add a lint step\n"+
		"  It was to stop: Work sent back for lint, 3 of 10 tasks\n  Tasks closed in its directory since:\n"+
		"  - closed cancel by device on "+today+": "+greeting+"\n"+
		"  Commits on its branch since, newest first:\n  - script.sh\n  - start\n")
	for _, id := range []string{script, flaky, unnamed} {
		assert.Contains(t, review.stdin, "- id "+id+", in "+repo)
	}
	assert.NotContains(t, review.stdin, "- id "+recent)
	review.print <- typed(`{"report":"Lint still fails.","proposals":[],"contradicted":[],"stale":[` +
		`{"id":"` + lint + `","verdict":"happens","stops":"Work sent back for lint, 5 of 12 tasks","why":"Still sent back."},` +
		`{"id":"` + script + `","verdict":"fixed","stops":"","why":"The commit script.sh replaced it."},` +
		`{"id":"` + flaky + `","verdict":"unknown","stops":"","why":"No task since ran the test."}]}`)
	require.Eventually(t, func() bool { return strings.Contains(page(started, cookie, "/log").body, "Lint still fails.") }, patience, tick)

	// A problem that still happens gets the new counts, a fixed one is withdrawn, and one the review cannot settle stays.
	queue := page(started, cookie, "/").body
	assert.NotEmpty(t, card(queue, "Work sent back for lint, 5 of 12 tasks"))
	assert.NotContains(t, queue, "3 of 10 tasks")
	assert.Empty(t, card(queue, "Drop the old script"))
	assert.NotEmpty(t, card(queue, "Cache the modules"))
	for _, why := range []string{"No task since ran the test.", "The review did not say."} {
		assert.Contains(t, queue, `<p class="about">Not verified: the last review could not tell whether this still happens. `+why+`</p>`)
	}
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, `<p class="answer">Withdrawn: The commit script.sh replaced it.</p>`)
	// The Log names each proposal's repository, as every page does, and no folder.
	assert.Contains(t, log, "Withdrawn, in "+filepath.Base(repo)+": Drop the old script\nThe commit script.sh replaced it.")
	assert.Contains(t, log, "Still happens, in "+filepath.Base(repo)+": Add a lint step\nNow: Work sent back for lint, 5 of 12 tasks")
	assert.Contains(t, log, "Not verified, in "+filepath.Base(repo)+": Fix the flaky test\nNo task since ran the test.")
	assert.Empty(t, turns)
}

func TestReviewProposesToCloseAnOpenTaskALaterDecisionGoesAgainst(t *testing.T) {
	for _, test := range []struct {
		name   string
		answer string
		closed bool
	}{
		{"Close", "Close task", true},
		{"Keep", "Keep it", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			repo := repository(t)
			today := time.Now().UTC().Format(time.DateOnly)
			commit(t, repo, "PLAN.md", "# Plan\n\n## Decided by Tyler\n\n2020-01-02:\n\n- Keep secrets out of logs.\n\n"+
				today+":\n\n- \"Secrets go through Bitwarden.\"\n  Nothing is encrypted into git.\n\n## Next\n\n- Not a decision.\n")
			store := t.TempDir()
			started := start(t, store, t.TempDir(), "-evaluate", "0")
			cookie := pair(t, started)
			done := assign(t, started, cookie, greeting, repo)
			begin(t, turns, done).print <- ""
			next(t, turns).print <- typed(`{"text":"","dir":""}`)
			waitForCard(t, started, cookie, "exit status 22")
			require.Equal(t, http.StatusSeeOther, cancel(started, cookie, done).status)
			secrets := assign(t, started, cookie, "Encrypt the secrets into git with SOPS", repo)
			begin(t, turns, secrets).print <- typed(`{"status":"needs_decision","report":"Which key should SOPS use?","options":["age","gpg"]}`)
			waitForCard(t, started, cookie, "Which key should SOPS use?")

			require.Equal(t, http.StatusSeeOther, await(t, reviewNow(started, cookie)).status)
			review := next(t, turns)
			// Each open task is shown with the decisions made on or after the day it was added, and no others.
			assert.Contains(t, review.stdin, "\nOpen tasks, each with the decisions made since it was added:\n- task "+secrets+
				", in "+filepath.Base(repo)+", added "+today+": Encrypt the secrets into git with SOPS\n  1. "+today+
				": \"Secrets go through Bitwarden.\" Nothing is encrypted into git.\n")
			assert.NotContains(t, review.stdin, "Keep secrets out of logs.")
			assert.NotContains(t, review.stdin, "Not a decision.")
			// A decision the task was not shown, a closed task and a task named twice get no card of their own.
			review.print <- typed(`{"report":"One task goes against a decision.","proposals":[],"stale":[],"contradicted":[` +
				`{"task":"` + secrets + `","decision":2,"why":"No such decision."},` +
				`{"task":"` + done + `","decision":1,"why":"It is closed."},` +
				`{"task":"` + secrets + `","decision":1,"why":"Secrets now go through Bitwarden, not git."},` +
				`{"task":"` + secrets + `","decision":1,"why":"Again."}]}`)

			// The card names the task by its number and shows its text once, folded under the number.
			closing := waitForCard(t, started, cookie, "Secrets now go through Bitwarden, not git.",
				`<header data-kind="close"><span>#2</span> <b>`,
				`<details class="task"><summary>Task: Encrypt the secrets into git with SOPS</summary></details>`)
			queue := page(started, cookie, "/").body
			assert.Equal(t, 1, strings.Count(queue, `<header data-kind="close">`))
			assert.Equal(t, 1, strings.Count(queue, "Encrypt the secrets into git with SOPS"))
			assert.Contains(t, queue, "<legend>Close this task, or keep it? Words you type keep it.</legend>")
			assert.Contains(t, queue, `<button name="q0" value="Close task" class="recommended">Close task <em>Recommended</em><small>Ends the task. Its other cards go with it.</small></button>`)
			assert.Contains(t, queue, `<button name="q0" value="Keep it">Keep it<small>Keeps the task. Its other cards come back.</small></button>`)
			// The task's own question is hidden until the user answers the card that proposes to close it.
			assert.Empty(t, card(queue, "Which key should SOPS use?"))
			// The card leads with the decision's day, and the Log names the repository and that day in words.
			day := time.Now().UTC().Format("Jan 2")
			assert.Contains(t, queue, `<p class="lead">Your decision of `+day+` goes against this task.</p>`)
			logged := page(started, cookie, "/log").body
			assert.Contains(t, logged, "Proposed to close, in "+filepath.Base(repo)+
				": Encrypt the secrets into git with SOPS\nIt goes against the decision of "+day+":")
			// The card is in the Log only once it is answered.
			assert.NotContains(t, logged, `<header data-kind="close">`)

			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {closing}, "q0": {test.answer}}).status)
			require.Eventually(t, func() bool {
				stored, err := os.ReadFile(filepath.Join(store, "tasks", secrets+".md"))
				return err == nil && strings.Contains(string(stored), "answer: cancel") == test.closed &&
					(card(page(started, cookie, "/").body, "Which key should SOPS use?") == "") == test.closed
			}, patience, tick)
			assert.Contains(t, page(started, cookie, "/log").body, `<header data-kind="close"><b>`+filepath.Base(repo)+`</b> <span>closing a task</span>`)
			assert.Empty(t, turns)
		})
	}
}

func TestEachGoalThatIsNotMetBecomesATask(t *testing.T) {
	turns := agents(t)
	repo, counted := repository(t), filepath.Join(t.TempDir(), "read")
	commit(t, repo, "README.md", "Greets the user.\n")
	goals(t, repo, counted, "The repository has a README\nCheck: `test -f README.md`", greetingGoal)

	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo)

	// The goals are read as hq starts. One whose check passes is met. One whose check fails is a task, in its words.
	readings(t, counted, 1)
	_, worker := goalWorker(t, turns)
	assert.Equal(t, greetingGoal, worker.stdin)
	tasks := page(started, pair(t, started), "/tasks").body
	assert.Equal(t, 1, strings.Count(tasks, "<b>"+filepath.Base(repo)+"</b> <span>working</span>"))
	assert.Empty(t, turns)
}

func TestGoalsCheckRunsWithoutTheGitHubToken(t *testing.T) {
	turns := agents(t)
	repo, counted, seen := repository(t), filepath.Join(t.TempDir(), "read"), filepath.Join(t.TempDir(), "tokens")
	goals(t, repo, counted, "Checks see no token\nCheck: `echo \"$GH_TOKEN$GITHUB_TOKEN$GH_ENTERPRISE_TOKEN$GITHUB_ENTERPRISE_TOKEN\" > "+seen+"`")
	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo)
	cookie := pair(t, started)
	readings(t, counted, 1)
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"} {
		t.Setenv(name, "secret")
	}
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")

	finish(t, started, cookie, worker)

	// Work that merges has the goals read again, now that hq's own environment holds the token.
	readings(t, counted, 2)
	tokens, err := os.ReadFile(seen)
	require.NoError(t, err)
	assert.Equal(t, "\n", string(tokens))
}

func TestGoalIsWorkedOnUntilItsCheckPasses(t *testing.T) {
	turns := agents(t)
	repo, counted := repository(t), filepath.Join(t.TempDir(), "read")
	goals(t, repo, counted, greetingGoal)
	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo)
	cookie := pair(t, started)
	readings(t, counted, 1)
	first, worker := goalWorker(t, turns)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")

	finish(t, started, cookie, worker)

	// The work merged and the check still fails, so the goal is a task again, in the same words.
	readings(t, counted, 2)
	second, worker := goalWorker(t, turns)
	assert.NotEqual(t, first, second)
	assert.Equal(t, greetingGoal, worker.stdin)
	commit(t, worker.dir, "greet.go", greetingCode)

	finish(t, started, cookie, worker)

	// Now the check passes: the goal is met, and no task is added for it.
	readings(t, counted, 3)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, `<p class="answer">The greeting ends with an exclamation mark</p>
    <header data-state="met"><span>#2</span> <span>met</span></header>`)
	}, patience, tick)
	tasks := page(started, cookie, "/tasks").body
	assert.Contains(t, tasks, "No open tasks.")
	assert.Equal(t, 2, strings.Count(tasks, "<span>merged "))
	assert.Empty(t, turns)
}

func TestGoalsOpenTaskClosesOnceTheGoalIsMet(t *testing.T) {
	for _, test := range []struct {
		name string
		// read is the orchestrator's read of the goal's task, before its worker starts.
		read string
	}{
		{"WaitingOnAQuestion", `{"questions":[{"question":"Which mark should the greeting end with?",` +
			`"options":["Exclamation mark","Period"],"quote":"","why":"","important":true}]}`},
		{"WorkerStarted", `{"questions":[]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns, checks := readers(t)
			repo, counted := repository(t), filepath.Join(t.TempDir(), "read")
			goals(t, repo, counted, greetingGoal)
			started := start(t, t.TempDir(), t.TempDir(), "-repo", repo)
			cookie := pair(t, started)
			readings(t, counted, 1)
			next(t, checks).print <- typed(test.read)
			var running *turn
			if test.read == `{"questions":[]}` {
				_, worker := goalWorker(t, turns)
				running = &worker
			} else {
				waitForCard(t, started, cookie, "Which mark should the greeting end with?")
			}
			// Other work meets the goal while its task is open.
			id := assign(t, started, cookie, greetingTask, repo)
			next(t, checks).print <- typed(`{"questions":[]}`)
			worker := begin(t, turns, id)
			commit(t, worker.dir, "greet.go", greetingCode)

			finish(t, started, cookie, worker)

			// The merge has the goals read again, and the check passes: the goal's task closes, its worker stopped and its
			// card gone. No task is added for the goal.
			readings(t, counted, 2)
			require.Eventually(t, func() bool {
				return strings.Contains(page(started, cookie, "/tasks").body, `<p class="answer">The greeting ends with an exclamation mark</p>
    <header data-state="met"><span>#1</span> <span>met</span></header>`)
			}, patience, tick)
			if running != nil {
				stopped(t, *running)
			}
			assert.NotContains(t, page(started, cookie, "/").body, "Which mark should the greeting end with?")
			assert.Empty(t, checks)
			assert.Empty(t, turns)
		})
	}
}

func TestGoalsTaskWithAPullRequestClosesItOnceTheGoalIsMet(t *testing.T) {
	for _, test := range []struct {
		name string
		// merged is whether the goal's own pull request merged on GitHub before hq could close it.
		merged bool
		// answer is how the goal's task closed, as the Tasks page shows it.
		answer string
	}{
		{"StillOpen", false, "closed by hq, as other work met its goal"},
		// A merged pull request cannot be closed, so its task is left to close as merged.
		{"MergedMeanwhile", true, "merged on GitHub"},
	} {
		t.Run(test.name, func(t *testing.T) {
			identity(t)
			turns, checks := readers(t)
			repo, counted := repository(t), filepath.Join(t.TempDir(), "read")
			goals(t, repo, counted, greetingGoal)
			bare := origin(t, repo, "git@github.com:acme/greet.git")
			home := t.TempDir()
			started := start(t, t.TempDir(), home, "-repo", repo)
			cookie := pair(t, started)
			readings(t, counted, 1)
			next(t, checks).print <- typed(`{"questions":[]}`)
			goal, worker := goalWorker(t, turns)
			commit(t, worker.dir, "greeting.txt", "Hello!\n")
			worker.print <- typed(greetingDone)
			waitForCard(t, started, cookie, "<b>acme/greet</b>")
			if test.merged {
				require.NoError(t, os.WriteFile(filepath.Join(bare, "gh.state."+goal), []byte("MERGED "+pullRequest+"\n"), 0o600))
			}
			// A push to GitHub meets the goal while the goal's work waits on its review, and other work then merges.
			met := ahead(t, bare)("greet.go", greetingCode)
			require.NoError(t, exec.Command("git", "--git-dir="+bare, "update-ref", "refs/heads/main", met).Run())
			id := assign(t, started, cookie, "Add a farewell", repo)
			next(t, checks).print <- typed(`{"questions":[]}`)
			other := begin(t, turns, id)
			commit(t, other.dir, "farewell.txt", "Goodbye!\n")
			other.print <- typed(`{"status":"done","report":"Added the farewell.","options":[]}`)
			review := waitForCard(t, started, cookie, "Added the farewell.")
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Accept"}}).status)

			// The merge has the goals read again, and the check passes: hq closes the goal's pull request, then its task.
			readings(t, counted, 2)
			require.Eventually(t, func() bool {
				return strings.Contains(calls(t, bare), "pr close 1 --repo acme/greet\n")
			}, patience, tick)
			assert.Equal(t, http.StatusNoContent, deliver(started, "pull_request", fmt.Sprintf(pullClosed, "closed"), signing(t, home)).status)
			closed := regexp.MustCompile(`<header data-state="closed"><span>#1</span> <b>acme/greet</b>[^\n]* <span>` + regexp.QuoteMeta(test.answer) + `</span> <time>`)
			require.Eventually(t, func() bool {
				return closed.MatchString(page(started, cookie, "/tasks").body)
			}, patience, tick)
			assert.NotContains(t, page(started, cookie, "/").body, "<article ")
			assert.Empty(t, checks)
			assert.Empty(t, turns)
		})
	}
}

func TestGoalWhoseCheckCannotRunIsWorkedOn(t *testing.T) {
	agents(t)
	store, repo := t.TempDir(), repository(t)
	goals(t, repo, filepath.Join(t.TempDir(), "read"), greetingGoal)
	// A file where the checks' clones go keeps any check from running.
	require.NoError(t, os.WriteFile(filepath.Join(store, "work"), nil, 0o600))

	started := start(t, store, t.TempDir(), "-repo", repo)
	cookie := pair(t, started)

	// Neither goal is met, so each has a task, as a goal whose check fails does.
	worked := func(heading string) *regexp.Regexp {
		return regexp.MustCompile(`<p class="answer">` + heading + `</p>\s*<header data-state="[a-z]+"><span>#[12]</span>`)
	}
	require.Eventually(t, func() bool {
		tasks := page(started, cookie, "/tasks").body
		return worked("The greeting ends with an exclamation mark").MatchString(tasks) &&
			worked("Each reading is counted").MatchString(tasks)
	}, patience, tick)
	assert.Contains(t, page(started, cookie, "/tasks").body, "<b>"+filepath.Base(repo)+"</b> <span>2 goals</span>")
}

func TestGoalWithoutACheckIsMetOnceItsWorkMerges(t *testing.T) {
	turns := agents(t)
	repo, counted := repository(t), filepath.Join(t.TempDir(), "read")
	const french = "The greeting is in French\n\nThe user speaks French."
	goals(t, repo, counted, french)
	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo)
	cookie := pair(t, started)
	readings(t, counted, 1)
	_, worker := goalWorker(t, turns)
	assert.Equal(t, french, worker.stdin)
	commit(t, worker.dir, "greeting.txt", "Bonjour !\n")

	finish(t, started, cookie, worker)

	readings(t, counted, 2)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, `<p class="answer">The greeting is in French</p>
    <header data-state="met"><span>#1</span> <span>met</span></header>`)
	}, patience, tick)
	assert.Contains(t, page(started, cookie, "/tasks").body, "No open tasks.")
	assert.Empty(t, turns)
}

func TestCanceledGoalIsLeftUntilItsWordsChange(t *testing.T) {
	turns := agents(t)
	store, home, repo, counted := t.TempDir(), t.TempDir(), repository(t), filepath.Join(t.TempDir(), "read")
	goals(t, repo, counted, greetingGoal)
	started := start(t, store, home, "-repo", repo)
	cookie := pair(t, started)
	readings(t, counted, 1)
	id, worker := goalWorker(t, turns)

	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, id).status)

	stopped(t, worker)
	require.Equal(t, 0, started.stop())
	restarted := start(t, store, home, "-repo", repo)
	readings(t, counted, 2)
	assert.Contains(t, page(restarted, cookie, "/tasks").body, "No open tasks.")
	require.Equal(t, 0, restarted.stop())
	// Goals in other words are another goal.
	changed := strings.Replace(greetingGoal, "welcome", "at home", 1)
	goals(t, repo, counted, changed)
	start(t, store, home, "-repo", repo)
	readings(t, counted, 3)
	_, worker = goalWorker(t, turns)
	assert.Equal(t, changed, worker.stdin)
}

func TestGoalsOfARepositoryOnGitHubAreReadFromItsBranchThere(t *testing.T) {
	turns := agents(t)
	repo, bare := hub(t)
	counted, elsewhere := filepath.Join(t.TempDir(), "read"), t.TempDir()
	// The goals reach GitHub from another clone: the checkout hq is started with has none.
	require.NoError(t, exec.Command("git", "clone", "-q", "-b", "main", bare, elsewhere).Run())
	goals(t, elsewhere, counted, greetingGoal)
	require.NoError(t, exec.Command("git", "-C", elsewhere, "push", "-q", "origin", "main").Run())

	start(t, t.TempDir(), t.TempDir(), "-repo", repo)

	readings(t, counted, 1)
	_, worker := goalWorker(t, turns)
	assert.Equal(t, greetingGoal, worker.stdin)
}

func TestGoalsOfAFolderOfAGitHubRepositoryAreWorkedWithNoTask(t *testing.T) {
	turns := agents(t)
	counted := filepath.Join(t.TempDir(), "read")
	bank(t, counted, "The wallet has a README\nCheck: `test -f README.md`", greetingGoal)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	// The Tasks page sends the form with its task left empty, as a phone does.
	tab := browser(t, started, cookie)
	limited, stop := context.WithTimeout(tab, patience)
	defer stop()
	require.NoError(t, chromedp.Do(limited, chromedp.Navigate(started.url+"/tasks"),
		chromedp.SendKeys(chromedp.CSS(`input[name=dir]`), "acme/bank/apps/wallet"),
		chromedp.Click(chromedp.CSS(`form:has(textarea[name=text]) button`))))

	// Only the wallet's goals are read, and each check runs in its folder: the README is found there, so that goal is
	// met. The other goal is a task whose text says where it is written. The bank's own goal at the root is no task.
	readings(t, counted, 1)
	_, worker := goalWorker(t, turns)
	assert.Equal(t, greetingGoal+"\n\nFrom apps/wallet/goals.md. Its check runs in apps/wallet.", worker.stdin)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<b>bank/apps/wallet</b> <span>3 goals, 2 met</span>")
	}, patience, tick)
	// The Log keeps the start, in words, and not the folder hq keeps it by.
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, `<p class="answer">Started</p>`+"\n"+`      <p class="about">hq works toward the goals in acme/bank/apps/wallet/goals.md.</p>`)
	assert.NotContains(t, log, `<p class="answer">apps/wallet</p>`)
	assert.Empty(t, turns)
}

func TestGoalsStartedWithNoTaskAreReadAgainAtTheNextStart(t *testing.T) {
	turns := agents(t)
	store, home, counted := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "read")
	bank(t, counted)
	started := start(t, store, home)
	cookie := pair(t, started)
	require.Equal(t, http.StatusSeeOther, pursue(started, "Cookie", cookie, "acme/bank/apps/wallet").status)
	readings(t, counted, 1)
	require.Equal(t, 0, started.stop())

	// No task holds the repository, and still hq reads its goals as it starts, from the folder the form named.
	restarted := start(t, store, home)
	readings(t, counted, 2)
	require.Eventually(t, func() bool {
		return strings.Contains(page(restarted, cookie, "/tasks").body, "<b>bank/apps/wallet</b> <span>1 goal, 1 met</span>")
	}, patience, tick)
	assert.Empty(t, turns)
}

func TestGoalsNextTaskKeepsItsBudget(t *testing.T) {
	turns, checks := readers(t)
	repo, counted := repository(t), filepath.Join(t.TempDir(), "read")
	week := time.Now().Add(72 * time.Hour).Truncate(time.Second).UTC()
	goals(t, repo, counted, greetingGoal)
	started := start(t, t.TempDir(), t.TempDir(), "-repo", repo)
	cookie := pair(t, started)
	readings(t, counted, 1)
	next(t, checks).print <- typed(`{"questions":[],"budget":6}`)
	_, worker := goalWorker(t, turns)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")
	// The first try uses 2 points, at a dollar.
	worker.print <- limits(0.2, week) + "\n" + limits(0.22, week) + "\n" + costing(doneResult, "1")
	review := waitForCard(t, started, cookie, "go test passes")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Accept"}}).status)

	// The check still fails, so the goal is a task again. It is read again, and keeps the goal's budget and what it used.
	readings(t, counted, 2)
	next(t, checks).print <- typed(`{"questions":[],"budget":50}`)

	goalWorker(t, turns)
	// The closed task, the open one and their goal each show it.
	assert.Equal(t, 3, strings.Count(page(started, cookie, "/tasks").body, "<span>used 2 of 6 points</span>"))
}

// waited stores a proposal an earlier review made the given days ago, which still waits on the user.
func waited(t *testing.T, store, dir, text, stops string, days int) string {
	t.Helper()
	id := uuid.New().String()
	require.NoError(t, os.MkdirAll(filepath.Join(store, "asks"), 0o700))
	made := time.Now().UTC().AddDate(0, 0, -days).Format(time.RFC3339)
	stored := "---\nid: " + id + "\nkind: proposal\nsession: evaluation-earlier\ndir: " + dir + "\ncreated: " + made +
		"\nby: orchestrator\nstops: " + stops + "\n---\n\n" + text + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(store, "asks", id+".md"), []byte(stored), 0o600))
	return id
}

// finish has the worker report its work done, and the user accept it from the review card.
func finish(t *testing.T, started site, cookie string, worker turn) {
	t.Helper()
	worker.print <- typed(doneResult)
	review := waitForCard(t, started, cookie, "go test passes")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Accept"}}).status)
}

// pursue sends the Tasks page's form with no task, naming a repository in the box beside the list.
func pursue(started site, header, value, named string) reply {
	form := url.Values{"id": {uuid.New().String()}, "text": {""}, "dir": {"(another)"}, "otherdir": {named}}
	return request(context.Background(), http.MethodPost, started.url+"/tasks", header, value, form.Encode())
}
