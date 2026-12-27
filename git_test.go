package hq_test

import (
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkIsPushedWhereItsPullRequestComesFrom(t *testing.T) {
	const held = "Not merged: .github/workflows/lint.yml is a hidden file, as CI workflows are, and hidden files are not pushed before you read them"
	for _, test := range []struct {
		name string
		// repository is the owner's type and whether hq's login administers it, as GitHub answers; open is whether the
		// task's pull request is already open from the repository itself.
		repository string
		open       bool
		card       string
		forked     bool
	}{
		// GitHub runs a fork's checks with no secrets and a read-only token, so the workflow is checked before its card.
		{"PersonsRepositoryTheLoginDoesNotOwn", "User false", false, "Not merged: this work changes a hidden file, .github/workflows/lint.yml, and hidden files merge only with you.", true},
		{"PullRequestAlreadyOpenFromTheRepository", "User false", true, held, false},
		// An organization's code is not the login's to copy, and the owner's own login has no fork.
		{"OrganizationsRepository", "Organization false", false, held, false},
		{"RepositoryTheLoginOwns", "User true", false, held, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			repo, bare := hub(t)
			// hq's login is factory, whose fork git reaches in a bare repository on disk.
			fork := t.TempDir()
			require.NoError(t, exec.Command("git", "init", "-q", "--bare", fork).Run())
			require.NoError(t, exec.Command("git", "-C", repo, "config", "url."+fork+".insteadOf", "git@github.com:factory/greet.git").Run())
			require.NoError(t, os.WriteFile(filepath.Join(bare, "gh.repo"), []byte(test.repository+"\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(bare, "gh.fork"), []byte("factory/greet\n"), 0o600))
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			id := assign(t, started, cookie, greetingTask, repo)
			if test.open {
				require.NoError(t, os.WriteFile(filepath.Join(bare, "gh.state."+id), []byte("OPEN "+pullRequest+" acme/greet\n"), 0o600))
			}
			worker := begin(t, turns, id)
			commit(t, worker.dir, ".github/workflows/lint.yml", "on: pull_request\n")
			made, err := exec.Command("git", "-C", worker.dir, "rev-parse", "HEAD").Output()
			require.NoError(t, err)

			worker.print <- typed(greetingDone)

			// Work pushed to the fork passes its checks there, and the judge reads it before the rule holds it for the user.
			if test.forked {
				next(t, turns).print <- typed(passed)
			}
			review := waitForCard(t, started, cookie, test.card)
			log := calls(t, bare)
			assert.NotContains(t, log, "pr merge")
			assert.Error(t, exec.Command("git", "-C", bare, "rev-parse", "--verify", "-q", "refs/heads/hq/"+id).Run())
			pushed, err := exec.Command("git", "-C", fork, "rev-parse", "--verify", "-q", "refs/heads/hq/"+id).Output()
			assert.Empty(t, turns)
			if !test.forked {
				require.Error(t, err)
				assert.NotContains(t, log, "/forks")
				assert.NotContains(t, log, "run watch")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, string(made), string(pushed))
			assert.Contains(t, log, "pr create --head factory:hq/"+id+" --base main --title Task 1: .github/workflows/lint.yml --body-file - --repo acme/greet\n")
			assert.Contains(t, log, "run watch 7 --repo acme/greet\n")

			// The user's Accept merges the pull request from the fork.
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Accept"}}).status)
			require.Eventually(t, func() bool {
				return strings.Contains(calls(t, bare), "pr merge factory:hq/"+id+" --merge --match-head-commit "+strings.TrimSpace(string(made))+" --repo acme/greet\n")
			}, patience, tick)
		})
	}
}

func TestPushOriginRefusesAndCannotListIsNotTakenForAMove(t *testing.T) {
	identity(t)
	turns := agents(t)
	repo := repository(t)
	bare := origin(t, repo, "https://git.example/acme/greet.git")
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greet.go", greetingCode)
	worker.print <- typed(greetingDone)
	review := waitForCard(t, started, cookie, "go test passes")
	// hq's push is refused, and origin goes away with it, so no read of origin's branch can say whether it moved.
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".git", "hooks", "pre-push"), []byte("#!/bin/sh\nrm -f \"$0\"\nmv "+bare+" "+bare+".gone\nexit 1\n"), 0o700))

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Accept"}}).status)

	waitForCard(t, started, cookie, "Not merged: the remote repository refused the push.")
	assert.NotContains(t, page(started, cookie, "/").body, "moved each of the")
	assert.Empty(t, turns)
}

func TestTaskStartedFromACommitOnlyInYourCopyIsNotPushed(t *testing.T) {
	identity(t)
	turns := agents(t)
	repo := repository(t)
	bare := origin(t, repo, "https://git.example/acme/greet.git")
	// The user's checkout holds a commit they have not pushed, and the task starts from it.
	commit(t, repo, "notes.txt", "not pushed yet\n")
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greet.go", greetingCode)

	worker.print <- typed(greetingDone)

	// The card says where the commit is and what to do, and the remote does not get the task's branch.
	waitForCard(t, started, cookie, "Not pushed for review: the commit this task started from is only in your copy of "+
		filepath.Base(repo)+". Push it from there, then tap Accept")
	assert.Error(t, exec.Command("git", "--git-dir="+bare, "rev-parse", "--verify", "-q", "refs/heads/hq/"+id).Run())
	assert.Empty(t, turns)
}

func TestBranchCheckedOutWhenTheWorkerFinishedIsNotCarriedIntoAnother(t *testing.T) {
	identity(t)
	turns := agents(t)
	repo := repository(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")
	// The user tries something on another branch while the worker finishes.
	require.NoError(t, exec.Command("git", "-C", repo, "checkout", "-q", "-b", "experiment").Run())
	commit(t, repo, "junk.txt", "not for main\n")
	worker.print <- typed(greetingDone)
	review := waitForCard(t, started, cookie, "go test passes")
	require.NoError(t, exec.Command("git", "-C", repo, "checkout", "-q", "main").Run())

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Accept"}}).status)

	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<span>merged ")
	}, patience, tick)
	_, err := os.Stat(filepath.Join(repo, "greeting.txt"))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(repo, "junk.txt"))
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestMergeNeverReplacesAFileTheUserKeepsOutOfGit(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	commit(t, repo, ".gitignore", "local.cfg\n")
	require.NoError(t, os.WriteFile(filepath.Join(repo, "local.cfg"), []byte("mine\n"), 0o600))
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	require.NoError(t, os.WriteFile(filepath.Join(worker.dir, "local.cfg"), []byte("the worker's\n"), 0o600))
	require.NoError(t, exec.Command("git", "-C", worker.dir, "add", "-f", "local.cfg").Run())
	require.NoError(t, exec.Command("git", "-C", worker.dir, "-c", "user.name=test", "-c", "user.email=test@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "-q", "-m", "local.cfg").Run())
	worker.print <- typed(greetingDone)
	review := waitForCard(t, started, cookie, "go test passes")

	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Accept"}}).status)

	waitForCard(t, started, cookie, "Not merged: your copy of "+filepath.Base(repo)+" did not take the work.")
	kept, err := os.ReadFile(filepath.Join(repo, "local.cfg"))
	require.NoError(t, err)
	assert.Equal(t, "mine\n", string(kept))
}

func TestMergeHqMakesAgainAfterARestartIsTheSameCommit(t *testing.T) {
	identity(t)
	turns := agents(t)
	repo, bare := hub(t)
	address, store, home := temporal(t), t.TempDir(), t.TempDir()
	started := start(t, store, home, "-temporal", address)
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greet.go", greetingCode)
	commit(t, repo, "notes.txt", "Written while the worker ran.\n")
	require.NoError(t, exec.Command("git", "-C", repo, "push", "-q", "origin", "main").Run())
	worker.print <- typed(greetingDone)
	// hq pushed its merge of the moved branch, and its checks passed. hq stops while the judge reads the work.
	tip := pushedMerge(t, bare, id)
	stopping := next(t, turns)
	require.Equal(t, 0, started.stop())
	stopped(t, stopping)

	// The next hq checks the work again from its start. Its merge of the same two commits is the same commit, so the
	// pull request keeps the commit its checks ran on.
	again := start(t, store, home, "-temporal", address)
	judge := next(t, turns)
	assert.Equal(t, tip, pushedMerge(t, bare, id))
	judge.print <- typed(passed)
	require.Eventually(t, func() bool {
		return strings.Contains(calls(t, bare), "pr merge hq/"+id+" --merge --match-head-commit "+tip+" ")
	}, patience, tick)
	assert.NotContains(t, page(again, cookie, "/").body, "<article ")
}

func TestFinishedWorkIsPushedToTheTasksOwnBranchForReview(t *testing.T) {
	for _, test := range []struct {
		name string
		url  string
		// hosted is whether the origin is GitHub's, which gets a pull request.
		hosted bool
	}{
		{"GitHubOverSSH", "git@github.com:acme/greet.git", true},
		{"GitHubOverHTTPS", "https://github.com/acme/greet", true},
		{"GitHubOverSSHAsAURL", "ssh://git@github.com/acme/greet.git", true},
		{"AnotherHost", "git@example.com:acme/greet.git", false},
		{"HostThatOnlyContainsTheName", "git@github.company.com:acme/greet.git", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			repo := repository(t)
			bare := origin(t, repo, test.url)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			id := assign(t, started, cookie, greetingTask, repo)
			worker := begin(t, turns, id)
			commit(t, worker.dir, "greeting.txt", "Hello!\n")
			made, err := exec.Command("git", "-C", worker.dir, "rev-parse", "HEAD").Output()
			require.NoError(t, err)

			worker.print <- typed(greetingDone)

			review := waitForCard(t, started, cookie, "go test passes")
			pushed, err := exec.Command("git", "-C", bare, "rev-parse", "refs/heads/hq/"+id).Output()
			require.NoError(t, err)
			assert.Equal(t, string(made), string(pushed))
			queue := page(started, cookie, "/").body
			if !test.hosted {
				assert.NotContains(t, queue, "Review on GitHub")
				assert.Empty(t, calls(t, bare))
				assert.NotContains(t, page(started, cookie, "/tasks").body, `">On GitHub</a>`)
				return
			}
			// The pull request goes from the task's branch into the repository's, titled with the task's number and the
			// worker's commit, with what the user wrote as its text. The Tasks page links to it without citing its number.
			assert.Contains(t, queue, `<a class="review" href="`+pullRequest+`">Review on GitHub</a>`)
			// The card shows its pull request as that button alone, and not its address again in its text.
			assert.Equal(t, 1, strings.Count(queue, pullRequest))
			assert.Contains(t, page(started, cookie, "/tasks").body, `<a href="`+pullRequest+`">On GitHub</a>`)
			assert.Contains(t, calls(t, bare), "pr create --head hq/"+id+" --base main --title Task 1: greeting.txt --body-file -")
			body, err := os.ReadFile(filepath.Join(bare, "gh.body"))
			require.NoError(t, err)
			assert.Equal(t, greetingTask, string(body))

			// Accepting waits for the pull request's checks, then merges it on GitHub, naming the commit they passed on.
			require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0": {"Accept"}}).status)
			require.Eventually(t, func() bool {
				return strings.Contains(page(started, cookie, "/tasks").body, "<span>merged ")
			}, patience, tick)
			asked := calls(t, bare)
			checks := strings.Index(asked, "run watch 7 --repo acme/greet\n")
			assert.Contains(t, asked, "run list --commit "+strings.TrimSpace(string(made))+" --json databaseId --jq .[].databaseId --repo acme/greet\n")
			merge := strings.Index(asked, "pr merge hq/"+id+" --merge --match-head-commit "+strings.TrimSpace(string(made))+" --repo acme/greet\n")
			require.GreaterOrEqual(t, checks, 0)
			assert.Greater(t, merge, checks)
			assert.Contains(t, page(started, cookie, "/log").body, pullRequest)
			assert.Contains(t, page(started, cookie, "/tasks").body, `<a href="`+pullRequest+`">On GitHub</a>`)
			// The user's checkout is left as it was: the work reaches it through a pull from origin.
			_, err = os.Stat(filepath.Join(repo, "greeting.txt"))
			require.ErrorIs(t, err, os.ErrNotExist)
		})
	}
}

func TestPullRequestIsTitledWithItsTasksNumberAndWhatTheWorkDoes(t *testing.T) {
	// worked commits with message in a worker's clone, as a worker does.
	worked := func(t *testing.T, tree, message string) {
		t.Helper()
		require.NoError(t, exec.Command("git", "-C", tree, "-c", "user.name=test", "-c", "user.email=test@example.invalid",
			"-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", message).Run())
	}
	for _, test := range []struct {
		name string
		// work is what the worker does in its clone, tree, of the user's repository, repo.
		work      func(t *testing.T, repo, tree string)
		wantTitle string
	}{
		{"the worker's first commit names the work", func(t *testing.T, _, tree string) {
			worked(t, tree, "End the greeting with an exclamation mark")
			worked(t, tree, "Test the greeting's mark")
		}, "Task 2: End the greeting with an exclamation mark"},
		{"a long name keeps the whole words that fit", func(t *testing.T, _, tree string) {
			worked(t, tree, "End the greeting with an exclamation mark, so that every line the program prints reads as a sentence")
		}, "Task 2: End the greeting with an exclamation mark, so that every line the…"},
		// A worker that only merged what reached GitHub has no commit of its own to name the work.
		{"work with only a merge is named by its task", func(t *testing.T, repo, tree string) {
			commit(t, repo, "notes.txt", "pushed since\n")
			require.NoError(t, exec.Command("git", "-C", repo, "push", "-q", "origin", "main").Run())
			require.NoError(t, exec.Command("git", "-C", tree, "-c", "user.name=test", "-c", "user.email=test@example.invalid",
				"-c", "commit.gpgsign=false", "pull", "-q", "--no-ff", "--no-edit", "origin", "main").Run())
		}, "Task 2: " + greetingTask},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			repo := repository(t)
			bare := origin(t, repo, "git@github.com:acme/greet.git")
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			// The task the work is for is the second one added.
			earlier := assign(t, started, cookie, "Set the module up", repo)
			setup := next(t, turns)
			require.Equal(t, http.StatusSeeOther, cancel(started, cookie, earlier).status)
			stopped(t, setup)
			id := assign(t, started, cookie, greetingTask, repo)
			worker := begin(t, turns, id)
			test.work(t, repo, worker.dir)

			worker.print <- typed(greetingDone)

			waitForCard(t, started, cookie, "go test passes")
			assert.Contains(t, calls(t, bare), "pr create --head hq/"+id+" --base main --title "+test.wantTitle+" --body-file -")
			assert.Empty(t, turns)
		})
	}
}

func TestWorkThatCannotBePushedForReviewIsNotMergedOnGitHub(t *testing.T) {
	for _, test := range []struct {
		name string
		// before happens in the repository once its origin is set up; work is what the worker commits.
		before  func(t *testing.T, repo string)
		work    func(t *testing.T, tree string)
		finding string
	}{
		// A workflow runs on GitHub as soon as it is pushed, with the repository's secrets.
		{"WorkflowFile", func(*testing.T, string) {}, func(t *testing.T, tree string) {
			require.NoError(t, os.MkdirAll(filepath.Join(tree, ".github", "workflows"), 0o700))
			commit(t, tree, ".github/workflows/ci.yml", "on: push\n")
		}, "Not pushed for review: .github/workflows/ci.yml is a hidden file, as CI workflows are, and hidden files are not pushed before you read them"},
		// A merge of the user's own unpushed commit, with the worker's later commit on top of it.
		{"MergeOfTheUsersUnpushedCommit", func(*testing.T, string) {}, func(t *testing.T, tree string) {
			commit(t, tree, "greet.go", greetingCode)
			// The clone's origin is the user's repository, which gains a commit the worker then merges.
			origin, err := exec.Command("git", "-C", tree, "remote", "get-url", "origin").Output()
			require.NoError(t, err)
			commit(t, strings.TrimSpace(string(origin)), "notes.txt", "not pushed yet\n")
			require.NoError(t, exec.Command("git", "-C", tree, "fetch", "-q", "origin", "main").Run())
			require.NoError(t, exec.Command("git", "-C", tree, "-c", "user.name=test", "-c", "user.email=test@example.invalid",
				"-c", "commit.gpgsign=false", "merge", "-q", "--no-edit", "FETCH_HEAD").Run())
			commit(t, tree, "more.go", "package greet\n")
		}, "Not pushed for review: the worker merged in commits of yours that are only in your copy of "},
		{"OriginRefusesThePush", func(t *testing.T, repo string) {
			require.NoError(t, exec.Command("git", "-C", repo, "config", "remote.origin.pushurl", filepath.Join(t.TempDir(), "gone")).Run())
		}, func(t *testing.T, tree string) { commit(t, tree, "greet.go", greetingCode) },
			"Not pushed for review: git: exit status 128"},
	} {
		t.Run(test.name, func(t *testing.T) {
			turns := agents(t)
			repo, bare := hub(t)
			test.before(t, repo)
			started := start(t, t.TempDir(), t.TempDir())
			cookie := pair(t, started)
			id := assign(t, started, cookie, greetingTask, repo)
			worker := begin(t, turns, id)
			test.work(t, worker.dir)

			worker.print <- typed(greetingDone)

			// Work for GitHub lands only through its pull request, so what cannot be pushed comes to the user, with no
			// check run on it and no judge.
			waitForCard(t, started, cookie, test.finding)
			assert.NotContains(t, page(started, cookie, "/").body, "Review on GitHub")
			assert.Error(t, exec.Command("git", "-C", bare, "rev-parse", "--verify", "-q", "refs/heads/hq/"+id).Run())
			assert.NotContains(t, calls(t, bare), "pr merge")
			assert.Empty(t, turns)
		})
	}
}

func TestMergeOfWhatOriginGainedSinceHqLastFetchedIsPushedForReview(t *testing.T) {
	turns := agents(t)
	repo, bare := hub(t)
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greet.go", greetingCode)
	// GitHub's branch gains a commit after hq last fetched, and the worker merges it from there.
	gained := ahead(t, bare)("notes.txt", "Merged on GitHub while the worker ran.\n")
	require.NoError(t, exec.Command("git", "--git-dir="+bare, "update-ref", "refs/heads/main", gained).Run())
	require.NoError(t, exec.Command("git", "-C", worker.dir, "fetch", "-q", bare, "main").Run())
	require.NoError(t, exec.Command("git", "-C", worker.dir, "-c", "user.name=test", "-c", "user.email=test@example.invalid",
		"-c", "commit.gpgsign=false", "merge", "-q", "--no-edit", "FETCH_HEAD").Run())

	worker.print <- typed(greetingDone)

	// The merge brings in nothing origin lacks, so the work is pushed for review, then checked, judged and merged, and
	// what is logged of it says nothing of a push that did not happen.
	next(t, turns).print <- typed(passed)
	require.Eventually(t, func() bool {
		return strings.Contains(page(started, cookie, "/tasks").body, "<span>merged ")
	}, patience, tick)
	assert.NotContains(t, page(started, cookie, "/log").body, "Not pushed for review")
	assert.NotContains(t, page(started, cookie, "/").body, "<article ")
}

func TestWorkBuiltOnAnotherTasksBranchOnTheForkIsPushedForReview(t *testing.T) {
	turns := agents(t)
	repo, bare := hub(t)
	// hq's login is factory, whose fork of the person's repository git reaches in a bare repository on disk.
	fork := t.TempDir()
	require.NoError(t, exec.Command("git", "init", "-q", "--bare", fork).Run())
	require.NoError(t, exec.Command("git", "-C", repo, "config", "url."+fork+".insteadOf", "git@github.com:factory/greet.git").Run())
	require.NoError(t, os.WriteFile(filepath.Join(bare, "gh.repo"), []byte("User false\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(bare, "gh.fork"), []byte("factory/greet\n"), 0o600))
	// Another task's work is that task's branch in the repository, and hq pushed it to the fork, not to origin.
	other := t.TempDir()
	require.NoError(t, exec.Command("git", "clone", "-q", "-b", "main", bare, other).Run())
	commit(t, other, "notes.txt", "Another task's work.\n")
	require.NoError(t, exec.Command("git", "-C", other, "push", "-q", fork, "HEAD:refs/heads/hq/other").Run())
	require.NoError(t, exec.Command("git", "-C", repo, "fetch", "-q", other, "HEAD:refs/heads/hq/other").Run())
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	// The worker merges that task's branch, as the orchestrator may tell it to build on it, then commits its own change.
	require.NoError(t, exec.Command("git", "-C", worker.dir, "fetch", "-q", repo, "hq/other").Run())
	require.NoError(t, exec.Command("git", "-C", worker.dir, "-c", "user.name=test", "-c", "user.email=test@example.invalid",
		"-c", "commit.gpgsign=false", "merge", "-q", "--no-ff", "--no-edit", "FETCH_HEAD").Run())
	commit(t, worker.dir, "greet.go", greetingCode)
	made, err := exec.Command("git", "-C", worker.dir, "rev-parse", "HEAD").Output()
	require.NoError(t, err)

	worker.print <- typed(greetingDone)

	// What the merge brought in is on GitHub already, so the work is pushed to the fork for review, then checked,
	// judged and merged from there.
	next(t, turns).print <- typed(passed)
	require.Eventually(t, func() bool {
		return strings.Contains(calls(t, bare), "pr merge factory:hq/"+id+" --merge --match-head-commit "+strings.TrimSpace(string(made))+" --repo acme/greet\n")
	}, patience, tick)
	pushed, err := exec.Command("git", "-C", fork, "rev-parse", "--verify", "-q", "refs/heads/hq/"+id).Output()
	require.NoError(t, err)
	assert.Equal(t, string(made), string(pushed))
	assert.NotContains(t, page(started, cookie, "/log").body, "Not pushed for review")
}

func TestReviewBranchFollowsACommitTheWorkerAmended(t *testing.T) {
	turns := agents(t)
	repo := repository(t)
	bare := origin(t, repo, "git@github.com:acme/greet.git")
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")
	worker.print <- typed(greetingDone)
	review := waitForCard(t, started, cookie, "go test passes")
	require.Equal(t, http.StatusSeeOther, tap(started, cookie, url.Values{"id": {review}, "q0other": {"Say what changed in the commit message"}}).status)
	again := next(t, turns)
	require.NoError(t, exec.Command("git", "-C", again.dir, "-c", "user.name=test", "-c", "user.email=test@example.invalid",
		"-c", "commit.gpgsign=false", "commit", "-q", "--amend", "-m", "End the greeting with an exclamation mark").Run())
	amended, err := exec.Command("git", "-C", again.dir, "rev-parse", "HEAD").Output()
	require.NoError(t, err)

	again.print <- typed(`{"status":"done","report":"The commit message now says what changed.","options":[]}`)

	waitForCard(t, started, cookie, "The commit message now says what changed.")
	pushed, err := exec.Command("git", "-C", bare, "rev-parse", "refs/heads/hq/"+id).Output()
	require.NoError(t, err)
	assert.Equal(t, string(amended), string(pushed))
}

func TestPushCarriesOnlyTheTasksBranchAndTheWorkersCommits(t *testing.T) {
	identity(t)
	turns := agents(t)
	repo := repository(t)
	bare := origin(t, repo, "git@github.com:acme/greet.git")
	started := start(t, t.TempDir(), t.TempDir())
	cookie := pair(t, started)
	id := assign(t, started, cookie, greetingTask, repo)
	worker := begin(t, turns, id)
	commit(t, worker.dir, "greeting.txt", "Hello!\n")
	made, err := exec.Command("git", "-C", worker.dir, "rev-parse", "HEAD").Output()
	require.NoError(t, err)
	// A release tag the user has not pushed would go along if their settings say tags follow.
	for _, args := range [][]string{{"config", "push.followTags", "true"}, {"-c", "user.name=test", "-c", "user.email=test@example.invalid", "tag", "-a", "-m", "release", "v9.9.9"}} {
		require.NoError(t, exec.Command("git", append([]string{"-C", repo}, args...)...).Run())
	}

	worker.print <- typed(greetingDone)

	waitForCard(t, started, cookie, "go test passes")
	pushed, err := exec.Command("git", "-C", bare, "rev-parse", "refs/heads/hq/"+id).Output()
	require.NoError(t, err)
	assert.Equal(t, string(made), string(pushed))
	assert.Error(t, exec.Command("git", "-C", bare, "rev-parse", "--verify", "-q", "refs/tags/v9.9.9").Run())
}
