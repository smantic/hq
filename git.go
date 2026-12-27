package hq

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// git runs git in dir on the task's machine.
func (j *job) git(ctx context.Context, dir string, args ...string) (string, error) {
	// A git that waits, on a passphrase or a hook, would hold the task with no card to show for it.
	return j.limited(ctx, gitTimeout, j.task.Machine, dir, "", "git", args...)
}

// worked runs git inside the worker's own clone, on the machine the worker runs on. A hook or setting the worker put
// in that clone runs there at worst, never in hq's own process, which only ever fetches from it.
func (j *job) worked(ctx context.Context, args ...string) (string, error) {
	return j.limited(ctx, gitTimeout, cmp.Or(j.task.Machine, j.site.pool), j.tree, "", "git", args...)
}

// fetch brings the commit the worker's clone is on into the repository as the task's branch, and returns it. A fetch
// runs no hook or setting of the clone. A task begun before clones has that branch checked out in its git worktree.
func (j *job) fetch(ctx context.Context) (string, error) {
	_, err := j.git(
		ctx, j.task.Dir, "fetch", "-q", "--no-tags", "--update-head-ok", j.tree, "+HEAD:refs/heads/hq/"+j.task.ID,
	)
	if err != nil {
		return "", err
	}
	return j.git(ctx, j.task.Dir, "rev-parse", "refs/heads/hq/"+j.task.ID)
}

// merged is hq's merge of head into before, made with no checkout and no branch moved. It returns what git merge would
// leave, or its tree with each clash marked and the files that clash. A merge git refuses outright is an error.
func (j *job) merged(ctx context.Context, before, head string) (string, string, error) {
	// As git merge does, work that holds head already is left as it is, and work head holds already moves up to it.
	_, err := j.git(ctx, j.task.Dir, "merge-base", "--is-ancestor", head, before)
	if err == nil {
		return before, "", nil
	}
	_, err = j.git(ctx, j.task.Dir, "merge-base", "--is-ancestor", before, head)
	if err == nil {
		return head, "", nil
	}
	// git reads .gitattributes, and so the union driver, from the repository's checkout, which can be stale or absent.
	// Those of both commits are given on stdin, the work's last as git merge in its clone would let them win.
	theirs, _ := j.git(ctx, j.task.Dir, "show", head+":.gitattributes")
	ours, _ := j.git(ctx, j.task.Dir, "show", before+":.gitattributes")
	printed, err := j.limited(
		ctx, gitTimeout, j.task.Machine, j.task.Dir, theirs+"\n"+ours+"\n", "git", "-c", "core.attributesFile=/dev/stdin",
		"merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", before, head,
	)
	written, clashing, _ := strings.Cut(strings.ReplaceAll(strings.TrimSuffix(printed, "\x00"), "\x00", "\n"), "\n")
	switch {
	case err != nil && clashing != "":
		return written, clashing, nil
	case err != nil:
		return "", "", err
	}
	// Dated as the later of the two commits, a merge made again, as after a restart, is the commit GitHub has checked.
	dated, err := j.git(ctx, j.task.Dir, "log", "-1", "--format=%cd", "--date=raw", before, head)
	if err != nil {
		return "", "", err
	}
	tip, err := j.limited(
		ctx, gitTimeout, j.task.Machine, j.task.Dir, "", "env", "GIT_AUTHOR_DATE="+dated, "GIT_COMMITTER_DATE="+dated,
		"git", "commit-tree", written, "-p", before, "-p", head, "-m", "Merge commit '"+head+"'",
	)
	return tip, "", err
}

// replay makes that merge in the worker's clone, where the worker runs, and leaves its conflicts open there for the
// worker. Not cut off by a cancel: a merge left half made would pass for the worker's own.
func (j *job) replay(ctx context.Context, head string) error {
	_, err := j.worked(ctx, "fetch", "-q", j.task.Dir, head)
	if err != nil {
		return err
	}
	_, _ = j.worked(context.WithoutCancel(ctx), "merge", "--no-edit", head)
	return nil
}

// gh runs gh for the task's repository on GitHub.
func (j *job) gh(ctx context.Context, limit time.Duration, input string, args ...string) (string, error) {
	// gh api takes no --repo: its path names the repository.
	if args[0] != "api" {
		args = slices.Concat(args, []string{"--repo", j.hosted})
	}
	return j.limited(ctx, limit, j.task.Machine, j.task.Dir, input, "gh", args...)
}

// pull is the state of the task's pull request, its address and the repository it comes from, such as
// "OPEN https://... owner/name". Empty when there is none. Its number names it once known: a fork's branch may not be.
func (j *job) pull(ctx context.Context) string {
	named := j.label
	if j.task.Pull != 0 {
		named = strconv.Itoa(j.task.Pull)
	}
	state, _ := j.gh(
		ctx, gitTimeout, "", "pr", "view", named, "--json", "state,url,headRepository,headRepositoryOwner",
		"--jq", `.state+" "+.url+" "+.headRepositoryOwner.login+"/"+.headRepository.name`,
	)
	return state
}

// publish pushes commit to the task's own branch, and for GitHub opens its pull request if none is open. It returns the
// worker's changes and the pull request's address. A hidden file goes to origin itself only once the user accepted it.
func (j *job) publish(ctx context.Context, commit string, hidden bool) (string, string, error) {
	// The oldest entry in the branch's own log is the commit the worktree was made from. All above it is the worker's.
	made, err := j.git(ctx, j.task.Dir, "reflog", "show", "--format=%H", "hq/"+j.task.ID)
	fork := made[strings.LastIndex(made, "\n")+1:]
	if err == nil && fork == "" {
		err = errors.New("the branch has no record of where it started")
	}
	// The worker's own commits are the first parents. A worker that committed nothing has nothing to push, and GitHub
	// opens no pull request for it.
	own := ""
	if err == nil {
		own, err = j.git(ctx, j.task.Dir, "rev-list", "--first-parent", fork+".."+commit)
	}
	if err == nil && own == "" {
		return "", "", nil
	}
	// The pull request's state and address, and the remote its branch is pushed to.
	var state, link, target string
	if err == nil {
		state, link, target, err = j.destination(ctx)
	}
	shown := ""
	if err == nil {
		// Commits the user has not pushed themselves are theirs to publish: the branch must start from one origin has,
		// and a merge the worker resolved must bring in none that GitHub lacks.
		published, unlisted := j.published(ctx, target)
		var theirs string
		theirs, err = j.git(ctx, j.task.Dir, append([]string{"rev-list", "-n", "1", fork}, published...)...)
		unpublished, gone := j.git(ctx, j.task.Dir, append([]string{"rev-list", fork + ".." + commit}, published...)...)
		merge, failed := j.git(
			ctx, j.task.Dir, "rev-list", "-n", "1", "--first-parent", "--merges", "--parents", fork+".."+commit,
		)
		switch err = errors.Join(unlisted, err, gone, failed); {
		case err != nil:
		case theirs != "":
			err = errors.New("the commit this task started from is only in your copy of " + j.task.Where() +
				". Push it from there, then tap Accept")
		case slices.ContainsFunc(strings.Fields(unpublished), func(commit string) bool {
			return !slices.Contains(strings.Fields(own), commit)
		}):
			err = errors.New("the worker merged in commits of yours that are only in your copy of " + j.task.Where() +
				". Push them from there, then tap Accept")
		}
		// What a merge brought in is the user's, so the worker's change is read from the commit that was merged in last.
		if parents := strings.Fields(merge); len(parents) == 3 {
			fork = parents[2]
		}
		shown, _ = j.git(ctx, j.task.Dir, "diff", "--stat", fork, commit)
	}
	if err == nil && !hidden && target == origin {
		// A workflow pushed to the repository itself can run with its secrets before anyone has read it.
		var touched string
		touched, err = j.git(ctx, j.task.Dir, "diff", "--name-only", "--no-renames", "-z", fork, commit)
		if err == nil {
			for path := range strings.SplitSeq(strings.TrimSuffix(touched, "\x00"), "\x00") {
				if slices.ContainsFunc(names(path), func(part string) bool {
					return strings.HasPrefix(part, ".")
				}) {
					err = errors.New(path + " is a hidden file, as CI workflows are, " +
						"and hidden files are not pushed before you read them")
				}
			}
		}
	}
	if err == nil {
		// One branch and nothing else: forced, since a worker may amend a pushed commit, and without the tags the
		// user's settings might add.
		_, err = j.git(ctx, j.task.Dir, "push", "--no-follow-tags", target, "+"+commit+":refs/heads/hq/"+j.task.ID)
	}
	if err != nil || j.hosted == "" {
		return shown, "", err
	}
	if state != opened {
		link, err = j.open(ctx, fork, commit)
	}
	// The Tasks page names the task's pull request by its number, the last part of its address.
	number, unread := strconv.Atoi(link[strings.LastIndex(link, "/")+1:])
	if err == nil && unread == nil {
		j.task.Pull = number
		j.site.amend(j.task.ID, func(stored *entry) { stored.Pull = number })
	}
	return shown, link, err
}

// open opens the task's pull request into the branch the repository is on, and returns its address. Its title is the
// task's number and the worker's first commit of its own, which names a squash of it too.
func (j *job) open(ctx context.Context, fork, commit string) (string, error) {
	branch, err := j.git(ctx, j.task.Dir, "symbolic-ref", "-q", "--short", "HEAD")
	if err != nil {
		return "", errors.New("the repository is not on a branch, so a pull request has nothing to go into")
	}
	named, _ := j.git(
		ctx, j.task.Dir, "log", "--first-parent", "--no-merges", "--reverse", "--format=%s", fork+".."+commit,
	)
	named, _, _ = strings.Cut(named, "\n")
	j.site.mu.Lock()
	tasks, err := answered(j.site.tasks)
	j.site.mu.Unlock()
	if err != nil {
		return "", fmt.Errorf("read the tasks to number this one: %w", err)
	}
	// GitHub links a number after a hash sign in a title to its own pull request of that number, so it follows "Task".
	title := "Task " + strconv.Itoa(numbers(tasks)[j.task.ID]) + ": " + shortened(cmp.Or(named, flat(j.task.Subject)), 72)
	// The body goes on stdin: what the user wrote can be longer than one argument may be.
	link, err := j.gh(
		ctx, gitTimeout, j.task.Subject,
		"pr", "create", "--head", j.label, "--base", branch, "--title", title, "--body-file", "-",
	)
	return link[strings.LastIndex(link, "\n")+1:], err
}

// published is what GitHub has, as rev-list arguments that leave it out: origin's branches as they are now, since a
// worker may merge what reached origin after hq last fetched, and the branches of the fork the work goes to.
func (j *job) published(ctx context.Context, target string) ([]string, error) {
	_, err := j.git(ctx, j.task.Dir, "fetch", "-q", origin)
	listed := ""
	if err == nil && target != origin {
		// hq pushes to a fork by its address, so what it pushed there for another task is under no ref of origin.
		listed, err = j.git(ctx, j.task.Dir, "ls-remote", "--refs", target)
	}
	published := []string{"--ignore-missing", "--not", "--remotes=" + origin}
	for line := range strings.Lines(listed) {
		tip, _, _ := strings.Cut(line, "\t")
		published = append(published, tip)
	}
	return published, err
}

// destination is the remote the task's branch goes to, with its pull request's state and address. A new one comes from
// the login's fork of a person's repository it does not own, as GitHub checks a fork with no secrets.
func (j *job) destination(ctx context.Context) (string, string, string, error) {
	if j.hosted == "" {
		return "", "", origin, nil
	}
	state, after, _ := strings.Cut(j.pull(ctx), " ")
	link, from, _ := strings.Cut(after, " ")
	if state != opened {
		owned, err := j.gh(
			ctx, gitTimeout, "", "api", "repos/"+j.hosted, "--jq", `.owner.type+" "+(.permissions.admin|tostring)`,
		)
		from = j.hosted
		if err == nil && owned == "User false" {
			from, err = j.gh(ctx, gitTimeout, "", "api", "repos/"+j.hosted+"/forks", "--method", "POST", "--jq", ".full_name")
		}
		if err != nil {
			return "", "", "", fmt.Errorf("find where to push the work on GitHub: %w", err)
		}
	}
	if from == j.hosted {
		return state, link, origin, nil
	}
	address, err := j.git(ctx, j.task.Dir, "config", "--get", "remote.origin.url")
	address = strings.Replace(address, j.hosted, from, 1)
	owner, _, _ := strings.Cut(from, "/")
	j.label = owner + ":hq/" + j.task.ID
	// GitHub makes a fork a while after it is asked for, so the branch is pushed once git can reach the fork.
	for since := time.Now(); err == nil; {
		_, unreached := j.git(ctx, j.task.Dir, "ls-remote", address, "HEAD")
		switch {
		case unreached == nil:
			return state, link, address, nil
		case time.Since(since) > gitTimeout:
			return "", "", "", fmt.Errorf("reach the fork %s: %w", from, unreached)
		}
		if !rest(ctx, startPoll) {
			err = ctx.Err()
		}
	}
	return "", "", "", err
}
