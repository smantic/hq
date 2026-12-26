package hq_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkerHasAScratchDirectoryInItsWorktreeThatNeverReachesTheCommit(t *testing.T) {
	turns := agents(t)
	repo, _ := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	_, settings, _ := strings.Cut(worker.flags, "--settings\n")
	settings, _, _ = strings.Cut(settings, "\n")
	var given struct {
		Env map[string]string `json:"env"`
	}
	require.NoError(t, json.Unmarshal([]byte(settings), &given))
	// Inside the worktree, the directory the worker runs in and may already write to. No other directory is added.
	scratch := filepath.Join(worker.dir, ".hq-scratch")
	assert.Equal(t, map[string]string{"TMPDIR": scratch}, given.Env)
	assert.NotContains(t, worker.flags, "--add-dir")
	info, err := os.Stat(scratch)
	require.NoError(t, err)
	assert.True(t, info.IsDir())

	// A worker that adds everything it made still commits only its work.
	require.NoError(t, os.WriteFile(filepath.Join(scratch, "build.log"), []byte("ok\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(worker.dir, "greet.go"), []byte(greetingCode), 0o600))
	require.NoError(t, exec.Command("git", "-C", worker.dir, "add", "-A").Run())
	require.NoError(t, exec.Command("git", "-C", worker.dir, "-c", "user.name=test", "-c", "user.email=test@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "-q", "-m", "greet").Run())
	committed, err := exec.Command("git", "-C", worker.dir, "show", "--name-only", "--format=", "HEAD").Output()
	require.NoError(t, err)
	assert.Equal(t, "greet.go\n", string(committed))
	worker.print <- typed(greetingDone)

	judge := next(t, turns)
	assert.NotContains(t, judge.stdin, ".hq-scratch")
	judge.print <- typed(passed)
}

func TestHooksAWorkerPutsInItsCloneNeverRunInHq(t *testing.T) {
	turns := agents(t)
	repo, bare := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greet.go", greetingCode)
	// The worker writes a hook for each git command that merges, commits, checks out or pushes, in the git folder its worktree uses.
	ran := filepath.Join(t.TempDir(), "ran")
	folder, err := exec.Command("git", "-C", worker.dir, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	require.NoError(t, err)
	for _, name := range []string{"post-merge", "pre-merge-commit", "pre-commit", "post-commit", "post-checkout", "post-rewrite", "pre-push", "reference-transaction"} {
		require.NoError(t, os.WriteFile(filepath.Join(strings.TrimSpace(string(folder)), "hooks", name), []byte("#!/bin/sh\necho "+name+" >> "+ran+"\n"), 0o700))
	}

	worker.print <- typed(greetingDone)
	next(t, turns).print <- typed(passed)

	require.Eventually(t, func() bool {
		stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
		return err == nil && strings.Contains(string(stored), "by: orchestrator\nanswer: Accept\n")
	}, patience, tick)
	assert.Contains(t, calls(t, bare), "pr merge hq/"+id+" ")
	// hq merged and pushed the work from the repository, and only fetched it from the worker's clone.
	assert.NoFileExists(t, ran)
}

func TestCloneThatCouldNotBeMadeIsMadeOnRetry(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	store := t.TempDir()
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	id := uuid.New().String()
	// A folder already stands where the task's worktree goes, so the clone cannot be moved there.
	blocked := filepath.Join(store, "work", id)
	require.NoError(t, os.MkdirAll(filepath.Join(blocked, "left"), 0o700))

	added := request(context.Background(), http.MethodPost, started.url+"/tasks", "Cookie", cookie, url.Values{"id": {id}, "text": {greetingTask}, "dir": {repo}}.Encode())
	require.NoError(t, added.err)
	require.Equal(t, http.StatusSeeOther, added.status)

	next(t, turns).print <- typed(`{"text":"","dir":""}`)
	failed := waitForCard(t, started, cookie, "clone the repository")
	require.NoError(t, os.RemoveAll(blocked))
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {failed}, "q0": {"Retry"}}).status)

	// The branch made the first time is used again, and the clone is made in its place.
	worker := begin(t, turns, id)
	assert.Equal(t, blocked, worker.dir)
	branch, err := exec.Command("git", "-C", worker.dir, "branch", "--show-current").Output()
	require.NoError(t, err)
	assert.Equal(t, "hq/"+id+"\n", string(branch))
}

func TestWorkerWhoseSessionWasLostStartsAFreshOne(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repository(t))
	lost := "exit:1\nNo conversation found with session ID: " + id
	// Each fresh session that fails is followed by a resume, then a fresh session given the task again, three times in all.
	for range 3 {
		resumed := next(t, turns)
		require.Contains(t, resumed.flags, "--resume\n"+id+"\n")
		resumed.print <- lost
		fresh := next(t, turns)
		require.Contains(t, fresh.flags, "--session-id\n"+id+"\n")
		assert.Equal(t, greetingTask, fresh.stdin)
		fresh.print <- "exit:1"
	}
	asked := next(t, turns)
	assert.Contains(t, asked.stdin, "\nthe worker's turn failed: the session was lost and a fresh one was tried 3 times: claude: exit status 1: No conversation found with session ID: "+id)
	asked.print <- typed(`{"text":"","dir":""}`)
	failed := waitForCard(t, started, cookie, "the session was lost and a fresh one was tried 3 times")
	assert.Empty(t, turns)

	// A fresh session that starts is the worker's turn, and its work is reviewed.
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {failed}, "q0": {"Retry"}}).status)
	resumed := next(t, turns)
	resumed.print <- lost
	fresh := next(t, turns)
	require.Contains(t, fresh.flags, "--session-id\n"+id+"\n")
	commit(t, fresh.dir, "greeting.txt", "Hello!\n")
	fresh.print <- typed(greetingDone)
	waitForCard(t, started, cookie, "The greeting ends with an exclamation mark.")
}

func TestTaskOnGitHubStartsFromWhatOriginHolds(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	bare := origin(t, repo, "git@github.com:acme/greet.git")
	// Another clone has merged work into origin since this checkout was last pulled, and this one holds a commit not pushed.
	other := t.TempDir()
	require.NoError(t, exec.Command("git", "clone", "-q", "-b", "main", bare, other).Run())
	commit(t, other, "merged.txt", "from an earlier task\n")
	require.NoError(t, exec.Command("git", "-C", other, "push", "-q", "origin", "main").Run())
	commit(t, repo, "notes.txt", "not pushed yet\n")
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	id := assign(t, started, cookie, greetingTask, repo)

	worker := begin(t, turns, id)
	_, err := os.Stat(filepath.Join(worker.dir, "merged.txt"))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(worker.dir, "notes.txt"))
	require.ErrorIs(t, err, os.ErrNotExist)
	// The branch follows nothing on origin, so the worker is not told it is behind.
	_, err = exec.Command("git", "-C", worker.dir, "rev-parse", "--abbrev-ref", "hq/"+id+"@{upstream}").Output()
	require.Error(t, err)
	// The clone's main is the one its work merges into, origin's and not the checkout's own, also after a fetch.
	require.NoError(t, exec.Command("git", "-C", worker.dir, "fetch", "-q", "origin").Run())
	theirs, err := exec.Command("git", "-C", bare, "rev-parse", "main").Output()
	require.NoError(t, err)
	seen, err := exec.Command("git", "-C", worker.dir, "rev-parse", "refs/remotes/origin/main").Output()
	require.NoError(t, err)
	assert.Equal(t, string(theirs), string(seen))

	// A clone set to fetch the checkout's own branches, as one could be made before, shows origin's again at the next turn.
	require.NoError(t, exec.Command("git", "-C", worker.dir, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*").Run())
	require.NoError(t, exec.Command("git", "-C", worker.dir, "fetch", "-q", "origin").Run())
	require.NoError(t, os.WriteFile(filepath.Join(worker.dir, "draft.txt"), []byte("draft\n"), 0o600))
	worker.print <- typed(greetingDone)
	assert.Contains(t, next(t, turns).stdin, "the worker left 1 file uncommitted")
	seen, err = exec.Command("git", "-C", worker.dir, "rev-parse", "refs/remotes/origin/main").Output()
	require.NoError(t, err)
	assert.Equal(t, string(theirs), string(seen))
}

func TestWorkersQuestionPushesNothing(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	bare := origin(t, repo, "git@github.com:acme/greet.git")
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greeting.txt", "Hello\n")

	worker.print <- typed(greetingAsk)

	// Only work the worker calls finished is put up for review.
	waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	assert.Error(t, exec.Command("git", "-C", bare, "rev-parse", "--verify", "-q", "refs/heads/hq/"+id).Run())
	assert.NotContains(t, page(started, cookie, "/").body, "Review on GitHub")
}

func TestWorkersOptionShowsWithoutTheWordRecommended(t *testing.T) {
	for _, test := range []struct {
		name, option, shown string
	}{
		{"before it, with a colon", "Recommended: Period", "Period"},
		{"after it, in brackets", "Period (recommended)", "Period"},
		{"before it, in brackets", "(Recommended) Period", "Period"},
		{"after it, with a dash", "Period - recommended", "Period"},
		{"as a word of the answer itself", "Recommended settings", "Recommended settings"},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			worker := begin(t, turns, assign(t, started, cookie, greetingTask, repository(t)))

			worker.print <- needs(t, "Which mark should the greeting end with?", test.option, "Exclamation mark")

			// The card marks its own recommendation, so the worker's word for it would say so twice.
			waitForCard(t, started, cookie, `<button name="q0" value="`+test.shown+`">`+test.shown+`</button>`)
		})
	}
}

func TestWorkerThatAsksForASecretIsToldOnlyItsId(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	vault := bitwarden(t)
	t.Setenv("BWS_ACCESS_TOKEN", "bitwarden token")
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)

	// A worker that names no secret is told to name one, and hq makes none.
	worker.print <- typed(`{"status":"needs_secret","report":"","options":[]}`)
	worker = next(t, turns)
	assert.Equal(t, "Name the secret you need in secret, then return status needs_secret again.", worker.stdin)
	_, err := os.Stat(vault + ".calls")
	require.ErrorIs(t, err, os.ErrNotExist)

	worker.print <- typed(greetingSecret)
	worker = next(t, turns)
	assert.True(t, strings.HasPrefix(worker.stdin, "hq made the secret GREETING_KEY in the user's Bitwarden. "+
		"Its id is s-1, in the organization o-1 and the project p-1. "))
	value, err := os.ReadFile(vault + ".value")
	require.NoError(t, err)
	made := strings.TrimSpace(string(value))
	assert.Len(t, made, 26)
	assert.NotContains(t, worker.stdin, made)
	token, err := os.ReadFile(vault + ".token")
	require.NoError(t, err)
	assert.Equal(t, "bitwarden token\n", string(token))
	asked, err := os.ReadFile(vault + ".calls")
	require.NoError(t, err)
	assert.Contains(t, string(asked), "\nsecret create GREETING_KEY "+made+" p-1 --note Made by hq for task "+id+". --output json\n")

	// Asked again, hq finds the secret it made for this task by its note, and makes no second.
	worker.print <- typed(greetingSecret)
	worker = next(t, turns)
	assert.Contains(t, worker.stdin, "Its id is s-1, ")
	asked, err = os.ReadFile(vault + ".calls")
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(asked), "secret create"))
	stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
	require.NoError(t, err)
	assert.Contains(t, string(stored), "secrets:\n    - GREETING_KEY\n")
}

func TestSecretHqCannotMakeIsACardWithRetry(t *testing.T) {
	for _, test := range []struct {
		name string
		// file is the fake bws's file that makes it fail, with what it holds.
		file, holds, card string
	}{
		{
			"Bitwarden refuses the token", "fail", "Error: Access token is not in a valid format",
			"hq could not read the secrets in your Bitwarden: bws: exit status 1: Error: Access token is not in a valid format",
		},
		{
			"the token reaches two projects", "projects", `[{"id":"p-1"},{"id":"p-2"}]`,
			"hq could not make the secret GREETING_KEY in your Bitwarden: " +
				"its access token reaches 2 projects, and hq makes secrets only where it reaches one",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			repo := repository(t)
			vault := bitwarden(t)
			require.NoError(t, os.WriteFile(vault+"."+test.file, []byte(test.holds), 0o600))
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			id := assign(t, started, cookie, greetingTask, repo)
			worker := begin(t, turns, id)

			worker.print <- typed(greetingSecret)

			card := waitForCard(t, started, cookie, test.card)
			assert.Contains(t, page(started, cookie, "/").body, `value="Retry"`)
			assert.Empty(t, turns)
			// Retry runs the worker's turn again, and a secret made then is told to the worker as before.
			require.NoError(t, os.Remove(vault+"."+test.file))
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {card}, "q0": {"Retry"}}).status)
			worker = next(t, turns)
			worker.print <- typed(greetingSecret)
			worker = next(t, turns)
			assert.Contains(t, worker.stdin, "Its id is s-1, ")
		})
	}
}

func TestWorkerIsGivenWhatIsLeftOfItsRepositorysShare(t *testing.T) {
	turns := agents(t)
	repo, week := repository(t), time.Now().Add(72*time.Hour).Truncate(time.Second).UTC()
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	// A repository with no share runs its workers without a cap.
	assert.NotContains(t, worker.flags, "--max-budget-usd")
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, repo, "", "10").status)

	// The weekly limit moved from 20% to 22% while the worker ran, which cost a dollar.
	worker.print <- limits(0.2, week) + "\n" + limits(0.22, week) + "\n" + costing(greetingAsk, "1")

	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
	require.NoError(t, err)
	assert.Contains(t, string(stored), "used: 2\n")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)
	again := next(t, turns)
	// 8 points are left of the share, and a point has cost 50 cents.
	assert.Contains(t, again.flags, "--max-budget-usd\n4.00\n")
	// A run that says nothing of the weekly limit leaves what the task used as it was.
	again.print <- costing(greetingAsk, "1.5")
	latest := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.NotEqual(t, asked, latest)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {latest}, "q0": {"Period"}}).status)
	// 8 points are still left, and the 2 points measured have now cost $1.50.
	assert.Contains(t, next(t, turns).flags, "--max-budget-usd\n6.00\n")
}

func TestRepositoryWithItsShareUsedUpWaitsForItsWeekToEnd(t *testing.T) {
	turns, checks := readers(t)
	repo, week := repository(t), time.Now().Add(72*time.Hour).Truncate(time.Second).UTC()
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	clear := typed(`{"questions":[]}`)
	id := assign(t, started, cookie, greetingTask, repo)
	next(t, checks).print <- clear
	begin(t, turns, id).print <- limits(0.1, week) + "\n" + limits(0.16, week) + "\n" + costing(greetingAsk, "3")
	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, repo, "", "5").status)

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)

	// The share is used up, so the task waits for the week to end, with no card.
	waits := "starts " + week.Local().Format("Jan 2 at 3:04 PM")
	require.Eventually(t, func() bool { return strings.Contains(page(started, cookie, "/tasks").body, waits) }, patience, tick)
	assert.Contains(t, page(started, cookie, "/").body, "Nothing is waiting on you.")
	assert.Empty(t, turns)
	// The share is the repository's: another task there waits too. The orchestrator read it once, before it was held back.
	second := assign(t, started, cookie, "Second task", repo)
	next(t, checks).print <- clear
	require.Eventually(t, func() bool { return strings.Count(page(started, cookie, "/tasks").body, waits) == 2 }, patience, tick)
	assert.Empty(t, turns)
	assert.Empty(t, checks)
	// Raised, the turn that was held back runs with the answer it carried, and the second task starts.
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, repo, "5", "20").status)
	var again turn
	// Three runs: the first task's turn, and the second task's resume that finds no session, then its new session.
	for range 3 {
		run := next(t, turns)
		switch {
		case strings.Contains(run.flags, "--resume\n"+id+"\n"):
			again = run
		case strings.Contains(run.flags, "--resume\n"+second+"\n"):
			run.print <- ""
		}
	}
	assert.Equal(t, "Period", again.stdin)
	assert.NotContains(t, page(started, cookie, "/tasks").body, waits)
}

func TestWorkerStoppedAtItsTurnCapRaisesACardWithRetry(t *testing.T) {
	const capped = `stopped:{"is_error":true,"subtype":"error_max_turns","result":"","total_cost_usd":0.5}`
	for _, test := range []struct {
		name string
		// run returns the run that reaches the cap: the one that starts the session, or a later turn of it.
		run func(t *testing.T, turns <-chan turn, started site, cookie, id string) turn
	}{
		// The resume finds no session, as Claude Code says it, and the run that starts one reaches the cap. It is not started afresh again.
		{"FirstRun", func(t *testing.T, turns <-chan turn, _ site, _, id string) turn {
			next(t, turns).print <- "exit:1\nNo conversation found with session ID: " + id
			created := next(t, turns)
			require.Contains(t, created.flags, "--session-id\n"+id+"\n")
			return created
		}},
		{"LaterTurn", func(t *testing.T, turns <-chan turn, started site, cookie, id string) turn {
			begin(t, turns, id).print <- typed(`{"status":"needs_decision","report":"Which mark?","options":["!","."]}`)
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {waitForCard(t, started, cookie, "Which mark?")}, "q0": {"!"}}).status)
			return next(t, turns)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			id := assign(t, started, cookie, greetingTask, repository(t))
			run := test.run(t, turns, started, cookie, id)
			assert.Contains(t, run.flags, "--max-turns\n1000\n")

			run.print <- capped

			// The worker's own run went on that long: no task is added to put hq right, and Retry runs the same turn on.
			failed := waitForCard(t, started, cookie, "the run was stopped: it reached 1000 turns, the most hq gives one run of a worker")
			assert.Empty(t, turns)
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {failed}, "q0": {"Retry"}}).status)
			again := next(t, turns)
			assert.Contains(t, again.flags, "--resume\n"+id+"\n")
			if test.name == "LaterTurn" {
				assert.Equal(t, run.stdin, again.stdin)
			}
		})
	}
}

func TestWorkerStoppedAtItsShareWaitsForItsWeekToEnd(t *testing.T) {
	turns := agents(t)
	repo, week := repository(t), time.Now().Add(72*time.Hour).Truncate(time.Second).UTC()
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	begin(t, turns, id).print <- limits(0.1, week) + "\n" + limits(0.12, week) + "\n" + costing(greetingAsk, "1")
	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, repo, "", "10").status)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)
	run := next(t, turns)
	require.Contains(t, run.flags, "--max-budget-usd\n4.00\n")

	run.print <- "stopped:" + limits(0.12, week) + "\n" + limits(0.2, week) + "\n" + `{"is_error":true,"subtype":"error_max_budget_usd","result":"","total_cost_usd":5}`

	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "starts "+week.Local().Format("Jan 2 at 3:04 PM"))
	}, patience, tick)
	assert.Contains(t, page(started, cookie, "/").body, "Nothing is waiting on you.")
	stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
	require.NoError(t, err)
	assert.Contains(t, string(stored), "spent: 5\n")
	assert.Contains(t, string(stored), "used: 10\n")
	// The session exists, so no second run is started in its place.
	assert.Empty(t, turns)
}

func TestWorkerIsGivenTheLesserOfWhatIsLeftOfItsBudgetAndOfItsShare(t *testing.T) {
	turns, checks := readers(t)
	repo, week := repository(t), time.Now().Add(72*time.Hour).Truncate(time.Second).UTC()
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	next(t, checks).print <- typed(`{"questions":[],"budget":10}`)
	worker := begin(t, turns, id)
	// No point has been measured yet, so the first run has no cap. It uses 2 points, at a dollar.
	assert.NotContains(t, worker.flags, "--max-budget-usd")
	worker.print <- limits(0.2, week) + "\n" + limits(0.22, week) + "\n" + costing(greetingAsk, "1")
	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)

	// 8 points are left of the budget, a point has cost 50 cents, and the repository has no share.
	again := next(t, turns)
	assert.Contains(t, again.flags, "--max-budget-usd\n4.00\n")
	again.print <- costing(greetingAsk, "1")
	latest := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.NotEqual(t, asked, latest)
	// A share of 5 points, 2 of them used, leaves 3: less than the budget's 8.
	require.Equal(t, http.StatusSeeOther, allot(started, cookie, repo, "", "5").status)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {latest}, "q0": {"Period"}}).status)
	assert.Contains(t, next(t, turns).flags, "--max-budget-usd\n1.50\n")
}

func TestTaskThatUsedItsBudgetAsksForMore(t *testing.T) {
	for _, test := range []struct {
		name string
		// answer is the card's form: the option tapped, or the words typed.
		answer url.Values
		// limit is the next run's --max-budget-usd. Empty, the task closes.
		limit string
	}{
		{"TheRecommendedPoints", url.Values{"q0": {"Add 2 points"}}, "1.00"},
		{"TypedPoints", url.Values{"q0other": {"5"}}, "2.50"},
		{"Close", url.Values{"q0": {"Close task"}}, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns, checks := readers(t)
			repo, week := repository(t), time.Now().Add(72*time.Hour).Truncate(time.Second).UTC()
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			device := newPhone(t, http.StatusCreated)
			require.Equal(t, http.StatusNoContent, subscribe(started, cookie, device.subscription()).status)
			id := assign(t, started, cookie, greetingTask, repo)
			next(t, checks).print <- typed(`{"questions":[],"budget":2}`)
			// The first run uses 2 points, at a dollar: the whole budget.
			begin(t, turns, id).print <- limits(0.2, week) + "\n" + limits(0.22, week) + "\n" + costing(greetingAsk, "1")
			asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)

			spent := waitForCard(t, started, cookie, `<p class="lead">Add points to this task? It has used its budget: 2 of 2 points.</p>`,
				"<legend>How many points? Its worker goes on with them. Pick an answer, or type another number.</legend>",
				`<button name="q0" value="Add 2 points" class="recommended">Add 2 points <em>Recommended</em></button>`)
			assert.Empty(t, turns)
			// The phone is asked the card's one question.
			require.Eventually(t, func() bool { return len(device.received()) == 2 }, patience, tick)
			assert.Equal(t, "Add points to this task?", device.open(t, device.received()[1].body)["body"])
			test.answer.Set("id", spent)
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, test.answer).status)

			if test.limit == "" {
				require.Eventually(t, func() bool { return strings.Contains(page(started, cookie, "/tasks").body, "<span>canceled ") }, patience, tick)
				assert.Empty(t, turns)
				return
			}
			// The same turn runs again, with what is left once the points are added.
			again := next(t, turns)
			assert.Contains(t, again.flags, "--resume\n"+id+"\n")
			assert.Contains(t, again.flags, "--max-budget-usd\n"+test.limit+"\n")
			assert.Equal(t, "Period", again.stdin)
		})
	}
}

func TestBudgetOfOnePointIsWrittenInTheSingular(t *testing.T) {
	turns, checks := readers(t)
	repo, week := repository(t), time.Now().Add(72*time.Hour).Truncate(time.Second).UTC()
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	next(t, checks).print <- typed(`{"questions":[],"budget":1}`)
	// The first run uses 2 points, at a dollar: more than the budget of 1.
	begin(t, turns, id).print <- limits(0.2, week) + "\n" + limits(0.22, week) + "\n" + costing(greetingAsk, "1")
	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)

	waitForCard(t, started, cookie, `<p class="lead">Add points to this task? It has used its budget: 2 of 1 point.</p>`,
		`<button name="q0" value="Add 1 point" class="recommended">Add 1 point <em>Recommended</em></button>`)
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>used 2 of 1 point</span>")
}

func TestWorkerStoppedAtItsBudgetAsksForMore(t *testing.T) {
	turns, checks := readers(t)
	repo, week := repository(t), time.Now().Add(72*time.Hour).Truncate(time.Second).UTC()
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	next(t, checks).print <- typed(`{"questions":[],"budget":10}`)
	begin(t, turns, id).print <- limits(0.2, week) + "\n" + limits(0.22, week) + "\n" + costing(greetingAsk, "1")
	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)
	run := next(t, turns)
	require.Contains(t, run.flags, "--max-budget-usd\n4.00\n")

	// Claude Code stops the run at its cap. The session has cost $4.90, $3.90 of it in this run, as 7.8 points moved.
	run.print <- "stopped:" + limits(0.22, week) + "\n" + limits(0.298, week) + "\n" + `{"is_error":true,"subtype":"error_max_budget_usd","result":"","total_cost_usd":4.9}`

	// The task has used its budget, by Claude Code's count, and asks for more rather than waiting for the week.
	waitForCard(t, started, cookie, "It has used its budget: 10 of 10 points.")
	assert.NotContains(t, page(started, cookie, "/tasks").body, "starts ")
	assert.Empty(t, turns)
}

func TestRunOfASessionStartedAfreshCountsInFull(t *testing.T) {
	turns := agents(t)
	repo, week := repository(t), time.Now().Add(72*time.Hour).Truncate(time.Second).UTC()
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	// Each run costs 50 cents a point. The first costs a dollar.
	begin(t, turns, id).print <- limits(0.2, week) + "\n" + limits(0.22, week) + "\n" + costing(greetingAsk, "1")
	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)
	// The session was lost. The fresh one costs 50 cents in its first run, and a resumed run of it 50 cents more.
	next(t, turns).print <- "exit:1\nNo conversation found with session ID: " + id
	fresh := next(t, turns)
	require.Contains(t, fresh.flags, "--session-id\n"+id+"\n")
	fresh.print <- limits(0.22, week) + "\n" + limits(0.23, week) + "\n" + costing(greetingAsk, "0.5")
	latest := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.NotEqual(t, asked, latest)
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {latest}, "q0": {"Period"}}).status)

	next(t, turns).print <- limits(0.23, week) + "\n" + limits(0.24, week) + "\n" + costing(greetingAsk, "1")

	last := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.NotEqual(t, latest, last)
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>used 4 points</span>")
}

func TestFreshSessionThatCouldNotStartLeavesTheCostOfTheSessionAsItWas(t *testing.T) {
	turns := agents(t)
	repo, week := repository(t), time.Now().Add(72*time.Hour).Truncate(time.Second).UTC()
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	// Each run costs 50 cents a point. The first costs a dollar.
	begin(t, turns, id).print <- limits(0.2, week) + "\n" + limits(0.22, week) + "\n" + costing(greetingAsk, "1")
	asked := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {asked}, "q0": {"Period"}}).status)
	// The resume fails before it costs anything, and the fresh session cannot start: the session is still there.
	next(t, turns).print <- "exit:1\nAPI Error: Connection error."
	fresh := next(t, turns)
	require.Contains(t, fresh.flags, "--session-id\n"+id+"\n")
	fresh.print <- "exit:1\nError: Session ID " + id + " is already in use."
	next(t, turns).print <- typed(`{"text":"","dir":""}`)
	failed := waitForCard(t, started, cookie, "is already in use")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {failed}, "q0": {"Retry"}}).status)

	// The session's next run costs 50 cents more than the dollar it had cost.
	next(t, turns).print <- limits(0.22, week) + "\n" + limits(0.23, week) + "\n" + costing(greetingAsk, "1.5")

	last := waitForCard(t, started, cookie, "Which mark should the greeting end with?")
	require.NotEqual(t, asked, last)
	assert.Contains(t, page(started, cookie, "/tasks").body, "<span>used 3 points</span>")
}

func TestWorkerRunsOnOpusByDefault(t *testing.T) {
	turns := agents(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)

	worker := begin(t, turns, assign(t, started, cookie, greeting, repository(t)))

	assert.Contains(t, worker.flags, "--model\nclaude-opus-5-5\n")
}

func TestChecklistIsGivenToTheWorkerAndHeldToByTheJudge(t *testing.T) {
	turns, lists := clerks(t)
	repo, bare := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)

	// The checklist is written from the user's words by a turn with no tools, before the worker's first turn.
	list := next(t, lists)
	assert.Equal(t, "What the user wrote:\n"+greetingTask+"\n\nWrite the checklist for this task.\n", list.stdin)
	for _, flag := range []string{"--model\nclaude-fable-5-2\n", "--tools\n\n", "--no-session-persistence\n"} {
		assert.Contains(t, list.flags, flag)
	}
	list.print <- typed(checked)
	worker := begin(t, turns, id)
	assert.Equal(t, greetingTask+"\n\nhq checks your finished work against this list:\n- "+markItem+"\n- "+aloneItem, worker.stdin)
	// The Tasks page shows the list under the task, under a line that says what it is.
	assert.Contains(t, page(started, cookie, "/tasks").body,
		`<p class="about">hq checks the work against this list:</p><ul class="about"><li>`+markItem+"</li><li>"+aloneItem+"</li></ul>")
	commit(t, worker.dir, "greet.go", greetingCode)
	worker.print <- typed(greetingDone)

	judge := next(t, turns)
	assert.Contains(t, judge.stdin, "What the user wrote:\n"+greetingTask+"\n\nThe checklist the orchestrator wrote from it, which the worker was given:\n- "+markItem+"\n- "+aloneItem+"\n\nThe diff,")
	judge.print <- typed(`{"meets":true,"nothing_extra":true,"low_risk":true,"certain":true,"why":"greet.go ends the greeting with a mark.","criteria":[{"criterion":"mark","met":true},{"criterion":"alone","met":true}]}`)

	require.Eventually(t, func() bool { return strings.Contains(calls(t, bare), "pr merge hq/"+id+" ") }, patience, tick)
	assert.Empty(t, turns)
}

func TestTaskHqMadeForOtherWorkIsGivenNoChecklist(t *testing.T) {
	// The work is checked again after the fix has moved the repository on, which takes a merge commit.
	identity(t)
	turns, lists := clerks(t)
	repo, _ := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	next(t, lists).print <- typed(checked)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greet.go", greetingCode)
	worker.print <- typed(greetingDone)
	// The judge does not answer, so the orchestrator adds a task to unblock the work.
	next(t, turns).print <- ""
	asked := next(t, turns)
	listed := strings.TrimPrefix(strings.Split(asked.stdin, "\n")[4], "- ")
	asked.print <- typed(`{"text":"Make the judge answer","dir":"` + listed + `"}`)
	waitForCard(t, started, cookie, "hq added a task to unblock this")
	fix := fixFor(t, started, id)

	// The user's words for the work it serves give that work's checklist, so the task hq made is given none.
	fixer := begin(t, turns, fix)
	assert.Equal(t, "Make the judge answer", fixer.stdin)
	commit(t, fixer.dir, "judge.go", "package greet\n")
	fixer.print <- typed(greetingDone)
	judge := next(t, turns)
	assert.NotContains(t, judge.stdin, "The checklist the orchestrator wrote from it")
	judge.print <- typed(passed)

	// The work it unblocked is still held to its own checklist.
	again := next(t, turns)
	assert.Contains(t, again.stdin, "The checklist the orchestrator wrote from it, which the worker was given:\n- "+markItem+"\n- "+aloneItem+"\n")
	again.print <- typed(`{"meets":true,"nothing_extra":true,"low_risk":true,"certain":true,"why":"greet.go ends the greeting with a mark.","criteria":[{"criterion":"mark","met":true},{"criterion":"alone","met":true}]}`)
	require.Eventually(t, func() bool {
		stored, err := os.ReadFile(filepath.Join(started.store, "tasks", id+".md"))
		return err == nil && strings.Contains(string(stored), "by: orchestrator\nanswer: Accept\n")
	}, patience, tick)
	assert.Empty(t, lists)
	assert.Empty(t, turns)
}

func TestWorkerIsGivenTheUsersPrinciples(t *testing.T) {
	turns := agents(t)
	store := t.TempDir()
	started := start(t, store, t.TempDir())
	cookie := pair(t, started)
	const document = "# Commandments\n\n" + periodRule
	require.NoError(t, os.WriteFile(filepath.Join(store, "principles", "COMMANDMENTS.md"), []byte(document+"\n"), 0o600))

	worker := begin(t, turns, assign(t, started, cookie, greetingTask, repository(t)))

	assert.Equal(t, greetingTask+"\n\nThe user's principles, which hold for this work as for all of theirs:\n"+document+"\n", worker.stdin)
}

func TestChecklistShowsOnTheTasksPageWithoutMarkdownMarks(t *testing.T) {
	turns, lists := clerks(t)
	repo, _ := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)

	// A model marks code and bold words though asked for plain words. The worker is given the list as it was written.
	written := "`Greeting` ends with a **punctuation mark**"
	next(t, lists).print <- typed(`{"criteria":["` + written + `"]}`)
	worker := begin(t, turns, id)
	assert.Equal(t, greetingTask+"\n\nhq checks your finished work against this list:\n- "+written, worker.stdin)
	assert.Contains(t, page(started, cookie, "/tasks").body, `<ul class="about"><li>Greeting ends with a punctuation mark</li></ul>`)
}

func TestChecklistHoldsNothingOnTheStateOfTheBranch(t *testing.T) {
	turns, lists := clerks(t)
	repo, _ := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	task := greetingTask + "\n\nChanges you asked for:\nFix merge conflicts"
	id := assign(t, started, cookie, task, repo)

	// Items a judge of the diff cannot settle are dropped. hq finds out itself whether the branch merges and its checks pass.
	list := next(t, lists)
	assert.Contains(t, list.stdin, "Changes you asked for:\nFix merge conflicts\n")
	list.print <- typed(`{"criteria":["` + markItem + `","The branch has no merge conflicts with the current origin main branch",` +
		`"The change is left ready for hq's usual Accept","CI checks pass","The work merges cleanly into main","` + aloneItem + `"]}`)

	// The user's request still reaches the worker in the task's text.
	worker := begin(t, turns, id)
	assert.Equal(t, task+"\n\nhq checks your finished work against this list:\n- "+markItem+"\n- "+aloneItem, worker.stdin)
}
