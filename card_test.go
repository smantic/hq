package hq_test

import (
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// scribes is agents for a test about a card's summary: the runs that summarize a card arrive on their own channel.
func scribes(t *testing.T) (<-chan turn, <-chan turn) {
	t.Helper()
	return fakes(t, summaryAsk)
}

// advisers is agents for a test about the orchestrator answering a worker's question: the runs that answer one arrive
// on their own channel. Elsewhere such a run leaves the question to the user.
func advisers(t *testing.T) (<-chan turn, <-chan turn) {
	t.Helper()
	return fakes(t, answerAsk)
}

func TestRetryOnAReviewHasTheOrchestratorCheckTheWorkAgain(t *testing.T) {
	turns := agents(t)
	repo, _ := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greet.go", greetingCode)
	worker.print <- typed(greetingDone)
	next(t, turns).print <- ""
	next(t, turns).print <- typed(`{"text":"","dir":""}`)
	review := waitForCard(t, started, cookie, "Not merged: the judge did not answer")
	assert.Contains(t, page(started, cookie, "/").body,
		`<button name="q0" value="Retry">Retry<small>Checks the work again, as when its worker reported it.</small></button>`)

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Retry"}}).status)

	// The judge runs again on the same work, and the worker is not resumed.
	judge := next(t, turns)
	assert.Contains(t, judge.stdin, "diff --git a/greet.go b/greet.go\n")
	judge.print <- typed(passed)
	require.Eventually(t, func() bool {
		stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
		return err == nil && strings.Contains(string(stored), "by: orchestrator\nanswer: Accept\n")
	}, patience, tick)
	stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
	require.NoError(t, err)
	assert.NotContains(t, string(stored), "Changes you asked for:")
	assert.Empty(t, turns)
}

func TestAnswerOnAReviewOfWorkThatConflictsSendsItsWorkerTheConflict(t *testing.T) {
	for _, answer := range []string{"Retry", "Accept"} {
		t.Run(answer, func(t *testing.T) {
			identity(t)
			turns, summaries := scribes(t)
			repo, bare := hub(t)
			started := start(t, t.TempDir(), t.TempDir(), "-poll", "10ms")
			cookie := pair(t, started)
			id := besideGreeting(t, turns, started, cookie, repo, bare, "words.txt", tooLong, 3)
			next(t, summaries).print <- ""
			waitForCard(t, started, cookie, "Not merged: the diff is too large to judge.")

			// Another task lands the large file, a note and a clashing greeting. The orchestrator writes no task to fix
			// hq's process, so the conflict is the user's card.
			later := ahead(t, bare)
			later("words.txt", tooLong)
			later("notes.txt", "Kept beside the greeting.\n")
			clashing := later("greet.go", "package greet\n\nconst Greeting = \"Good day\"\n")
			require.NoError(t, exec.Command("git", "--git-dir="+bare, "update-ref", "refs/heads/main", clashing).Run())
			next(t, turns).print <- typed(`{"text":"","dir":""}`)
			// The turn that sums the card up is told what Accept does on it, so its lead cannot say Accept merges the work
			// as it stands.
			summary := next(t, summaries)
			assert.Contains(t, summary.stdin, "- Accept: Has the worker resolve any conflict first, then merges the work and closes the task.\n")
			summary.print <- ""
			review := waitForCard(t, started, cookie, "Not merged: the repository&#39;s branch changed the same lines as the work.")
			queue := page(started, cookie, "/").body
			assert.Contains(t, queue,
				`<button name="q0" value="Retry">Retry<small>Checks the work again, as when its worker reported it.</small></button>`)
			// Accept does not merge the work as it stands: the worker resolves the conflict first.
			assert.Contains(t, queue, `value="Accept">Accept<small>Has the worker resolve any conflict first, then merges the work and closes the task.</small></button>`)
			// The worktree is then used from another machine, as a new workers' container uses it, which leaves git's
			// record of the note the open merge staged out of date.
			moved := time.Now().Add(time.Hour)
			require.NoError(t, os.Chtimes(filepath.Join(started.store, "work", id, "notes.txt"), moved, moved))

			// Either answer has the work checked again, and its worker is sent the conflict to keep both changes.
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {answer}}).status)
			told := next(t, turns)
			assert.Contains(t, told.flags, "--resume\n"+id+"\n")
			assert.Contains(t, told.stdin, "with conflicts in:\ngreet.go\n")
			assert.NotContains(t, told.stdin, "uncommitted")
			assert.Empty(t, turns)
		})
	}
}

func TestAcceptOnWorkWithFilesLeftUncommittedSendsThemToItsWorker(t *testing.T) {
	identity(t)
	turns := agents(t)
	repo, bare := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := besideGreeting(t, turns, started, cookie, repo, bare, "words.txt", tooLong, 0)
	review := waitForCard(t, started, cookie, "Not merged: the diff is too large to judge.")
	// A file no commit holds cannot merge, whoever accepts the work, so the user's Accept sends it to the worker.
	require.NoError(t, os.WriteFile(filepath.Join(started.store, "work", id, "draft.go"), []byte("package greet\n"), 0o600))

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Accept"}}).status)
	told := next(t, turns)
	assert.Contains(t, told.flags, "--resume\n"+id+"\n")
	assert.Contains(t, told.stdin, "Not merged: the worker left files uncommitted:\n?? draft.go")
	assert.NotContains(t, page(started, cookie, "/").body, "<article ")
}

// unblocking finishes a greeting task whose judge does not answer, and returns the orchestrator's turn that is asked for a task to put that right.
func unblocking(t *testing.T) (<-chan turn, site, string, string, turn) {
	t.Helper()
	// The work is checked again after the fix has moved the repository on, which takes a merge commit.
	identity(t)
	turns := agents(t)
	repo, _ := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greet.go", greetingCode)
	worker.print <- typed(greetingDone)
	next(t, turns).print <- ""
	return turns, started, cookie, id, next(t, turns)
}

func TestWorkHqCouldNotMergeIsUnblockedByATaskTheOrchestratorAdds(t *testing.T) {
	turns, started, cookie, id, asked := unblocking(t)
	// The turn has no tools. It reads the user's words and what hq's tool said, marked as data.
	for _, flag := range []string{"--safe-mode\n", "--tools\n\n", "--no-session-persistence\n"} {
		assert.Contains(t, asked.flags, flag)
	}
	assert.True(t, strings.HasPrefix(asked.stdin, "What the user wrote:\n"+greetingTask+"\n\nDirectories you may add the task in:\n- "))
	assert.Contains(t, asked.stdin, "\nthe judge did not answer: claude: exit status 22")
	assert.NotContains(t, asked.stdin, "go test passes")
	repo := strings.TrimPrefix(strings.Split(asked.stdin, "\n")[4], "- ")
	asked.print <- typed(`{"text":"Make the judge answer","dir":"` + repo + `"}`)

	waitForCard(t, started, cookie, "hq added a task to unblock this: Make the judge answer\nOnce it merges, hq checks this work again.")
	fix := fixFor(t, started, id)
	require.NotEmpty(t, fix)
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>to unblock #1</span>")
	worker := begin(t, turns, fix)
	commit(t, worker.dir, "judge.go", "package greet\n")
	worker.print <- typed(greetingDone)

	// The fix is judged by what the user wrote for the work it unblocks.
	judge := next(t, turns)
	assert.True(t, strings.HasPrefix(judge.stdin, "What the user wrote:\n"+greetingTask+"\n\nThe task the orchestrator made to unblock that work, which hq's own tools stopped:\nMake the judge answer\n"))
	judge.print <- typed(passed)

	// Its merge has the orchestrator check the blocked work again, with no turn of its worker's.
	again := next(t, turns)
	assert.Contains(t, again.stdin, "diff --git a/greet.go b/greet.go\n")
	assert.NotContains(t, again.stdin, "judge.go")
	again.print <- typed(passed)
	require.Eventually(t, func() bool {
		stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
		return err == nil && strings.Contains(string(stored), "by: orchestrator\nanswer: Accept\n")
	}, patience, tick)
	assert.NotContains(t, page(started, cookie, "/").body, "<article ")
	assert.Empty(t, turns)
}

func TestTaskToUnblockWorkClosesOnceTheWorkGoesOnWithoutIt(t *testing.T) {
	for _, test := range []struct {
		name, answer, ended string
	}{
		{"RetryThatMerges", "Retry", "by: orchestrator\nanswer: Accept\n"},
		{"CloseTask", "Close task", "by: device\nanswer: cancel\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns, started, cookie, id, asked := unblocking(t)
			repo := strings.TrimPrefix(strings.Split(asked.stdin, "\n")[4], "- ")
			asked.print <- typed(`{"text":"Make the judge answer","dir":"` + repo + `"}`)
			review := waitForCard(t, started, cookie, "hq added a task to unblock this")
			fix := fixFor(t, started, id)
			begin(t, turns, fix)

			// The work goes on without the task added for it, which then closes and stops its worker, with no card.
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {test.answer}}).status)
			if test.answer == "Retry" {
				next(t, turns).print <- typed(passed)
			}
			require.Eventually(t, func() bool {
				stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
				return err == nil && strings.Contains(string(stored), test.ended)
			}, patience, tick)
			require.Eventually(t, func() bool {
				return strings.Contains(page(started, cookie, "/tasks").body, "closed by hq, as no work waits on it any more")
			}, patience, tick)
			assert.NotContains(t, page(started, cookie, "/").body, "<article ")
			assert.Empty(t, turns)
		})
	}
}

func TestWorkHqCouldNotMergeGetsOneTaskToUnblockIt(t *testing.T) {
	turns, started, cookie, id, asked := unblocking(t)
	repo := strings.TrimPrefix(strings.Split(asked.stdin, "\n")[4], "- ")
	asked.print <- typed(`{"text":"Make the judge answer","dir":"` + repo + `"}`)
	review := waitForCard(t, started, cookie, "hq added a task to unblock this")
	fix := fixFor(t, started, id)
	worker := begin(t, turns, fix)
	commit(t, worker.dir, "judge.go", "package greet\n")
	worker.print <- typed(greetingDone)

	// The fix stops on hq's tools too. It gets no task of its own, and the work it unblocks waits on.
	next(t, turns).print <- ""
	waitForCard(t, started, cookie, "Task: Make the judge answer")
	assert.Empty(t, turns)

	// A Retry that stops the same way again adds no second task, and the work waits on the first, which stays open.
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Retry"}}).status)
	next(t, turns).print <- ""
	waitForCard(t, started, cookie, "Task: "+greetingTask)
	tasks, err := os.ReadDir(filepath.Join(started.store, "tasks"))
	require.NoError(t, err)
	assert.Len(t, tasks, 2)
	assert.Contains(t, page(started, cookie, "/").body, "Task: Make the judge answer")
	assert.Empty(t, turns)
}

func TestWorkThatOneFaultOfCIStopsWaitsOnOneTaskToFixIt(t *testing.T) {
	turns := agents(t)
	// The script fails on every commit until broken is removed, as a fault on the repository's branch would.
	broken := filepath.Join(t.TempDir(), "broken")
	require.NoError(t, os.WriteFile(broken, nil, 0o600))
	repo, bare := scripted(t, "#!/bin/sh\n[ ! -e "+broken+" ] || exit 1\n")
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	first := assign(t, started, cookie, greetingTask, repo)
	greeter := begin(t, turns, first)
	second := assign(t, started, cookie, "Say goodbye", repo)
	parter := begin(t, turns, second)

	commit(t, greeter.dir, "greet.go", greetingCode)
	greeter.print <- typed(greetingDone)
	fixing := next(t, turns)
	assert.Contains(t, fixing.flags, "the fault is in the repository's CI or in hq")
	fixing.print <- typed(`{"text":"Make the CI script pass on main","dir":"` + repo + `"}`)
	require.Eventually(t, func() bool { return fixFor(t, started, first) != "" }, patience, tick)
	fix := fixFor(t, started, first)
	begin(t, turns, fix)

	// The second task stopped by the same fault waits on the same task to fix it, with no orchestrator turn to word another.
	commit(t, parter.dir, "farewell.txt", "Bye!\n")
	parter.print <- typed(greetingDone)
	require.Eventually(t, func() bool {
		return strings.Count(page(started, cookie, "/log").body, "Waiting, with no card, on a task to fix CI or hq.") == 2
	}, patience, tick)
	// The Tasks page says what both wait for.
	require.Eventually(t, func() bool {
		return strings.Count(page(started, cookie, "/tasks").body, "<span>waiting for #3 to close</span>") == 2
	}, patience, tick)
	tasks, err := os.ReadDir(filepath.Join(started.store, "tasks"))
	require.NoError(t, err)
	assert.Len(t, tasks, 3)
	assert.Empty(t, turns)
	assert.NotContains(t, page(started, cookie, "/").body, "<article ")

	// Once the fix closes, both works are checked again, pass, and merge.
	require.NoError(t, os.Remove(broken))
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, fix).status)
	next(t, turns).print <- typed(passed)
	next(t, turns).print <- typed(passed)
	require.Eventually(t, func() bool {
		asked := calls(t, bare)
		return strings.Contains(asked, "pr merge hq/"+first+" ") && strings.Contains(asked, "pr merge hq/"+second+" ")
	}, patience, tick)
}

func TestTaskToFixCIClosesOnceNoWorkWaitsOnIt(t *testing.T) {
	turns := agents(t)
	repo, _ := scripted(t, "#!/bin/sh\nexit 1\n")
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	first := assign(t, started, cookie, greetingTask, repo)
	greeter := begin(t, turns, first)
	second := assign(t, started, cookie, "Say goodbye", repo)
	parter := begin(t, turns, second)
	commit(t, greeter.dir, "greet.go", greetingCode)
	greeter.print <- typed(greetingDone)
	next(t, turns).print <- typed(`{"text":"Make the CI script pass on main","dir":"` + repo + `"}`)
	require.Eventually(t, func() bool { return fixFor(t, started, first) != "" }, patience, tick)
	fix := fixFor(t, started, first)
	begin(t, turns, fix)
	commit(t, parter.dir, "farewell.txt", "Bye!\n")
	parter.print <- typed(greetingDone)
	require.Eventually(t, func() bool {
		return strings.Count(page(started, cookie, "/tasks").body, "<span>waiting for #3 to close</span>") == 2
	}, patience, tick)

	// The work the task was added for closes, while other work still waits on it, so it stays open.
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, first).status)
	require.Eventually(t, func() bool {
		return strings.Count(page(started, cookie, "/tasks").body, "<span>waiting for #3 to close</span>") == 1
	}, patience, tick)
	assert.NotContains(t, page(started, cookie, "/tasks").body, "closed by hq, as no work waits on it any more")

	// Once the last work that waits on it closes, it closes too, and its worker stops.
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, second).status)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "closed by hq, as no work waits on it any more")
	}, patience, tick)
	stored, err := os.ReadFile(filepath.Join(started.store, "tasks", fix+".md"))
	require.NoError(t, err)
	assert.Contains(t, string(stored), "by: orchestrator\nanswer: unneeded\n")
	assert.Empty(t, turns)
}

func TestWorkWaitingOnATaskToFixCIMergesOnceSomeoneElseFixesItsBranch(t *testing.T) {
	// The work is checked on top of the fixed branch, which takes a merge commit.
	identity(t)
	turns := agents(t)
	// The script passes only once the repository holds a file named fixed, as on a branch someone has fixed.
	repo, bare := scripted(t, "#!/bin/sh\n[ -e fixed ]\n")
	started := start(t, t.TempDir(), t.TempDir(), "-poll", "10ms")
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greet.go", greetingCode)
	worker.print <- typed(greetingDone)
	next(t, turns).print <- typed(`{"text":"Make the CI script pass on main","dir":"` + repo + `"}`)
	require.Eventually(t, func() bool { return fixFor(t, started, id) != "" }, patience, tick)
	fix := fixFor(t, started, id)
	begin(t, turns, fix)

	// Someone else fixes the branch on GitHub, and no webhook tells hq.
	fixed := ahead(t, bare)("fixed", "")
	require.NoError(t, exec.Command("git", "--git-dir="+bare, "update-ref", "refs/heads/main", fixed).Run())

	// hq finds the branch moved and checks the work again. What would land passes, though the worker's own commit
	// does not, so the judge reads it and it merges with no word to its worker, though the task to fix CI was open.
	next(t, turns).print <- typed(passed)
	require.Eventually(t, func() bool { return strings.Contains(calls(t, bare), "pr merge hq/"+id+" ") }, patience, tick)
	assert.Contains(t, page(started, cookie, "/log").body, "hq ran the repository&#39;s CI script on the worker&#39;s commit merged with the repository&#39;s branch, and it passed.")
	assert.Empty(t, turns)
}

func TestTaskToFixCIClosesOnceTheWorkItWasForIsSentBackForItsOwnFault(t *testing.T) {
	identity(t)
	turns := agents(t)
	// The script fails on the branch until it holds a file named fixed, and on any commit that holds the work's file.
	repo, bare := scripted(t, "#!/bin/sh\n[ -e fixed ] && [ ! -e greet.go ]\n")
	started := start(t, t.TempDir(), t.TempDir(), "-poll", "10ms")
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greet.go", greetingCode)
	worker.print <- typed(greetingDone)
	next(t, turns).print <- typed(`{"text":"Make the CI script pass on main","dir":"` + repo + `"}`)
	require.Eventually(t, func() bool { return fixFor(t, started, id) != "" }, patience, tick)
	begin(t, turns, fixFor(t, started, id))

	// Someone else fixes the branch. The work's checks run again and now fail on the work alone, so it goes back to its
	// worker and waits on the task to fix CI no more, which closes.
	fixed := ahead(t, bare)("fixed", "")
	require.NoError(t, exec.Command("git", "--git-dir="+bare, "update-ref", "refs/heads/main", fixed).Run())
	told := next(t, turns)
	assert.Contains(t, told.flags, "--resume\n"+id+"\n")
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "closed by hq, as no work waits on it any more")
	}, patience, tick)
	assert.Empty(t, turns)
}

func TestWorkWaitingOnATaskToFixCIMergesAfterARestartOnceItsBranchWasFixed(t *testing.T) {
	identity(t)
	turns := agents(t)
	repo, bare := scripted(t, "#!/bin/sh\n[ -e fixed ]\n")
	address, store, home := temporal(t), t.TempDir(), t.TempDir()
	started := start(t, store, home, "-temporal", address, "-poll", "10ms")
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greet.go", greetingCode)
	worker.print <- typed(greetingDone)
	next(t, turns).print <- typed(`{"text":"Make the CI script pass on main","dir":"` + repo + `"}`)
	require.Eventually(t, func() bool { return fixFor(t, started, id) != "" }, patience, tick)
	// The task to fix CI waits on the user's answer, so it has no worker running when hq stops.
	begin(t, turns, fixFor(t, started, id)).print <- typed(greetingAsk)
	waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.Equal(t, 0, started.stop())

	// While hq is stopped, someone else fixes the branch, and a fetch in the checkout brings the fix in before hq starts.
	fixed := ahead(t, bare)("fixed", "")
	require.NoError(t, exec.Command("git", "--git-dir="+bare, "update-ref", "refs/heads/main", fixed).Run())
	require.NoError(t, exec.Command("git", "-C", repo, "fetch", "-q", "origin").Run())

	// The branch is no longer where the checks failed, so the next hq checks the work again, and it merges.
	again := start(t, store, home, "-temporal", address, "-poll", "10ms")
	next(t, turns).print <- typed(passed)
	require.Eventually(t, func() bool { return strings.Contains(calls(t, bare), "pr merge hq/"+id+" ") }, patience, tick)
	assert.Contains(t, page(again, cookie, "/log").body, "hq ran the repository&#39;s CI script on the worker&#39;s commit merged with the repository&#39;s branch, and it passed.")
}

func TestWorkHqCouldNotMergeIsLeftToTheUserWhenNoTaskWouldUnblockIt(t *testing.T) {
	for _, test := range []struct {
		name   string
		answer string
	}{
		{"TurnFailed", ""},
		{"NoTask", `{"text":"","dir":""}`},
		{"DirectoryNoTaskHasUsed", `{"text":"Install gh","dir":"/nowhere"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns, started, cookie, id, asked := unblocking(t)
			if test.answer == "" {
				asked.print <- ""
			} else {
				asked.print <- typed(test.answer)
			}

			waitForCard(t, started, cookie, "Not merged: the judge did not answer")
			assert.NotContains(t, page(started, cookie, "/").body, "hq added a task")
			assert.Empty(t, fixFor(t, started, id))
			assert.Empty(t, turns)
		})
	}
}

func TestTurnHqCouldNotRunIsUnblockedByATaskTheOrchestratorAdds(t *testing.T) {
	identity(t)
	turns := agents(t)
	repo, _ := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	begin(t, turns, id).print <- ""

	// claude exiting badly is hq's own failure. The orchestrator reads the user's words and what claude said, marked as data.
	asked := next(t, turns)
	assert.True(t, strings.HasPrefix(asked.stdin, "What the user wrote:\n"+greetingTask+"\n\nDirectories you may add the task in:\n- "))
	assert.Contains(t, asked.stdin, "\nthe worker's turn failed: claude: exit status 22")
	dir := strings.TrimPrefix(strings.Split(asked.stdin, "\n")[4], "- ")
	asked.print <- typed(`{"text":"Make claude start","dir":"` + dir + `"}`)

	waitForCard(t, started, cookie, "hq added a task to unblock this: Make claude start\nOnce it merges, hq runs its worker again.")
	fix := fixFor(t, started, id)
	require.NotEmpty(t, fix)
	worker := begin(t, turns, fix)
	commit(t, worker.dir, "start.go", "package greet\n")
	worker.print <- typed(greetingDone)
	next(t, turns).print <- typed(passed)

	// Its merge runs the blocked task's worker again in the same session, as Retry does, and the card goes.
	again := next(t, turns)
	assert.Contains(t, again.flags, "--resume\n"+id+"\n")
	assert.NotContains(t, page(started, cookie, "/").body, "<article ")
	assert.Empty(t, turns)
}

func TestMergeGitHubRefusesGetsNoTaskToUnblockIt(t *testing.T) {
	turns := agents(t)
	repo, bare := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greet.go", greetingCode)
	require.NoError(t, os.WriteFile(filepath.Join(bare, "gh.refused"), []byte("Pull request is not mergeable"), 0o600))
	worker.print <- typed(greetingDone)
	next(t, turns).print <- typed(passed)

	// A refused merge is a review the change must pass, so it is the user's alone, and the card gives GitHub's reason.
	waitForCard(t, started, cookie, "Not merged: GitHub refused to merge the pull request.\nIts reason is not a conflict, so a worker cannot put it right. GitHub said:\n")
	assert.Contains(t, page(started, cookie, "/").body, "Pull request is not mergeable")
	assert.Empty(t, fixFor(t, started, id))
	assert.Empty(t, turns)
}

func TestReviewCardLeadsWithASummaryOfTheChange(t *testing.T) {
	turns, summaries := scribes(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")
	worker.print <- typed(greetingDone)

	summary := next(t, summaries)
	// The summary has no tools and keeps no session. It reads what was asked, the card's text and the worker's change.
	assert.Contains(t, summary.flags, "--model\nclaude-fable-5-2\n")
	for _, flag := range []string{"--safe-mode\n", "--tools\n\n", "--no-session-persistence\n"} {
		assert.Contains(t, summary.flags, flag)
	}
	// It leads the card, so it names what the work does, never a pull request.
	assert.Contains(t, summary.flags, "Never cite a pull request or its number to the user, who may not have read it: say what the work does or will do.")
	// It is read at a glance, on the card and as the phone alert, so it is short and plain.
	assert.Contains(t, summary.flags, "Write what the user reads as plain text: no backticks, asterisks or other Markdown, and no file path, flag, commit or error code.")
	assert.Contains(t, summary.flags, "Use at most 40 words in all.")
	assert.True(t, strings.HasPrefix(summary.stdin, "What the user wrote:\n"+greetingTask+"\n"))
	assert.Contains(t, summary.stdin, "The card asks for a review.")
	assert.Contains(t, summary.stdin, "The greeting ends with an exclamation mark. go test passes.")
	assert.Contains(t, summary.stdin, "Not merged: no GitHub Actions workflow checks this work, and nothing merges untested without you.")
	assert.Contains(t, summary.stdin, "diff --git a/greeting.txt b/greeting.txt\n")
	assert.Contains(t, summary.stdin, "+Hello!\n")
	summary.print <- typed(`{"summary":"The greeting now ends with an exclamation mark.\nIt waits for you because hq cannot test it."}`)

	// The summary leads the card, and the worker's own words follow under Details.
	review := waitForCard(t, started, cookie, `<p class="lead">The greeting now ends with an exclamation mark. It waits for you because hq cannot test it.</p>`,
		`<details class="more"><summary>Details</summary><p class="text">The greeting ends with an exclamation mark.`)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Accept"}}).status)
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(repo, "greeting.txt"))
		return err == nil
	}, patience, tick)
}

func TestReviewCardMarksTheAnswerTheOrchestratorWouldGive(t *testing.T) {
	for _, test := range []struct {
		name      string
		recommend string
		marked    string
	}{
		{name: "an answer the card offers is marked", recommend: "Retry", marked: `<button name="q0" value="Retry" class="recommended">Retry <em>Recommended</em>`},
		{name: "Accept, which only the judge's pass marks, is not marked", recommend: "Accept"},
		{name: "an answer the card does not offer marks none", recommend: "Merge it now"},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns, summaries := scribes(t)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			id := assign(t, started, cookie, greetingTask, repository(t))
			worker := begin(t, turns, id)
			commit(t, worker.dir, "greeting.txt", "Hello!\n")
			worker.print <- typed(greetingDone)

			// The summary is given each answer with what it does, and picks the one it would give.
			summary := next(t, summaries)
			assert.Contains(t, summary.stdin, "Its options:\n- Accept: Merges the work, if it changes anything, and closes the task.\n")
			assert.Contains(t, summary.flags, "Set recommend to the one answer you would give the user, one of the options exactly as written")
			summary.print <- typed(`{"summary":"Accept the greeting?","recommend":"` + test.recommend + `"}`)

			waitForCard(t, started, cookie, `<p class="lead">Accept the greeting?</p>`)
			queue := page(started, cookie, "/").body
			assert.Equal(t, test.marked != "", strings.Contains(queue, `class="recommended"`))
			if test.marked != "" {
				assert.Contains(t, queue, test.marked)
			}
		})
	}
}

func TestDecisionCardAndItsPushLeadWithASummary(t *testing.T) {
	turns, summaries := scribes(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
	id := assign(t, started, cookie, greetingTask, repo)
	begin(t, turns, id).print <- typed(greetingAsk)

	summary := next(t, summaries)
	assert.Contains(t, summary.stdin, "The card asks for a decision.")
	assert.Contains(t, summary.stdin, "Which mark should the greeting end with?")
	assert.Contains(t, summary.stdin, "Its options:\n- Exclamation mark\n- Period\n")
	// The lead names an answer as the card does, so the user finds the one it means.
	assert.Contains(t, summary.flags, "Call each answer by its own words, never Yes or No unless an option reads so.")
	summary.print <- typed(`{"summary":"Should the greeting end with an exclamation mark or a period? It ends with the one you pick."}`)

	decision := waitForCard(t, started, cookie,
		`<p class="lead">Should the greeting end with an exclamation mark or a period? It ends with the one you pick.</p>`,
		`<details class="more"><summary>Details</summary><p class="text">Which mark should the greeting end with?`)
	require.Eventually(t, func() bool { return len(device.received()) == 1 }, patience, tick)
	// The alert asks only the summary's question.
	assert.Equal(t, "Should the greeting end with an exclamation mark or a period?", device.open(t, device.received()[0].body)["body"])
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {decision}, "q0": {"Period"}}).status)
	assert.Equal(t, "Period", strings.TrimSpace(next(t, turns).stdin))
}

func TestCardShownAgainAfterARestartIsNotPushedAgain(t *testing.T) {
	turns := agents(t)
	repo, address, store, home := repository(t), temporal(t), t.TempDir(), t.TempDir()
	started := start(t, store, home, "-temporal", address)
	cookie := pair(t, started)
	device := newPhone(t, http.StatusCreated)
	require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
	id := assign(t, started, cookie, greetingTask, repo)
	begin(t, turns, id).print <- typed(greetingAsk)
	waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	recorded(t, filepath.Join(store, "tasks", id+".md"))
	require.Len(t, device.received(), 1)
	require.Equal(t, 0, started.stop())

	// The next hq shows the same card again, and sends no push for it. The worker's next question is pushed.
	again := start(t, store, home, "-temporal", address)
	asked := waitForCard(t, again, cookie, "Which mark should the greeting end with?")
	require.Equal(t, http.StatusSeeOther, tap(again, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)
	next(t, turns).print <- typed(`{"status":"needs_decision","report":"Should the greeting be bold?","options":["Bold","Plain"]}`)
	waitForCard(t, again, cookie, "Should the greeting be bold?")
	require.Eventually(t, func() bool { return len(device.received()) == 2 }, patience, tick)
	pushes := device.received()
	assert.Equal(t, "Which mark should the greeting end with?", device.open(t, pushes[0].body)["body"])
	assert.Equal(t, "Should the greeting be bold?", device.open(t, pushes[1].body)["body"])
}

func TestCardShownAgainAfterARestartKeepsTheTimeItWasFirstPutUp(t *testing.T) {
	turns := agents(t)
	repo, address, store, home := repository(t), temporal(t), t.TempDir(), t.TempDir()
	started := start(t, store, home, "-temporal", address)
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	begin(t, turns, id).print <- typed(greetingAsk)
	waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	recorded(t, filepath.Join(store, "tasks", id+".md"))
	first := putUp(t, started, cookie)
	require.Len(t, first, 1)
	require.Equal(t, 0, started.stop())

	// The card the next hq shows says it has waited since it was first put up.
	again := start(t, store, home, "-temporal", address)
	waitForCard(t, again, cookie, "Which mark should the greeting end with?")
	assert.Equal(t, first, putUp(t, again, cookie))
}

func TestCardPutUpAgainAfterAnAnswerWaitsFromThen(t *testing.T) {
	turns := agents(t)
	repo, _ := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greet.go", greetingCode)
	worker.print <- typed(greetingDone)
	next(t, turns).print <- ""
	next(t, turns).print <- typed(`{"text":"","dir":""}`)
	review := waitForCard(t, started, cookie, "Not merged: the judge did not answer")
	first := putUp(t, started, cookie)
	require.Len(t, first, 1)

	// Retry has the judge check the same work, and it does not answer again: the same card is put up anew.
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Retry"}}).status)
	next(t, turns).print <- ""
	next(t, turns).print <- typed(`{"text":"","dir":""}`)
	waitForCard(t, started, cookie, "Not merged: the judge did not answer")
	again := putUp(t, started, cookie)
	require.Len(t, again, 1)
	assert.True(t, again[0].After(first[0]))
}

func TestTaskMovedToAnotherDirectoryStartsItsNextWorkerThereWithTheEarlierAnswers(t *testing.T) {
	turns, summaries := scribes(t)
	repo, other := repository(t), repository(t)
	commit(t, other, "README.md", "# hq\n\nA command center for Claude workers.\n")
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	// The orchestrator offers only a directory a task has used.
	earlier := assign(t, started, cookie, "Set the module up", other)
	setup := next(t, turns)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, earlier).status)
	stopped(t, setup)
	id := assign(t, started, cookie, greetingTask, repo)
	begin(t, turns, id).print <- typed(greetingAsk)
	next(t, summaries).print <- typed(`{"summary":"Pick the mark."}`)
	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)

	next(t, turns).print <- typed(`{"status":"needs_decision","report":"The greeting is not in this repository: it is in hq.","options":["Stop here"]}`)
	summary := next(t, summaries)
	assert.Contains(t, summary.stdin, "The task's directory: "+repo+"\nThe directories on hq's list:\n")
	assert.Contains(t, summary.stdin, "\n- "+other+": # hq A command center for Claude workers.\n")
	summary.print <- typed(`{"summary":"The greeting is in hq.","move":"` + other + `"}`)
	move := waitForCard(t, started, cookie, "The greeting is not in this repository")
	// The move names the repository by its folder, as every page does.
	assert.Contains(t, page(started, cookie, "/").body, `<button name="q0" value="Move this task to `+filepath.Base(other)+`">`)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {move}, "q0": {"Move this task to " + filepath.Base(other)}}).status)

	// The task closes, and its copy in the other directory waits for the user's approval before a worker starts.
	approval := waitForCard(t, started, cookie, "You moved this task here from "+filepath.Base(repo)+", with the answers you gave there.")
	// Each task names the other, so the Tasks page says where the work went.
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>moved to #3</span>")
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>moved from #2</span>")
	assert.Empty(t, turns)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {approval}, "q0": {"Approve"}}).status)

	resumed := next(t, turns)
	moved := whose(resumed)
	assert.NotEqual(t, id, moved)
	// The worker's clone is made from the other repository.
	cloned, err := exec.Command("git", "-C", resumed.dir, "remote", "get-url", "origin").Output()
	require.NoError(t, err)
	assert.Equal(t, other, strings.TrimSpace(string(cloned)))
	resumed.print <- ""
	created := next(t, turns)
	assert.Contains(t, created.flags, "--session-id\n"+moved+"\n")
	assert.Equal(t, greetingTask+"\n\nYour answer to the worker's question:\nPeriod", created.stdin)
}

func TestTaskIsNotMovedToAnotherFolderOfItsOwnRepository(t *testing.T) {
	turns, summaries := scribes(t)
	repo, other := repository(t), repository(t)
	origin(t, repo, "https://github.com/acme/greet")
	origin(t, other, "https://github.com/acme/greet")
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	earlier := assign(t, started, cookie, "Set the module up", other)
	setup := begin(t, turns, earlier)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, earlier).status)
	stopped(t, setup)
	id := assign(t, started, cookie, greetingTask, repo)
	begin(t, turns, id).print <- typed(`{"status":"needs_decision","report":"The greeting is not in this folder.","options":["Stop here"]}`)

	// The other folder holds the same repository, so moving there would change nothing the user can see.
	next(t, summaries).print <- typed(`{"summary":"The greeting is elsewhere.","move":"` + other + `"}`)
	waitForCard(t, started, cookie, "The greeting is not in this folder.")
	assert.NotContains(t, page(started, cookie, "/").body, "Move this task to")
}

func TestChangesAskedForOnAReviewAreAddedToTheTask(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")
	worker.print <- typed(greetingDone)
	review := waitForCard(t, started, cookie, "Not merged: no GitHub Actions workflow checks this work, and nothing merges untested without you.")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0other": {"Greet the reader by name"}}).status)

	resumed := next(t, turns)
	assert.Equal(t, "Greet the reader by name", strings.TrimSpace(resumed.stdin))
	stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
	require.NoError(t, err)
	assert.Contains(t, string(stored), greetingTask+"\n\nChanges you asked for:\nGreet the reader by name\n")
	assert.Contains(t, page(started, cookie, "/tasks").body, "Changes you asked for:\nGreet the reader by name")
	// A worker whose session is gone starts again from the task, so it is given the changes too.
	resumed.print <- ""
	fresh := next(t, turns)
	assert.Equal(t, greetingTask+"\n\nChanges you asked for:\nGreet the reader by name", strings.TrimSpace(fresh.stdin))
}

func TestPushThatConflictsWithWorkOnACardSendsItBackToItsWorker(t *testing.T) {
	for _, test := range []struct {
		name string
		// webhook is whether GitHub's webhook tells hq of the push. Without it, hq finds the push itself every poll.
		webhook bool
		flags   []string
	}{
		{"GitHubsWebhookSaysSo", true, nil},
		{"NoWebhookComes", false, []string{"-poll", "10ms"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			identity(t)
			turns := agents(t)
			repo := repository(t)
			commit(t, repo, "greeting.txt", "Hello\n")
			origin(t, repo, "git@github.com:acme/greet.git")
			home := t.TempDir()
			started := start(t, t.TempDir(), home, test.flags...)
			cookie := pair(t, started)
			other := repository(t)
			commit(t, other, "greeting.txt", "Hello\n")
			waiting(t, turns, started, cookie, other, filepath.Base(other))
			tree, _ := waiting(t, turns, started, cookie, repo, "acme/greet")
			commit(t, repo, "greeting.txt", "Good day\n")
			require.NoError(t, exec.Command("git", "-C", repo, "push", "-q", "origin", "main").Run())

			if test.webhook {
				assert.Equal(t, http.StatusNoContent, deliver(started, "push", pushedTo, signing(t, home)).status)
			}

			// Only the worker whose work clashes is told, with the merge left open in its worktree. Its card goes, and the send-back is logged.
			told := next(t, turns)
			assert.Equal(t, tree, told.dir)
			assert.True(t, strings.HasPrefix(told.stdin, "hq checked your work and did not accept it. Put this right, then report again.\n\n"+
				"Not merged: GitHub says the repository's branch moved, and it now changes the same lines as the work. hq has left the merge open in the worktree, with conflicts in:\ngreeting.txt\n"))
			clash, err := os.ReadFile(filepath.Join(tree, "greeting.txt"))
			require.NoError(t, err)
			assert.Contains(t, string(clash), "<<<<<<< HEAD\nHello!\n=======\nGood day\n>>>>>>> ")
			queue := page(started, cookie, "/").body
			assert.Equal(t, 1, strings.Count(queue, "<article "))
			assert.NotContains(t, queue, "acme/greet")
			assert.Contains(t, page(started, cookie, "/log").body, `<p class="answer">Sent back to the worker. Not merged: GitHub says the repository&#39;s branch moved`)
		})
	}
}

func TestPushThatConflictsWithWorkSentBackThreeTimesInARowLeavesItOnItsCard(t *testing.T) {
	identity(t)
	turns := agents(t)
	repo, bare := hub(t)
	started := start(t, t.TempDir(), t.TempDir(), "-poll", "10ms")
	cookie := pair(t, started)
	id := besideGreeting(t, turns, started, cookie, repo, bare, "words.txt", tooLong, 3)
	waitForCard(t, started, cookie, "Not merged: the diff is too large to judge.")

	// The branch moves with a words.txt of its own, which clashes with the work's, and the work is still too large to
	// judge. hq finds the move with no webhook.
	later := ahead(t, bare)
	moved := func(commit string) {
		require.NoError(t, exec.Command("git", "--git-dir="+bare, "update-ref", "refs/heads/main", commit).Run())
	}
	clashing := later("words.txt", "short\n")
	moved(clashing)
	require.Eventually(t, func() bool {
		fetched, err := exec.Command("git", "-C", repo, "rev-parse", "refs/remotes/origin/main").Output()
		return err == nil && strings.TrimSpace(string(fetched)) == clashing
	}, patience, tick)

	// Then the branch takes the work's words.txt, so the work merges cleanly and fits. The first turn after both moves
	// is the judge's: the worker was not sent back a fourth time for the conflict.
	moved(later("words.txt", tooLong))
	judging := next(t, turns)
	assert.NotContains(t, judging.flags, "--resume\n"+id+"\n")
	assert.Contains(t, judging.stdin, "+++ b/greet.go")
	judging.print <- typed(passed)
	require.Eventually(t, func() bool { return strings.Contains(calls(t, bare), "pr merge hq/"+id+" ") }, patience, tick)
	assert.Empty(t, turns)
}

func TestHeldWorkSentBackThreeTimesInARowThatNowConflictsWaitsOnATaskThatFixesHqsProcess(t *testing.T) {
	for _, test := range []struct {
		name string
		// file is what the worker commits beside its greeting, as another task's work has it, and held is the reason
		// the work's card gives for it.
		file, content, held string
		// judged says whether the judge reads the work before its card.
		judged bool
	}{
		{"TooLargeToJudge", "words.txt", tooLong, "Not merged: the diff is too large to judge.", false},
		{
			"HiddenFile", ".gitignore", "/target\n",
			"Not merged: this work changes a hidden file, .gitignore, and hidden files merge only with you.", true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			identity(t)
			turns := agents(t)
			repo, bare := hub(t)
			// The work is pushed to hq's login's fork, the one place a hidden file is pushed for review.
			fork := t.TempDir()
			require.NoError(t, exec.Command("git", "init", "-q", "--bare", fork).Run())
			require.NoError(t, exec.Command("git", "-C", repo, "config", "url."+fork+".insteadOf", "git@github.com:factory/greet.git").Run())
			require.NoError(t, os.WriteFile(filepath.Join(bare, "gh.repo"), []byte("User false\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(bare, "gh.fork"), []byte("factory/greet\n"), 0o600))
			started := start(t, t.TempDir(), t.TempDir(), "-poll", "10ms")
			cookie := pair(t, started)
			id := besideGreeting(t, turns, started, cookie, repo, bare, test.file, test.content, 3)
			if test.judged {
				next(t, turns).print <- typed(passed)
			}
			waitForCard(t, started, cookie, test.held)

			// Another task lands the file as the work has it, so the card's reason no longer holds, and a clashing greeting.
			// As at any merge, the orchestrator is asked for a task that fixes hq's process, not for a fourth send-back.
			later := ahead(t, bare)
			later(test.file, test.content)
			clashing := later("greet.go", "package greet\n\nconst Greeting = \"Good day\"\n")
			require.NoError(t, exec.Command("git", "--git-dir="+bare, "update-ref", "refs/heads/main", clashing).Run())
			asked := next(t, turns)
			assert.Contains(t, asked.flags, "hq adds one task that fixes its own process")
			assert.Contains(t, asked.stdin, "Not merged: the repository's branch changed the same lines as the work")
			assert.Contains(t, asked.stdin, "greet.go")
			asked.print <- typed(`{"text":"Tell workers to merge the branch before they report","dir":"` + repo + `"}`)
			require.Eventually(t, func() bool { return fixFor(t, started, id) != "" }, patience, tick)
			assert.NotContains(t, page(started, cookie, "/").body, "<article ")
			assert.Contains(t, page(started, cookie, "/tasks").body, "<span>to fix hq's process for #1</span>")
		})
	}
}

func TestPushThatMergesCleanlyLeavesTheWorkOnItsCard(t *testing.T) {
	identity(t)
	turns := agents(t)
	repo := repository(t)
	origin(t, repo, "git@github.com:acme/greet.git")
	home := t.TempDir()
	started := start(t, t.TempDir(), home)
	cookie := pair(t, started)
	tree, review := waiting(t, turns, started, cookie, repo, "acme/greet")
	worked, err := exec.Command("git", "-C", tree, "rev-parse", "HEAD").Output()
	require.NoError(t, err)
	commit(t, repo, "notes.txt", "Written while the work waited.\n")
	require.NoError(t, exec.Command("git", "-C", repo, "push", "-q", "origin", "main").Run())

	// The files of the work and the branch together, as a merge of the two holds them. No commit before had both.
	both := repository(t)
	commit(t, both, "greeting.txt", "Hello!\n")
	commit(t, both, "notes.txt", "Written while the work waited.\n")
	files, err := exec.Command("git", "-C", both, "rev-parse", "HEAD^{tree}").Output()
	require.NoError(t, err)

	assert.Equal(t, http.StatusNoContent, deliver(started, "push", pushedTo, signing(t, home)).status)

	// hq merged the branch as it is now into the work in the repository to look for a conflict, found none and left the work as it was.
	require.Eventually(t, func() bool {
		return exec.Command("git", "-C", repo, "cat-file", "-e", strings.TrimSpace(string(files))).Run() == nil
	}, patience, tick)
	now, err := exec.Command("git", "-C", tree, "rev-parse", "HEAD").Output()
	require.NoError(t, err)
	assert.Equal(t, string(worked), string(now))
	assert.Equal(t, review, card(page(started, cookie, "/").body, "<b>acme/greet</b>"))
	assert.Empty(t, turns)
}

func TestWorkHeldOnlyForAFileMergesOnceTheBranchHoldsThatFile(t *testing.T) {
	const held = "Not merged: this work changes a hidden file, .gitignore, and hidden files merge only with you."
	identity(t)
	turns := agents(t)
	repo, bare := hub(t)
	// The work is pushed to hq's login's fork, as a hidden file is pushed for review only there.
	fork := t.TempDir()
	require.NoError(t, exec.Command("git", "init", "-q", "--bare", fork).Run())
	require.NoError(t, exec.Command("git", "-C", repo, "config", "url."+fork+".insteadOf", "git@github.com:factory/greet.git").Run())
	require.NoError(t, os.WriteFile(filepath.Join(bare, "gh.repo"), []byte("User false\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(bare, "gh.fork"), []byte("factory/greet\n"), 0o600))
	started := start(t, t.TempDir(), t.TempDir(), "-poll", "10ms")
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, ".gitignore", "/target\n")
	commit(t, worker.dir, "greet.go", greetingCode)
	worker.print <- typed(greetingDone)
	next(t, turns).print <- typed(passed)
	waitForCard(t, started, cookie, held)

	// The branch moves on GitHub with another file, and no webhook tells hq. hq finds the move and fetches it, and the
	// work still adds the hidden file, so it stays on its card.
	later := ahead(t, bare)
	moved := func(commit string) {
		require.NoError(t, exec.Command("git", "--git-dir="+bare, "update-ref", "refs/heads/main", commit).Run())
	}
	notes := later("notes.txt", "Written while the work waited.\n")
	moved(notes)
	require.Eventually(t, func() bool {
		fetched, err := exec.Command("git", "-C", repo, "rev-parse", "refs/remotes/origin/main").Output()
		return err == nil && strings.TrimSpace(string(fetched)) == notes
	}, patience, tick)
	assert.Contains(t, page(started, cookie, "/").body, held)

	// Another task lands the same file as the work has it. What would land holds no hidden file now, so hq checks the
	// work again, and it merges once the judge passes it, with no tap.
	moved(later(".gitignore", "/target\n"))
	judging := next(t, turns)
	assert.NotContains(t, judging.stdin, ".gitignore")
	judging.print <- typed(passed)
	require.Eventually(t, func() bool { return strings.Contains(calls(t, bare), "pr merge factory:hq/"+id+" ") }, patience, tick)
	assert.NotContains(t, page(started, cookie, "/").body, "<article ")
	assert.Empty(t, turns)
}

// tooLong is a file too large for the judge to read.
var tooLong = strings.Repeat("long ", 55<<10)

// besideGreeting has a greeting task's worker commit another task's file beside its own change. Its checks fail the
// given number of times in a row, each sending the work back, then pass. It returns the task's id.
func besideGreeting(t *testing.T, turns <-chan turn, started site, cookie, repo, bare, file, content string, failed int) string {
	t.Helper()
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, file, content)
	commit(t, worker.dir, "greet.go", greetingCode)
	for range failed {
		require.NoError(t, os.WriteFile(filepath.Join(bare, "gh.conclusion"), []byte("failure"), 0o600))
		worker.print <- typed(greetingDone)
		worker = next(t, turns)
	}
	require.NoError(t, os.WriteFile(filepath.Join(bare, "gh.conclusion"), []byte("success"), 0o600))
	worker.print <- typed(greetingDone)
	return id
}

func TestWorkTooLargeToJudgeIsJudgedOnceWhatWouldLandOfItFits(t *testing.T) {
	for _, test := range []struct {
		name string
		// failed is how many times in a row the work's checks failed before they passed.
		failed int
	}{
		{"ChecksPassedFirstTime", 0},
		{"SentBackThreeTimesInARow", 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			identity(t)
			turns := agents(t)
			repo, bare := hub(t)
			started := start(t, t.TempDir(), t.TempDir(), "-poll", "10ms")
			cookie := pair(t, started)
			id := besideGreeting(t, turns, started, cookie, repo, bare, "words.txt", tooLong, test.failed)
			waitForCard(t, started, cookie, "Not merged: the diff is too large to judge.")

			// The other task lands the large file as the work has it, so what would land of the work is its own change.
			// hq finds the move with no webhook, and the judge reads that change alone.
			later := ahead(t, bare)
			require.NoError(t, exec.Command("git", "--git-dir="+bare, "update-ref", "refs/heads/main", later("words.txt", tooLong)).Run())
			judging := next(t, turns)
			assert.NotContains(t, judging.stdin, "words.txt")
			assert.Contains(t, judging.stdin, "+++ b/greet.go")
			judging.print <- typed(passed)
			require.Eventually(t, func() bool { return strings.Contains(calls(t, bare), "pr merge hq/"+id+" ") }, patience, tick)
			assert.NotContains(t, page(started, cookie, "/").body, "<article ")
			assert.Empty(t, turns)
		})
	}
}

func TestOrchestratorAnswersAWorkersQuestionFromAPrinciple(t *testing.T) {
	turns, answers := advisers(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	stated := say(started, cookie, uuid.New().String(), periodRule)
	next(t, turns).print <- typed(`{"reply":"Kept as a principle.","tasks":[],"order":[],"principle":true}`)
	require.Equal(t, http.StatusSeeOther, await(t, stated).status)
	repo := repository(t)
	id := assign(t, started, cookie, greetingTask, repo)

	begin(t, turns, id).print <- typed(greetingAsk)

	asked := next(t, answers)
	first, err := exec.Command("git", "-C", repo, "rev-parse", "--short", "main").Output()
	require.NoError(t, err)
	assert.Contains(t, asked.flags, "--model\nclaude-fable-5-2\n")
	for _, flag := range []string{"-p\n", "--safe-mode\n", "--tools\n\n", "--no-session-persistence\n", "--strict-mcp-config\n", "--system-prompt\n"} {
		assert.Contains(t, asked.flags, flag)
	}
	assert.NotContains(t, asked.flags, "--resume")
	// It is shown main's latest commits, so it can tell an option that main has made impossible.
	assert.Equal(t, "Principles the user has stated:\n- "+periodRule+"\n\nWhat the user wrote:\n"+greetingTask+
		"\n\nThe latest commits on main, the latest first:\n- "+strings.TrimSpace(string(first))+" start\n"+
		"\nQuestions already answered for this task, oldest first:\n\nThe worker's question:\nWhich mark should the greeting end with?\n\nOptions:\n- Exclamation mark\n- Period\n\n"+answerAsk, asked.stdin)
	// The quote may break its lines differently from the user's message; it is still their words.
	asked.print <- typed(`{"answer":"Period","quote":"End every sentence a program prints\nwith a period","why":"The principle names the period."}`)

	again := next(t, turns)
	assert.Contains(t, again.flags, "--resume\n"+id+"\n")
	assert.Equal(t, "Period", again.stdin)
	assert.NotContains(t, page(started, cookie, "/").body, "<article ")
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>working</span>")
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, "<span>decision</span> <span>#1</span> <span>by the orchestrator</span>")
	assert.Contains(t, log, `<p class="answer">Period</p>`)
	assert.Contains(t, log, "Which mark should the greeting end with?\n\nEvidence, in your words: End every sentence a program prints with a period\nWhy: The principle names the period.")
}

func TestOrchestratorAnswersAWorkersQuestionFromTheDocumentOfPrinciples(t *testing.T) {
	turns, answers := advisers(t)
	store := t.TempDir()
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	// The document in the folder that git carries between machines is plain text, here with a rule that runs over two lines.
	const document = "# Commandments\n\nEnd every sentence a program prints with a period,\nnever an exclamation mark."
	require.NoError(t, os.WriteFile(filepath.Join(store, "principles", "COMMANDMENTS.md"), []byte(document+"\n"), 0o600))
	id := assign(t, started, cookie, greetingTask, repository(t))

	begin(t, turns, id).print <- typed(greetingAsk)

	asked := next(t, answers)
	assert.True(t, strings.HasPrefix(asked.stdin, "Principles the user has stated:\n"+document+"\n\nWhat the user wrote:\n"))
	// The quote runs across the line break in the document.
	asked.print <- typed(`{"answer":"Period","quote":"with a period, never an exclamation mark","why":"The principle names the period."}`)

	again := next(t, turns)
	assert.Contains(t, again.flags, "--resume\n"+id+"\n")
	assert.Equal(t, "Period", again.stdin)
	assert.Contains(t, page(started, cookie, "/log").body, "<span>decision</span> <span>#1</span> <span>by the orchestrator</span>")
}

func TestOrchestratorAnswersAWorkersQuestionTheUserNeedNotDecide(t *testing.T) {
	for _, test := range []struct {
		name      string
		principle bool
		quote     string
	}{
		{"NoPrincipleOnFile", false, ""},
		{"NoQuote", true, ""},
		// Words that are not the user's are not logged as theirs.
		{"QuoteTheUserNeverWrote", true, "The user always wants a period at the end"},
		{"QuoteFromTheWorkersQuestion", true, "Which mark should the greeting end with?"},
		{"QuoteOfOneWord", true, "a period"},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns, answers := advisers(t)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			if test.principle {
				stated := say(started, cookie, uuid.New().String(), periodRule)
				next(t, turns).print <- typed(`{"reply":"Kept as a principle.","tasks":[],"order":[],"principle":true}`)
				require.Equal(t, http.StatusSeeOther, await(t, stated).status)
			}
			id := assign(t, started, cookie, greetingTask, repository(t))
			begin(t, turns, id).print <- typed(greetingAsk)

			// Only the option the orchestrator would pick can make the question the user's, not one it would not.
			answer := next(t, answers)
			assert.Contains(t, answer.flags, "Leave answer empty, and the user is asked instead, when the option you would pick would change "+
				"a decision of theirs or what they asked for, could not be undone, or would need more budget than the task has,")
			assert.Contains(t, answer.flags, "An option you would not pick that would change one of those does not make the question theirs. "+
				"Nor does the order work lands in: an option that builds on open work, and so lands after it, "+
				"changes when the task lands, not what it builds.")
			answer.print <- typed(`{"answer":"Period","quote":"` + test.quote + `","why":"A period suits\na plain greeting."}`)

			again := next(t, turns)
			assert.Contains(t, again.flags, "--resume\n"+id+"\n")
			assert.Equal(t, "Period", again.stdin)
			assert.NotContains(t, page(started, cookie, "/").body, "<article ")
			log := page(started, cookie, "/log").body
			assert.Contains(t, log, "<span>decision</span> <span>#1</span> <span>by the orchestrator</span>")
			assert.Contains(t, log, "<pre>Which mark should the greeting end with?\n\nWhy: A period suits a plain greeting.</pre>")
		})
	}
}

func TestQuestionTheOrchestratorLeavesGoesToTheUser(t *testing.T) {
	for _, test := range []struct {
		name   string
		answer string
		reason string
		// period is the Period button, marked when the orchestrator would pick it.
		period string
	}{
		{"NoAnswer", `{"answer":"","quote":"End every sentence a program prints with a period","recommend":"Period","why":"The greeting may not be a sentence."}`,
			"Why this is yours to decide: The greeting may not be a sentence.",
			`<button name="q0" value="Period" class="recommended">Period <em>Recommended</em></button>`},
		{"AnswerTheWorkerDidNotOffer", `{"answer":"Question mark","quote":"End every sentence a program prints with a period","why":""}`,
			"The orchestrator picked an answer the worker did not offer, so it left this to you.", `<button name="q0" value="Period">Period</button>`},
		{"NoResult", "", "The orchestrator&#39;s turn failed, so it did not answer for you. What went wrong: claude: exit status 22",
			`<button name="q0" value="Period">Period</button>`},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns, answers := advisers(t)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			stated := say(started, cookie, uuid.New().String(), periodRule)
			next(t, turns).print <- typed(`{"reply":"Kept as a principle.","tasks":[],"order":[],"principle":true}`)
			require.Equal(t, http.StatusSeeOther, await(t, stated).status)
			id := assign(t, started, cookie, greetingTask, repository(t))
			begin(t, turns, id).print <- typed(greetingAsk)
			asked := next(t, answers)

			if test.answer == "" {
				asked.print <- ""
			} else {
				asked.print <- typed(test.answer)
			}

			waitForCard(t, started, cookie, `<p class="lead">Which mark should the greeting end with?</p>`,
				`<summary>Details</summary><p class="text">`+test.reason)
			queue := page(started, cookie, "/").body
			assert.Contains(t, queue, decisionHeading)
			assert.Contains(t, queue, `<button name="q0" value="Exclamation mark">Exclamation mark</button>`)
			assert.Contains(t, queue, test.period)
			assert.NotContains(t, page(started, cookie, "/log").body, "<article>")
			assert.Empty(t, turns)
		})
	}
}

func TestOptionTheOrchestratorFindsCannotBeDoneIsLeftOffTheCard(t *testing.T) {
	for _, test := range []struct {
		name   string
		answer string
		reason string
		shown  []string
	}{
		{"OneOfTwo", `{"answer":"","invalid":["Exclamation mark"],"quote":"","why":"Only the user can say whether a period is enough."}`,
			"Why this is yours to decide: Only the user can say whether a period is enough.", []string{"Period"}},
		{"TheOneItChose", `{"answer":"Period","invalid":["Period"],"quote":"","why":"A period suits a plain greeting."}`,
			"The orchestrator picked an answer it found cannot be done now, so it left this to you.", []string{"Exclamation mark"}},
		{"Every", `{"answer":"","invalid":["Exclamation mark","Period"],"quote":"","why":"The greeting is printed by a library hq cannot change."}`,
			"Why this is yours to decide: The greeting is printed by a library hq cannot change.", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns, answers := advisers(t)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			id := assign(t, started, cookie, greetingTask, repository(t))
			begin(t, turns, id).print <- typed(greetingAsk)

			next(t, answers).print <- typed(test.answer)

			// The user is shown only the options the orchestrator did not find unworkable, and may still type their own.
			waitForCard(t, started, cookie, `<p class="lead">Which mark should the greeting end with?</p>`,
				`<summary>Details</summary><p class="text">`+test.reason)
			queue := page(started, cookie, "/").body
			for _, option := range []string{"Exclamation mark", "Period"} {
				button := `<button name="q0" value="` + option + `">`
				if slices.Contains(test.shown, option) {
					assert.Contains(t, queue, button)
				} else {
					assert.NotContains(t, queue, button)
				}
			}
			assert.Contains(t, queue, `<button name="q0" value="Close task" class="stop">Close task #1</button>`)
			assert.Empty(t, turns)
		})
	}
}

func TestWorkersQuestionIsReadAgainWhenItsBranchMoves(t *testing.T) {
	const left = `{"answer":"","invalid":[],"quote":"","why":"Only the user can say how warm the greeting is."}`
	for _, test := range []struct {
		name   string
		again  string
		resume string
		shown  []string
	}{
		{"AnsweredNow", `{"answer":"Period","invalid":[],"quote":"","why":"Main now ends every greeting with a period."}`,
			"Period", nil},
		{"OptionNoLongerHolds", `{"answer":"","invalid":["Exclamation mark"],"quote":"","why":"Only the user can say whether a period is enough."}`,
			"", []string{"Period"}},
		{"NothingChanged", left, "", []string{"Exclamation mark", "Period"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns, answers := advisers(t)
			repo := repository(t)
			origin(t, repo, "git@github.com:acme/greet.git")
			home := t.TempDir()
			started := start(t, t.TempDir(), home)
			cookie := pair(t, started)
			device := newPhone(t, http.StatusCreated)
			require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
			id := assign(t, started, cookie, greetingTask, repo)
			begin(t, turns, id).print <- typed(greetingAsk)
			next(t, answers).print <- typed(left)
			first := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
			require.Eventually(t, func() bool { return len(device.received()) == 1 }, patience, tick)
			commit(t, repo, "notes.txt", "Written while the question waited.\n")
			require.NoError(t, exec.Command("git", "-C", repo, "push", "-q", "origin", "main").Run())

			assert.Equal(t, http.StatusNoContent, deliver(started, "push", pushedTo, signing(t, home)).status)

			// The orchestrator reads the question again against the branch as it is now.
			next(t, answers).print <- typed(test.again)
			switch {
			case test.resume != "":
				again := next(t, turns)
				assert.Contains(t, again.flags, "--resume\n"+id+"\n")
				assert.Equal(t, test.resume, again.stdin)
				assert.NotContains(t, page(started, cookie, "/").body, "<article ")
				return
			case len(test.shown) < 2:
				// A card whose options changed is a new card with a push of its own, and a tap on the old one is refused.
				require.Eventually(t, func() bool { return len(device.received()) == 2 }, patience, tick)
				assert.Equal(t, http.StatusConflict, tap(started, cookie, url.Values{"id": {first}, "q0": {"Period"}}).status)
			default:
				// Read once more at the next push, so the read before it has ended with the same card.
				assert.Equal(t, http.StatusNoContent, deliver(started, "push", pushedTo, signing(t, home)).status)
				next(t, answers).print <- typed(left)
				assert.Equal(t, first, card(page(started, cookie, "/").body, "Which mark should the greeting end with?"))
				assert.Len(t, device.received(), 1)
			}
			queue := page(started, cookie, "/").body
			for _, option := range []string{"Exclamation mark", "Period"} {
				button := `<button name="q0" value="` + option + `">`
				if slices.Contains(test.shown, option) {
					assert.Contains(t, queue, button)
				} else {
					assert.NotContains(t, queue, button)
				}
			}
			assert.Empty(t, turns)
		})
	}
}

func TestOrchestratorAnswersFromWhatTheUserWroteForTheTask(t *testing.T) {
	turns, answers := advisers(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	stated := say(started, cookie, uuid.New().String(), "Never add a dependency for a few lines of code.")
	next(t, turns).print <- typed(`{"reply":"Kept as a principle.","tasks":[],"order":[],"principle":true}`)
	require.Equal(t, http.StatusSeeOther, await(t, stated).status)
	id := assign(t, started, cookie, "End the greeting with a period, not an exclamation mark", repository(t))
	begin(t, turns, id).print <- typed(greetingAsk)

	next(t, answers).print <- typed(`{"answer":"Period","quote":"End the greeting with a period","why":"The task names the mark."}`)

	again := next(t, turns)
	assert.Contains(t, again.flags, "--resume\n"+id+"\n")
	assert.Equal(t, "Period", again.stdin)
	assert.Contains(t, page(started, cookie, "/log").body, "Evidence, in your words: End the greeting with a period\nWhy: The task names the mark.")
}

func TestOrchestratorsOwnWordingOfATaskIsNotTheUsersWords(t *testing.T) {
	turns, answers := advisers(t)
	repo, bare := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	stated := say(started, cookie, uuid.New().String(), periodRule)
	next(t, turns).print <- typed(`{"reply":"Kept as a principle.","tasks":[],"order":[],"principle":true}`)
	require.Equal(t, http.StatusSeeOther, await(t, stated).status)
	// The orchestrator may add a task only where a task from the form has been.
	earlier := assign(t, started, cookie, "Set the module up", repo)
	setup := next(t, turns)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, earlier).status)
	stopped(t, setup)
	sent := say(started, cookie, uuid.New().String(), "Also end the greeting with punctuation")
	next(t, turns).print <- typed(`{"reply":"Added.","tasks":[{"text":"End the greeting with an exclamation mark","dir":"` + repo + `","quote":"end the greeting with punctuation"}],"order":[],"principle":false}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	resumed := next(t, turns)
	require.Contains(t, resumed.flags, "--resume\n")
	resumed.print <- ""
	worker := next(t, turns)
	assert.Equal(t, "End the greeting with an exclamation mark\n\nThe user's principles, which hold for this work as for all of theirs:\n- "+periodRule+"\n", worker.stdin)

	// A quote of the orchestrator's wording is not logged as the user's: they never wrote "exclamation mark" for this task.
	worker.print <- typed(greetingAsk)
	asked := next(t, answers)
	assert.Contains(t, asked.stdin, "\n\nWhat the user wrote:\nAlso end the greeting with punctuation\n\nThe task the orchestrator made from it:\nEnd the greeting with an exclamation mark\n\nThe latest commits on main, the latest first:\n")
	asked.print <- typed(`{"answer":"Exclamation mark","quote":"End the greeting with an exclamation mark","why":"The task names the mark."}`)
	finishing := next(t, turns)
	assert.Equal(t, "Exclamation mark", finishing.stdin)
	log := page(started, cookie, "/log").body
	assert.Contains(t, log, "<pre>Which mark should the greeting end with?\n\nWhy: The task names the mark.</pre>")

	// The judge is shown the user's message beside that wording, so it can tell when the task asks for more than they did.
	// The orchestrator's answer is not the user's words, and the judge is not shown it.
	commit(t, finishing.dir, "greet.go", greetingCode)
	finishing.print <- typed(greetingDone)
	judge := next(t, turns)
	assert.True(t, strings.HasPrefix(judge.stdin, "What the user wrote:\nAlso end the greeting with punctuation\n\n"+
		"The task the orchestrator made from it:\nEnd the greeting with an exclamation mark\n\n"+
		"Principles the user has stated:\n- "+periodRule+"\n\nThe diff, between two lines that read "))
	assert.Contains(t, judge.stdin, "\ndiff --git a/greet.go b/greet.go\n")
	judge.print <- typed(passed)
	require.Eventually(t, func() bool { return strings.Contains(calls(t, bare), "pr merge ") }, patience, tick)
}

func TestChangesAskedForOnATaskTheChatAddedAreTheUsersWordsAndMergeWithoutThem(t *testing.T) {
	turns := agents(t)
	repo, _ := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	// The orchestrator may add a task only where a task from the form has been.
	earlier := assign(t, started, cookie, "Set the module up", repo)
	setup := next(t, turns)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, earlier).status)
	stopped(t, setup)
	sent := say(started, cookie, uuid.New().String(), "Also end the greeting with punctuation")
	next(t, turns).print <- typed(`{"reply":"Added.","tasks":[{"text":"End the greeting with an exclamation mark","dir":"` + repo + `","quote":"end the greeting with punctuation"}],"order":[],"principle":false}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	resumed := next(t, turns)
	resumed.print <- ""
	worker := next(t, turns)
	commit(t, worker.dir, "greet.go", greetingCode)
	worker.print <- typed(greetingDone)
	next(t, turns).print <- typed(`{"meets":true,"nothing_extra":true,"low_risk":false,"certain":true,"why":"greet.go is read by the sign-in page."}`)
	review := waitForCard(t, started, cookie, "Not merged. The judge: greet.go is read by the sign-in page.")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0other": {"Greet the reader by name"}}).status)

	again := next(t, turns)
	commit(t, again.dir, "greet.go", "package greet\n\nconst Greeting = \"Hello, reader!\"\n")
	again.print <- typed(greetingDone)
	// The judge reads the change the user asked for as their own words, so the work can merge without them.
	judge := next(t, turns)
	assert.True(t, strings.HasPrefix(judge.stdin, "What the user wrote:\nAlso end the greeting with punctuation\n\nChanges you asked for:\nGreet the reader by name\n\n"+
		"The task the orchestrator made from it:\nEnd the greeting with an exclamation mark\n\nChanges you asked for:\nGreet the reader by name\n\nThe diff, between two lines that read "))
	judge.print <- typed(passed)
	require.Eventually(t, func() bool {
		stored, err := os.ReadFile(filepath.Join(started.store, "tasks", filepath.Base(worker.dir)+".md"))
		return err == nil && strings.Contains(string(stored), "by: orchestrator\nanswer: Accept\n")
	}, patience, tick)
}

func TestTaskWhoseMessageIsGoneIsNotMergedWithoutTheUser(t *testing.T) {
	turns := agents(t)
	store, home := t.TempDir(), t.TempDir()
	repo, _ := hub(t)
	started := start(t, store, home)
	cookie := pair(t, started)
	earlier := assign(t, started, cookie, "Set the module up", repo)
	setup := next(t, turns)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, earlier).status)
	stopped(t, setup)
	message := uuid.New().String()
	sent := say(started, cookie, message, "Also end the greeting with punctuation")
	next(t, turns).print <- typed(`{"reply":"Added.","tasks":[{"text":"End the greeting with punctuation","dir":"` + repo + `","quote":"end the greeting with punctuation"}],"order":[],"principle":false}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)
	resumed := next(t, turns)
	require.Contains(t, resumed.flags, "--resume\n")
	resumed.print <- ""
	commit(t, next(t, turns).dir, "greet.go", greetingCode)
	require.Equal(t, 0, started.stop())
	require.NoError(t, os.Remove(filepath.Join(store, "chat", message+".md")))

	restarted := start(t, store, home)
	next(t, turns).print <- typed(greetingDone)

	waitForCard(t, restarted, cookie, "Not merged: the message this task was made from is gone, so nothing shows what you asked for.")
	_, err := os.Stat(filepath.Join(repo, "greet.go"))
	require.ErrorIs(t, err, os.ErrNotExist)
	assert.Empty(t, turns)
}

func TestOrchestratorKeepsAnsweringAndIsShownWhatWasAnsweredBefore(t *testing.T) {
	const answer = `{"answer":"Period","quote":"End every sentence a program prints with a period","why":"The principle names the period."}`
	turns, answers := advisers(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	stated := say(started, cookie, uuid.New().String(), periodRule)
	next(t, turns).print <- typed(`{"reply":"Kept as a principle.","tasks":[],"order":[],"principle":true}`)
	require.Equal(t, http.StatusSeeOther, await(t, stated).status)
	id := assign(t, started, cookie, greetingTask, repository(t))
	begin(t, turns, id).print <- typed(greetingAsk)
	next(t, answers).print <- typed(answer)
	next(t, turns).print <- typed(greetingAsk)
	next(t, answers).print <- typed(answer)
	next(t, turns).print <- typed(greetingAsk)
	next(t, answers).print <- typed(answer)
	next(t, turns).print <- typed(greetingAsk)
	next(t, answers).print <- typed(answer)

	next(t, turns).print <- typed(greetingAsk)

	// No count stops it. What stops it is its own reading of what it has already answered, which it is shown each time.
	fifth := next(t, answers)
	assert.Contains(t, fifth.flags, "--safe-mode\n")
	assert.Equal(t, 4, strings.Count(fifth.stdin, "- Answered by the orchestrator: Period. The worker had asked: Which mark should the greeting end with? Evidence, in your words: End every sentence a program prints with a period Why: The principle names the period.\n"))
	assert.Contains(t, fifth.stdin, "\n\nQuestions already answered for this task, oldest first:\n- Answered by the orchestrator: Period.")
	assert.NotContains(t, page(started, cookie, "/").body, "<article ")
}

func TestOrchestratorIsShownTheUsersOwnEarlierAnswer(t *testing.T) {
	turns, answers := advisers(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repository(t))
	begin(t, turns, id).print <- typed(greetingAsk)
	next(t, answers).print <- typed(`{"answer":"","quote":"","why":"Only you can say."}`)
	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)
	again := next(t, turns)
	stated := say(started, cookie, uuid.New().String(), periodRule)
	next(t, turns).print <- typed(`{"reply":"Kept as a principle.","tasks":[],"order":[],"principle":true}`)
	require.Equal(t, http.StatusSeeOther, await(t, stated).status)

	again.print <- typed(greetingAsk)

	assert.Contains(t, next(t, answers).stdin, "- Answered by the user: Period. The worker had asked: Which mark should the greeting end with? "+
		"Why this is yours to decide: Only you can say.\n\nThe worker's question:\n")
	// What was answered for one task is not shown for another.
	begin(t, turns, assign(t, started, cookie, "Sign the farewell", repository(t))).print <- typed(greetingAsk)
	assert.Contains(t, next(t, answers).stdin, "\n\nQuestions already answered for this task, oldest first:\n\nThe worker's question:\n")
}

func TestDecisionThatCannotBeLoggedIsNotMadeForTheUser(t *testing.T) {
	for _, test := range []struct {
		name string
		// result is what the worker returns; decided is the orchestrator turn that would settle it.
		result  string
		decided string
		card    string
	}{
		{"Answer", greetingAsk, `{"answer":"Period","quote":"End every sentence a program prints with a period","why":"The principle names the period."}`, "hq could not log the orchestrator&#39;s answer, so it did not give it. What went wrong: store entry"},
		{"Merge", greetingDone, passed, "Not merged: store entry"},
		{"SendBack", greetingDone, `{"meets":false,"nothing_extra":true,"low_risk":true,"certain":true,"why":"greet.go leaves the greeting bare."}`, "Not merged. The judge: greet.go leaves the greeting bare."},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns, answers := advisers(t)
			repo, _ := hub(t)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			stated := say(started, cookie, uuid.New().String(), periodRule)
			next(t, turns).print <- typed(`{"reply":"Kept as a principle.","tasks":[],"order":[],"principle":true}`)
			require.Equal(t, http.StatusSeeOther, await(t, stated).status)
			id := assign(t, started, cookie, greetingTask, repo)
			worker := begin(t, turns, id)
			commit(t, worker.dir, "greet.go", greetingCode)
			worker.print <- typed(test.result)
			// A worker's question is settled by the run that answers it, finished work by the judge.
			from := turns
			if test.result == greetingAsk {
				from = answers
			}
			deciding := next(t, from)
			log := filepath.Join(started.store, "asks")
			require.NoError(t, os.Chmod(log, 0o500))
			t.Cleanup(func() { _ = os.Chmod(log, 0o700) })

			deciding.print <- typed(test.decided)

			waitForCard(t, started, cookie, test.card)
			_, err := os.Stat(filepath.Join(repo, "greet.go"))
			require.ErrorIs(t, err, os.ErrNotExist)
			assert.Empty(t, turns)
		})
	}
}

func TestDecisionCardLinksItsTasksOpenPullRequest(t *testing.T) {
	for _, test := range []struct {
		name string
		// state is what the fake gh says of a pull request, and own whether that pull request is from this task's branch.
		state  string
		own    bool
		linked bool
	}{
		{"Open", "OPEN " + pullRequest, true, true},
		{"Merged", "MERGED " + pullRequest, true, false},
		{"Closed", "CLOSED " + pullRequest, true, false},
		{"None", "", true, false},
		{"AnotherTasks", "OPEN " + pullRequest, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			repo := repository(t)
			bare := origin(t, repo, "git@github.com:acme/greet.git")
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			id := assign(t, started, cookie, greetingTask, repo)
			worker := begin(t, turns, id)
			owner := id
			if !test.own {
				owner = uuid.New().String()
			}
			if test.state != "" {
				require.NoError(t, os.WriteFile(filepath.Join(bare, "gh.state."+owner), []byte(test.state+"\n"), 0o600))
			}

			worker.print <- typed(greetingAsk)

			waitForCard(t, started, cookie, "Which mark should the greeting end with?")
			queue := page(started, cookie, "/").body
			if test.linked {
				assert.Contains(t, queue, `<a class="review" href="`+pullRequest+`">Review on GitHub</a>`)
			} else {
				assert.NotContains(t, queue, "Review on GitHub")
			}
		})
	}
}

func TestMovedTaskKeepsItsBudget(t *testing.T) {
	// The orchestrator's reads and its summaries of cards come, in turn, on the second channel.
	turns, apart := fakes(t, summaryAsk, clarifyAsk)
	repo, other := repository(t), repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	earlier := assign(t, started, cookie, "Set the module up", other)
	next(t, apart).print <- typed(`{"questions":[]}`)
	setup := next(t, turns)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, earlier).status)
	stopped(t, setup)
	id := assign(t, started, cookie, greetingTask, repo)
	next(t, apart).print <- typed(`{"questions":[],"budget":6}`)
	begin(t, turns, id).print <- typed(`{"status":"needs_decision","report":"The greeting is not in this repository: it is in hq.","options":["Stop here"]}`)
	next(t, apart).print <- typed(`{"summary":"The greeting is in hq.","move":"` + other + `"}`)
	move := waitForCard(t, started, cookie, "The greeting is not in this repository")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {move}, "q0": {"Move this task to " + filepath.Base(other)}}).status)

	waitForCard(t, started, cookie, "You moved this task here from "+filepath.Base(repo)+", with the answers you gave there.")
	assert.Equal(t, 2, strings.Count(page(started, cookie, "/tasks").body, "<span>used 0 of 6 points</span>"))
}

func TestTaskTheOrchestratorMovesOnTheUsersWordsClosesAsItsCancel(t *testing.T) {
	turns, apart := fakes(t, summaryAsk, clarifyAsk)
	repo, other := repository(t), repository(t)
	store := t.TempDir()
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	earlier := assign(t, started, cookie, "Set the module up", other)
	next(t, apart).print <- typed(`{"questions":[]}`)
	setup := next(t, turns)
	require.Equal(t, http.StatusSeeOther, cancel(started, cookie, earlier).status)
	stopped(t, setup)
	id := assign(t, started, cookie, greetingTask, repo)
	next(t, apart).print <- typed(`{"questions":[]}`)
	begin(t, turns, id).print <- typed(`{"status":"needs_decision","report":"The greeting is not in this repository: it is in hq.","options":["Stop here"]}`)
	next(t, apart).print <- typed(`{"summary":"The greeting is in hq.","move":"` + other + `"}`)
	move := waitForCard(t, started, cookie, "The greeting is not in this repository")

	sent := say(started, cookie, uuid.New().String(), "Move the greeting task to "+other)
	next(t, turns).print <- typed(`{"reply":"Moved.","tasks":[],"answers":[{"card":"` + move + `","labels":["Move this task to ` + filepath.Base(other) + `"],"quote":"Move the greeting task"}]}`)
	require.Equal(t, http.StatusSeeOther, await(t, sent).status)

	// The task closes as one the orchestrator cancels by its number does, and its copy waits for the user's approval.
	waitForCard(t, started, cookie, "You moved this task here from "+filepath.Base(repo)+", with the answers you gave there.")
	stored, err := os.ReadFile(filepath.Join(store, "tasks", id+".md"))
	require.NoError(t, err)
	assert.Contains(t, string(stored), "by: orchestrator\nanswer: cancel\n")
}

func TestTaskToUnblockWorkHasTheBudgetTheOrchestratorGave(t *testing.T) {
	_, started, cookie, id, asked := unblocking(t)
	repo := strings.TrimPrefix(strings.Split(asked.stdin, "\n")[4], "- ")

	asked.print <- typed(`{"text":"Make the judge answer","dir":"` + repo + `","budget":3}`)

	waitForCard(t, started, cookie, "hq added a task to unblock this: Make the judge answer")
	require.NotEmpty(t, fixFor(t, started, id))
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>used 0 of 3 points</span>")
}

func TestQuestionIsLeftToTheUserWhenWhatWasAnsweredBeforeCannotBeRead(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	stated := say(started, cookie, uuid.New().String(), periodRule)
	next(t, turns).print <- typed(`{"reply":"Kept as a principle.","tasks":[],"order":[],"principle":true}`)
	require.Equal(t, http.StatusSeeOther, await(t, stated).status)
	id := assign(t, started, cookie, greetingTask, repository(t))
	require.NoError(t, os.WriteFile(filepath.Join(started.store, "asks", "torn.md"), []byte("no frontmatter"), 0o600))

	begin(t, turns, id).print <- typed(greetingAsk)

	waitForCard(t, started, cookie, "hq could not read the answers given before for this task, so the orchestrator did not "+
		"answer for you. What went wrong: entry torn has no frontmatter")
	assert.Empty(t, turns)
}

func TestAnswerToAWorkersQuestionIsHeldToByTheChecklistAndTheJudge(t *testing.T) {
	turns, lists := clerks(t)
	repo, bare := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	next(t, lists).print <- typed(checked)
	begin(t, turns, id).print <- typed(greetingAsk)
	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)

	// The checklist is written again from the user's words, which now hold their answer, and the worker is given it.
	list := next(t, lists)
	assert.Equal(t, "What the user wrote:\n"+greetingTask+"\n\nYour answer to the worker's question:\nPeriod\n\nWrite the checklist for this task.\n", list.stdin)
	list.print <- typed(`{"criteria":["` + periodItem + `"]}`)
	again := next(t, turns)
	assert.Equal(t, "Period\n\nhq checks your finished work against this list:\n- "+periodItem, again.stdin)
	assert.Contains(t, page(started, cookie, "/tasks").body, "<li>"+periodItem+"</li>")
	commit(t, again.dir, "greet.go", "package greet\n\nconst Greeting = \"Hello.\"\n")
	again.print <- typed(greetingDone)

	judge := next(t, turns)
	assert.Contains(t, judge.stdin, "What the user wrote:\n"+greetingTask+"\n\nYour answer to the worker's question:\nPeriod\n\n"+
		"The checklist the orchestrator wrote from it, which the worker was given:\n- "+periodItem+"\n\nThe diff,")
	judge.print <- typed(`{"meets":true,"nothing_extra":true,"low_risk":true,"certain":true,"why":"greet.go ends the greeting with a period.","criteria":[{"criterion":"period","met":true}]}`)
	require.Eventually(t, func() bool { return strings.Contains(calls(t, bare), "pr merge hq/"+id+" ") }, patience, tick)
	// A worker whose session is gone starts again from the task, which holds the answer too.
	stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
	require.NoError(t, err)
	assert.Contains(t, string(stored), greetingTask+"\n\nYour answer to the worker's question:\nPeriod\n")
}

func TestCardClosesItsTaskWithNoWorkerTurnAndNoChecklist(t *testing.T) {
	for _, test := range []struct {
		name string
		// read is whether the run that reads the task comes to the test on apart, with the runs that write its checklist.
		read bool
		// show brings up the card from a task just added and returns the card's id.
		show   func(t *testing.T, turns, apart <-chan turn, started site, cookie, id string) string
		answer url.Values
	}{
		{"QuestionCloseTask", true, showQuestion, url.Values{"q0": {"Close task"}}},
		{"DecisionCloseTask", false, showDecision, url.Values{"q0": {"Close task"}}},
		{"ReviewCloseTask", false, showReview, url.Values{"q0": {"Close task"}}},
		{"FailureCloseTask", false, showFailure, url.Values{"q0": {"Close task"}}},
		{"QuestionTyped", true, showQuestion, url.Values{"q0other": {"close this task its reachable now"}}},
		{"DecisionTyped", false, showDecision, url.Values{"q0other": {"close this task its reachable now"}}},
		{"ReviewTyped", false, showReview, url.Values{"q0other": {"Cancel the task, it works now"}}},
		{"FailureTyped", false, showFailure, url.Values{"q0other": {"close the task, it is not needed"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			kinds := []string{criteriaAsk}
			if test.read {
				kinds = append(kinds, clarifyAsk)
			}
			turns, apart := fakes(t, kinds...)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			id := assign(t, started, cookie, greetingTask, repository(t))
			shown := test.show(t, turns, apart, started, cookie, id)
			// Close task sits apart from the card's answers, in a form of its own that asks once more.
			queue := page(started, cookie, "/").body
			assert.NotContains(t, queue, `<button name="q0" value="Close task">`)
			assert.Contains(t, queue, `<summary>Close this task</summary>`+"\n    "+`<form method="post" action="/answer"><input type="hidden" name="id" value="`+shown+`"><p>Ends the task. Its other cards go with it.</p><button name="q0" value="Close task" class="stop">Close task #1</button></form>`)

			test.answer.Set("id", shown)
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, test.answer).status)

			require.Eventually(t, func() bool {
				return strings.Contains(page(started, cookie, "/tasks").body, "<span>canceled ")
			}, patience, tick)
			stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
			require.NoError(t, err)
			assert.Contains(t, string(stored), "answer: cancel\n")
			assert.NotContains(t, string(stored), "You answered")
			assert.NotContains(t, string(stored), "Changes you asked for")
			assert.NotContains(t, string(stored), "Your answer to the worker's question")
			assert.NotContains(t, page(started, cookie, "/").body, "<article ")
			assert.Empty(t, turns)
			assert.Empty(t, apart)
		})
	}
}

func TestAnswerThatDoesNotAskToCloseTheTaskGoesToTheChecklistAndTheWorker(t *testing.T) {
	turns, lists := clerks(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repository(t))
	asked := showDecision(t, turns, lists, started, cookie, id)

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0other": {"Do not close the task, end it with a period"}}).status)

	list := next(t, lists)
	assert.Contains(t, list.stdin, "Your answer to the worker's question:\nDo not close the task, end it with a period\n")
	list.print <- typed(`{"criteria":["` + periodItem + `"]}`)
	again := next(t, turns)
	assert.Contains(t, again.flags, "--resume\n"+id+"\n")
	assert.NotContains(t, page(started, cookie, "/tasks").body, "<span>canceled ")
}

func TestReviewAnswerThatAsksOnlyToMergeIsAccept(t *testing.T) {
	for _, test := range []string{
		"squash and merge",
		"Squash and merge.",
		"please merge it",
		"Accept the fix then merge the pr for this task after rebasing into main",
	} {
		t.Run(test, func(t *testing.T) {
			identity(t)
			turns := agents(t)
			repo := repository(t)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			id := assign(t, started, cookie, greetingTask, repo)
			worker := begin(t, turns, id)
			commit(t, worker.dir, "greeting.txt", "Hello!\n")
			worker.print <- typed(greetingDone)
			review := waitForCard(t, started, cookie, "Not merged: no GitHub Actions workflow checks this work")
			// The repository's branch moves on while the card waits. The merge brings the work up to date with it first.
			commit(t, repo, "notes.txt", "Written while the card waited.\n")

			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0other": {test}}).status)

			require.Eventually(t, func() bool {
				return strings.Contains(page(started, cookie, "/tasks").body, "<span>merged ")
			}, patience, tick)
			for _, name := range []string{"greeting.txt", "notes.txt"} {
				_, err := os.Stat(filepath.Join(repo, name))
				require.NoError(t, err)
			}
			stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
			require.NoError(t, err)
			assert.NotContains(t, string(stored), "Changes you asked for")
			assert.NotContains(t, page(started, cookie, "/").body, "<article ")
			assert.Empty(t, turns)
		})
	}
}

func TestReviewAnswerThatAsksForAChangeThenAMergeMergesWithNoCard(t *testing.T) {
	for _, test := range []struct {
		// answer is typed on the review card, and change what of it goes to the worker.
		name, answer, change string
		// github is whether the repository is on GitHub with a workflow, and flag the method its pull request is merged by.
		github bool
		flag   string
	}{
		{"NoWorkflow", "End the greeting with a period and then merge", "End the greeting with a period", false, ""},
		{"Qualified", "End the greeting with a period now. Accept and merge it into main", "End the greeting with a period now", false, ""},
		{"GitHubSquash", "End the greeting with a period, then squash and merge the pull request", "End the greeting with a period", true, "--squash"},
	} {
		t.Run(test.name, func(t *testing.T) {
			identity(t)
			turns := agents(t)
			repo, bare := repository(t), ""
			if test.github {
				repo, bare = hub(t)
			}
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			id := assign(t, started, cookie, greetingTask, repo)
			worker := begin(t, turns, id)
			commit(t, worker.dir, "greeting.txt", "Hello!\n")
			worker.print <- typed(greetingDone)
			finding := "Not merged: no GitHub Actions workflow checks this work"
			if test.github {
				next(t, turns).print <- typed(`{}`)
				finding = "Not merged. The judge gave no full verdict: "
			}
			review := waitForCard(t, started, cookie, finding)

			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0other": {test.answer}}).status)

			// Only the change goes to the worker.
			resumed := next(t, turns)
			assert.Contains(t, resumed.flags, "--resume\n"+id+"\n")
			assert.Equal(t, test.change, strings.TrimSpace(resumed.stdin))
			stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
			require.NoError(t, err)
			assert.Contains(t, string(stored), "Changes you asked for:\n"+test.change+"\n")
			commit(t, resumed.dir, "greeting.txt", "Hello.\n")
			resumed.print <- typed(greetingDone)
			next(t, turns).print <- typed(passed)

			require.Eventually(t, func() bool {
				return strings.Contains(page(started, cookie, "/tasks").body, "<span>merged ")
			}, patience, tick)
			if test.github {
				assert.Contains(t, calls(t, bare), "pr merge hq/"+id+" "+test.flag+" --match-head-commit ")
			} else {
				merged, err := os.ReadFile(filepath.Join(repo, "greeting.txt"))
				require.NoError(t, err)
				assert.Equal(t, "Hello.\n", string(merged))
			}
			assert.NotContains(t, page(started, cookie, "/").body, "<article ")
			assert.Empty(t, turns)
		})
	}
}

func TestReviewAnswerThatOnlyMentionsAMergeGoesToTheWorker(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repository(t))
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")
	worker.print <- typed(greetingDone)
	review := waitForCard(t, started, cookie, "Not merged: no GitHub Actions workflow checks this work")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0other": {"End it with a period and do not merge"}}).status)

	resumed := next(t, turns)
	assert.Equal(t, "End it with a period and do not merge", strings.TrimSpace(resumed.stdin))
	commit(t, resumed.dir, "greeting.txt", "Hello.\n")
	resumed.print <- typed(greetingDone)
	waitForCard(t, started, cookie, "Not merged: no GitHub Actions workflow checks this work")
	assert.NotContains(t, page(started, cookie, "/tasks").body, "<span>merged ")
}

// showQuestion has the orchestrator's read of the task ask what it means on a question card, and returns the card's id.
func showQuestion(t *testing.T, _, reads <-chan turn, started site, cookie, _ string) string {
	t.Helper()
	next(t, reads).print <- typed(`{"questions":[{"question":"Which mark should the greeting end with?","options":["Period","Exclamation mark"],"quote":"","why":"","important":true}]}`)
	return waitForCard(t, started, cookie, `<p class="lead">Which mark should the greeting end with?</p>`,
		`<button name="q0" value="Period" class="recommended">Period <em>Recommended</em></button>`)
}

// showDecision has the worker ask which mark to use on a decision card, once its checklist is written, and returns the card's id.
func showDecision(t *testing.T, turns, lists <-chan turn, started site, cookie, id string) string {
	t.Helper()
	next(t, lists).print <- typed(checked)
	begin(t, turns, id).print <- typed(greetingAsk)
	return waitForCard(t, started, cookie, "Which mark should the greeting end with?")
}

// showReview has the worker finish work that nothing tests, which comes to the user on a review card, and returns the card's id.
func showReview(t *testing.T, turns, lists <-chan turn, started site, cookie, id string) string {
	t.Helper()
	next(t, lists).print <- typed(checked)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")
	worker.print <- typed(greetingDone)
	return waitForCard(t, started, cookie, "Not merged: no GitHub Actions workflow checks this work")
}

// showFailure has the worker stop without finishing or asking, which comes to the user on a failure card, and returns
// the card's id.
func showFailure(t *testing.T, turns, lists <-chan turn, started site, cookie, id string) string {
	t.Helper()
	next(t, lists).print <- typed(checked)
	begin(t, turns, id).print <- typed(`{"status":"blocked","report":"Waiting on CI","options":[]}`)
	return waitForCard(t, started, cookie, "The worker stopped without finishing its work or asking you anything.")
}
