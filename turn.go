package hq

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"uuid"
)

// relay sends hq a worker's permission prompts, the calls auto mode blocks and each call before it is made. The Worker
// header carries the key hq makes at each start for its own workers: a session on another machine has only the token.
const (
	post = `[{"hooks":[{"type":"command","timeout":86400,"command":"curl -q -sf --noproxy '*' --connect-timeout 2 ` +
		`--max-time 86400 -H \"Authorization: Bearer $(cat \"$HOME/.hq/token\")\" ` +
		`-H \"Worker: $(cat \"$HOME/.hq/worker\")\" --data-binary @- \"$(cat \"$HOME/.hq/url\")/hook\""}]}]`
	// A merge asks, and auto mode blocks a push to the default branch or a release, so each is the user's card and their
	// Allow still runs it.
	relay = `{"hooks":{"PermissionRequest":` + post + `,"PermissionDenied":` + post + `,"PreToolUse":` + post + `},` +
		`"permissions":{"ask":["Bash(gh pr merge *)"]},` +
		`"autoMode":{"soft_deny":["$defaults","Never push commits straight to the repository's default branch, ` +
		`such as main or master: work reaches it only through a pull request.",` +
		`"Never deploy, publish or release anything, such as running a deploy or release target, ` +
		`publishing a package or an image, or creating a release or a tag."]}}`
)

// workerFlags keep a worker to its worktree and leave what it may run to auto mode. What auto mode blocks goes to hq
// through relay. It still runs as the user, so they guard against slips, not attacks.
var workerFlags = []string{
	"--restricted", toolsFlag, "Read,Edit,Write,Glob,Grep,Bash", "--permission-mode", "auto",
	"--append-system-prompt", workerRules, "--max-turns", strconv.Itoa(turnCap),
}

const (
	// workerModel runs a task whose orchestrator named none.
	workerModel = opus
)

// branchState matches a checklist item on whether the branch merges, its checks pass or it is ready to merge, which a
// judge of the diff cannot settle.
var branchState = regexp.MustCompile(
	`(?i)\b(has|have|with|leaves?|left) no (merge )?conflicts|\b(no|without|free of) merge conflicts|` +
		`\bconflicts? with (the )?(current |latest )?(origin|main|base|upstream)|` +
		`conflicts (are|were|have been) resolved|\bmerges? cleanly|\bmergeable|` +
		`\bready (to|for)\b.{0,30}\b(merg|accept)|` +
		`\b(CI|checks?|builds?) (all )?(pass|succeed|are green|is green)|\bpass(es)? (CI|(the |all )?checks)`,
)

// queue waits in line until the task is given a worker slot, and gives up its place in line if ctx ends first.
func (j *job) queue(ctx context.Context) error {
	j.site.mu.Lock()
	wake := j.site.line(j.task.ID)
	j.site.mu.Unlock()
	select {
	case <-wake:
	case <-ctx.Done():
	}
	if ctx.Err() == nil {
		return nil
	}
	j.site.mu.Lock()
	_, queued := j.site.waiting[j.task.ID]
	delete(j.site.waiting, j.task.ID)
	j.site.mu.Unlock()
	// A slot already handed to a task that has been canceled goes on to the next one.
	if !queued {
		j.site.free(j.task.ID)
	}
	return ctx.Err()
}

// list writes the task's checklist from what the user wrote and says whether it did. A turn that fails or gives none
// leaves the one there was.
func (j *job) list(ctx context.Context) bool {
	// What the user wrote for a task hq made is their words for the work it serves, which it must not do itself.
	if j.task.Unblocks != "" {
		return false
	}
	var written struct {
		Criteria []string `json:"criteria"`
	}
	_, err := j.consult(ctx, j.brief+"\n"+criteriaAsk, criteriaSchema, criteriaRules, &written)
	if err != nil {
		return false
	}
	criteria := []string{}
	for _, item := range written.Criteria {
		// An item on the state of the branch, which no diff shows, is dropped. The user's words still reach the worker.
		if item = flat(item); item != "" && !branchState.MatchString(item) && len(criteria) < criteriaLimit {
			criteria = append(criteria, item)
		}
	}
	if len(criteria) == 0 {
		return false
	}
	j.task.Criteria = criteria
	j.site.amend(j.task.ID, func(stored *entry) { stored.Criteria = criteria })
	return true
}

// result is what one turn of a worker came to: what the worker returned, in the shape workerSchema asks for, and what
// its run used.
type result struct {
	Status    string   `json:"status"`
	Report    string   `json:"report"`
	Secret    string   `json:"secret"`
	Options   []string `json:"options"`
	Artifacts []string `json:"artifacts"`
	spent     spend
	// fault is what ended the turn, leaving out a resume that found no session to resume.
	fault error
	// told is the user's answer on the card for a worker that has gone quiet, which stopped its run.
	told string
}

// turn runs the worker's next turn, once the task is approved, clear and has a slot, and returns its result for the
// orchestrator to settle. A turn that a limit refused, or that the user stopped, is the task's next turn again.
func (j *job) turn(ctx context.Context) (position, error) {
	// A task an agent added waits for the user's approval before anything else is done for it.
	if j.task.Pending {
		note := approvalNote
		if j.task.Moved != "" {
			j.site.mu.Lock()
			from, _ := load(j.site.tasks, j.task.Moved)
			j.site.mu.Unlock()
			note = fmt.Sprintf(movedNote, from.Where())
		}
		// The task leads its card, as it is what the user is asked to start.
		return position{
			Phase: waiting, By: device, Turn: j.at.Turn, Kind: approval,
			Report: j.task.Subject + "\n\n" + note, Options: []string{approve, cancel},
		}, nil
	}
	next, ended, err := j.clarify(ctx)
	if ended {
		return next, err
	}
	err = j.queue(ctx)
	if err != nil {
		return j.at, err
	}
	// A task that has used its budget asks the user for more. A repository that has used its share waits for the week.
	j.site.mu.Lock()
	allowed, err := j.site.budget(j.task.Dir)
	stored, unread := load(j.site.tasks, j.task.ID)
	j.site.mu.Unlock()
	err = errors.Join(err, unread)
	if err == nil && stored.Budget > 0 && stored.Total >= stored.Budget {
		return j.spent(), nil
	}
	if err == nil && allowed.Share > 0 && allowed.Used >= allowed.Share {
		return j.hold(ctx, allowed.Ends, true)
	}
	left, binding := remaining(allowed, stored)
	_, missing := j.limited(ctx, gitTimeout, j.task.Machine, "", "", "test", "-e", filepath.Join(j.tree, ".git"))
	if err == nil && missing != nil {
		err = j.plant(ctx)
	}
	// Made again each turn, since the worker may have removed it, and where the worker runs: a link it left there leads
	// nowhere of hq's. Work on GitHub merges into GitHub's branches, so those are the clone's origin branches.
	if err == nil {
		_, err = j.site.run(
			ctx, cmp.Or(j.task.Machine, j.site.pool), "", j.tree, "*\n", "sh", "-c",
			`mkdir -p "$1" && cat > "$1/.gitignore" && { [ -z "$2" ] || { `+
				`git config remote.origin.fetch "+refs/remotes/$3/*:refs/remotes/origin/*" && git fetch -q --prune origin; }; }`,
			"sh", scratch, j.hosted, origin,
		)
		if err != nil {
			err = fmt.Errorf("prepare the worktree: %w", err)
		}
	}
	var run result
	if err == nil {
		run, err = j.session(ctx, left*allowed.Rate)
	}
	// The user's answer on the quiet card stopped the run. The slot is kept and the same turn runs again, or their own
	// words in its place. A run that ended of itself as they tapped keeps its result.
	if err != nil && run.told != "" && ctx.Err() == nil {
		if run.told != retry {
			j.at.Turn = run.told
		}
		return j.at, nil
	}
	// A run refused at a usage limit runs again once the limit resets, and one stopped at its share once the week ends.
	// One stopped at its budget has used it, as Claude Code counts.
	switch {
	case err != nil && !run.spent.Refused.IsZero():
		return j.hold(ctx, run.spent.Refused, false)
	case errors.Is(err, errBudget) && binding:
		j.site.amend(j.task.ID, func(stored *entry) { stored.Total = max(stored.Total, stored.Budget) })
		return j.spent(), nil
	case errors.Is(err, errBudget) && !run.spent.Week.IsZero():
		return j.hold(ctx, run.spent.Week, false)
	}
	j.site.free(j.task.ID)
	return j.submit(ctx, run, err), nil
}

// remaining is what a worker's run may use, in points: the lesser of what is left of its repository's share and of its
// task's budget, zero for no cap. binding says it is the budget.
func remaining(allowed allowance, task entry) (float64, bool) {
	left := 0.0
	if allowed.Share > 0 {
		left = allowed.Share - allowed.Used
	}
	if task.Budget > 0 && (left == 0 || task.Budget-task.Total < left) {
		return task.Budget - task.Total, true
	}
	return left, false
}

// hold gives up the slot and keeps the task from a worker until when, which the Tasks page shows. The same turn runs
// then. A wait for the share is checked again under the lock a raise is written under, so a raise meanwhile ends it.
func (j *job) hold(ctx context.Context, when time.Time, share bool) (position, error) {
	j.site.free(j.task.ID)
	if soonest := time.Now().UTC().Add(shortestWait); when.Before(soonest) {
		when = soonest
	}
	j.site.mu.Lock()
	allowed, err := j.site.budget(j.task.Dir)
	if !share || err == nil && allowed.Share > 0 && allowed.Used >= allowed.Share {
		var stored entry
		stored, err = load(j.site.tasks, j.task.ID)
		if err == nil {
			stored.Start = when
			err = write(j.site.tasks, stored)
		}
		j.site.later(when)
	}
	j.site.touch()
	j.site.mu.Unlock()
	// A wait the store could not keep is waited out here. Otherwise the task would be given its slot again at once.
	if err != nil {
		select {
		case <-time.After(time.Until(when)):
		case <-ctx.Done():
			return j.at, ctx.Err()
		}
	}
	return j.at, nil
}

// spent gives up the slot of a task that has used its budget and asks the user for more points, recommending as many
// again as the budget, or to close the task. The points given run the same turn again.
func (j *job) spent() position {
	j.site.free(j.task.ID)
	j.site.mu.Lock()
	stored, _ := load(j.site.tasks, j.task.ID)
	j.site.mu.Unlock()
	more := "Add " + points(stored.Budget)
	return position{
		Phase: waiting, By: device, Turn: j.at.Turn, Streak: j.at.Streak, Kind: failure, Cause: exhausted,
		Report:  "Add points to this task? It has used its budget: " + points(stored.Total, stored.Budget) + ".",
		Options: []string{more, closeTask}, Recommend: more,
		Rejected: j.at.Rejected, Reason: j.at.Reason, Since: j.at.Since, Accepted: j.at.Accepted, Conflicts: j.at.Conflicts,
		Merge: j.at.Merge,
	}
}

// points writes numbers of points to a tenth, as the pages and cards show them: "1 point", or "1.5 of 2 points".
func points(values ...float64) string {
	shown := make([]string, len(values))
	for at, value := range values {
		shown[at] = strconv.FormatFloat(math.Round(value*10)/10, 'f', -1, 64)
	}
	if shown[len(shown)-1] == "1" {
		return strings.Join(shown, " of ") + " point"
	}
	return strings.Join(shown, " of ") + " points"
}

// plant makes the task's branch in the repository and the worker's clone of it, and has the task's checklist written
// before the first turn.
func (j *job) plant(ctx context.Context) error {
	// Work for GitHub starts from its branch as origin has it now, which holds what earlier tasks merged there.
	var err error
	from := []string{}
	if j.hosted != "" {
		branch, detached := j.git(ctx, j.task.Dir, "symbolic-ref", "-q", "--short", "HEAD")
		_, unfetched := j.git(ctx, j.task.Dir, "fetch", "-q", origin)
		if detached != nil {
			detached = errors.New("the repository is not on a branch")
		}
		err = errors.Join(detached, unfetched)
		if err == nil {
			from = []string{"origin/" + branch}
		}
	}
	// The task's branch is made once in the repository, so a clone that failed is made again from it.
	_, made := j.git(ctx, j.task.Dir, "rev-parse", "--verify", "-q", "refs/heads/hq/"+j.task.ID)
	if err != nil {
		return err
	}
	var cloned error
	if made != nil {
		_, cloned = j.git(
			context.WithoutCancel(ctx), j.task.Dir, slices.Concat([]string{"branch", "--no-track", "hq/" + j.task.ID}, from)...,
		)
	}
	// The worker's clone shares no git folder with the repository, and is made where the worker runs. Its branch follows
	// nothing. It is made beside its place and moved there whole, so a clone cut off in the making never passes for one.
	if cloned == nil {
		_, cloned = j.site.run(
			context.WithoutCancel(ctx), cmp.Or(j.task.Machine, j.site.pool), "", "", "", "sh", "-c",
			`rm -rf "$3.new" && git clone -q --no-local --branch "$1" "$2" "$3.new" && `+
				`git -C "$3.new" branch -q --unset-upstream && [ ! -e "$3" ] && mv "$3.new" "$3"`,
			"sh", "hq/"+j.task.ID, j.task.Dir, j.tree,
		)
	}
	if cloned != nil {
		return fmt.Errorf("clone the repository: %w", cloned)
	}
	// The checklist is written before the first turn, and again on the user's answer to a question. A first turn that
	// fails leaves the task without one.
	if len(j.task.Criteria) == 0 {
		j.list(ctx)
	}
	return nil
}

// session runs one turn of the worker in the task's session, which is started afresh when it is lost, while watch looks
// out for a worker gone quiet. Claude Code stops the run at limit dollars, if any. It stores what the run used.
func (j *job) session(ctx context.Context, limit float64) (result, error) {
	temporary, _ := json.Marshal(filepath.Join(j.tree, scratch))
	flags := slices.Concat(workerFlags, []string{
		modelFlag, cmp.Or(j.task.Model, workerModel),
		"--settings", strings.TrimSuffix(relay, "}") + `,"env":{"TMPDIR":` + string(temporary) + `}}`,
	})
	// A cent is the least Claude Code takes.
	if limit > 0 {
		flags = slices.Concat(flags, []string{"--max-budget-usd", strconv.FormatFloat(max(limit, 0.01), 'f', 2, 64)})
	}
	// turn ends with the worker's run, or sooner on the user's answer on the card for a worker that has gone quiet.
	turn, end := context.WithCancel(ctx)
	watched := make(chan string, 1)
	go func() { watched <- j.watch(ctx, turn, end) }()
	var run result
	var err error
	// fresh is set when the run that ended the loop started a session, as one that ran or cost something did. That
	// session's cost so far is the run's own.
	fresh := false
	// A missing session cannot be resumed; the same id then starts one with the task, again from the resume if that fails.
	// A resume that cost something, or was refused at a usage limit, found its session, so its failure is the turn's.
	for attempt := 1; ; attempt++ {
		fresh = false
		run.spent, err = j.site.claude(
			turn, cmp.Or(j.task.Machine, j.site.pool), j.task.ID, j.tree, j.at.Turn, workerSchema, &run,
			slices.Concat(flags, []string{"--resume", j.task.ID})...,
		)
		if err == nil || run.spent.Dollars != 0 || !run.spent.Refused.IsZero() || turn.Err() != nil {
			break
		}
		var started error
		first := j.task.Subject
		// What the orchestrator answered when it read the task is the worker's to follow, and no part of what the user wrote.
		settled, unread := load(j.site.asks, readID+j.task.ID)
		if unread == nil {
			first += "\n\nThe orchestrator answered these for the user:\n" + settled.Answer
		}
		// The user's principles hold for every change, and the judge holds the work to them.
		j.site.mu.Lock()
		document, exchanges, unread := j.site.said()
		j.site.mu.Unlock()
		if stated := principles(document, exchanges); unread == nil && stated != "" {
			first += "\n\nThe user's principles, which hold for this work as for all of theirs:\n" + stated
		}
		if len(j.task.Criteria) > 0 {
			first += checklist + strings.Join(j.task.Criteria, "\n- ")
		}
		run.spent, started = j.site.claude(
			turn, cmp.Or(j.task.Machine, j.site.pool), j.task.ID, j.tree, first, workerSchema, &run,
			slices.Concat(flags, []string{"--session-id", j.task.ID})...,
		)
		fresh = started == nil || run.spent.Dollars != 0
		if started == nil {
			err = nil
			break
		}
		err, run.fault = errors.Join(err, started), started
		if !strings.Contains(err.Error(), sessionLost) || errors.Is(started, errBudget) || errors.Is(started, errTurns) ||
			!run.spent.Refused.IsZero() || killed(started) || !rest(turn) {
			break
		}
		if attempt == attempts {
			err = fmt.Errorf("the session was lost and a fresh one was tried %d times: %w", attempts, err)
			break
		}
	}
	end()
	run.told = <-watched
	own := 0.0
	j.site.amend(j.task.ID, func(stored *entry) {
		// The cost is the session's running total, so the larger one is kept. A session started afresh counts from zero,
		// and what the lost one cost is kept apart. A refused run did no turn's work.
		if fresh {
			own, stored.Lost, stored.Spent = run.spent.Dollars, stored.Lost+stored.Spent, run.spent.Dollars
		} else {
			own, stored.Spent = max(run.spent.Dollars-stored.Spent, 0), max(stored.Spent, run.spent.Dollars)
		}
		if run.spent.Refused.IsZero() {
			stored.Turns++
		}
		// A run that said nothing of the weekly limit leaves what the task used as it was.
		if !run.spent.Week.IsZero() {
			if !run.spent.Week.Equal(stored.Week) {
				stored.Used, stored.Week = 0, run.spent.Week
			}
			stored.Used += run.spent.Points
		}
	})
	// Counted once what the run used is stored, so the first run to measure a point counts too.
	j.charge(own)
	return run, err
}

// watch raises a card when the worker has made no call for as long as -quiet allows, and withdraws it when a call comes
// or the turn ends. It returns the user's answer on that card once it has stopped the run, and nothing otherwise.
func (j *job) watch(ctx, turn context.Context, end context.CancelFunc) string {
	// A worker on another machine sends hq no calls, so its silence says nothing.
	if j.site.quiet <= 0 || j.task.Machine != "" {
		return ""
	}
	began, open := time.Now(), false
	var card *held
	for {
		j.site.mu.Lock()
		changed, last := j.site.changed, j.site.doing[j.task.ID]
		// A card of its task restarts the clock while it is up and as it goes: the worker was waiting on the user.
		other := slices.ContainsFunc(j.site.open, func(h *held) bool { return h.Session == j.task.ID && h != card })
		if other || open {
			began = time.Now()
		}
		open = other
		since := began
		if last.called.After(since) {
			since = last.called
		}
		// Decided and raised under the lock a call is recorded under, so a call and a card never cross. Checked under
		// the lock that settle holds too, so a canceled task, whose card settle just withdrew, never gains another.
		raise := card == nil && !other && turn.Err() == nil && time.Since(since) >= j.site.quiet
		if raise {
			card = &held{
				entry: entry{
					ID: uuid.New().String(), Kind: failure, Session: j.task.ID, Dir: j.task.Dir, Repo: j.task.Repo,
					Created: time.Now().UTC(), Cause: wentQuiet,
					Subject: "The worker has not read, edited or run anything for " + elapsed(j.site.quiet) +
						".\n\nWhat it did last: " + cmp.Or(last.doing, "nothing yet in this turn") +
						"\n\nThis card goes by itself once the worker does something again.",
				},
				Choices: []choice{{
					Question: legends[failure],
					Options:  []option{{Label: retry, Does: "Stops the worker and runs the same turn again."}},
				}},
				done: make(chan string, 1),
			}
			j.site.open = append(j.site.open, card)
		}
		j.site.mu.Unlock()
		if raise {
			j.site.push(
				ctx, card.entry, "The worker has been idle for "+elapsed(j.site.quiet)+": should hq run its turn again?",
			)
		}
		var timer <-chan time.Time
		var answer <-chan string
		if card == nil {
			timer = time.After(time.Until(since.Add(j.site.quiet)))
		} else {
			answer = card.done
		}
		select {
		case <-turn.Done():
			if card != nil {
				j.site.release(func(h *held) bool { return h == card })
			}
			return ""
		case <-changed:
		case <-timer:
		case reply, answered := <-answer:
			// hq stops a worker only on the user's tap. A card withdrawn unanswered went with a call the worker made,
			// or with its task.
			if answered {
				end()
				return reply
			}
			card = nil
		}
	}
}

// kept is a secret in the user's Bitwarden as bws lists it, leaving out its value, which hq never reads.
type kept struct {
	ID           string `json:"id"`
	Organization string `json:"organizationId"`
	Project      string `json:"projectId"`
	Key          string `json:"key"`
	Note         string `json:"note"`
}

// keep makes the secret the worker asked for in the user's Bitwarden and returns what the worker is told of it. A
// secret made at an earlier ask of the task's is found by its note instead.
func (j *job) keep(ctx context.Context, name string) (string, error) {
	if name == "" {
		return "Name the secret you need in secret, then return status " + asksSecret + " again.", nil
	}
	note := "Made by hq for task " + j.task.ID + "."
	listed, err := j.limited(ctx, gitTimeout, "", "", "", "bws", "secret", "list", "--output", "json")
	var secrets []kept
	if err == nil {
		err = json.Unmarshal([]byte(listed), &secrets)
	}
	if err != nil {
		return "", fmt.Errorf("hq could not read the secrets in your Bitwarden: %w", err)
	}
	at := slices.IndexFunc(secrets, func(secret kept) bool { return secret.Key == name && secret.Note == note })
	if at < 0 {
		made, err := j.create(ctx, name, note)
		if err != nil {
			return "", fmt.Errorf("hq could not make the secret %s in your Bitwarden: %w", name, err)
		}
		secrets, at = append(secrets, made), len(secrets)
	}
	j.site.amend(j.task.ID, func(stored *entry) {
		if !slices.Contains(stored.Secrets, name) {
			stored.Secrets = append(stored.Secrets, name)
		}
	})
	return fmt.Sprintf("hq made the secret %s in the user's Bitwarden. Its id is %s, in the organization %s and the "+
		"project %s. Its value is 26 random capital letters and digits that no one has seen, and you cannot read it. "+
		"Give it to what needs it by that id, as this repository's instructions say, then finish the task. "+
		"Your work then comes to the user before it merges.",
		name, secrets[at].ID, secrets[at].Organization, secrets[at].Project), nil
}

// create makes a new secret with a random value in the one Bitwarden project hq's access token reaches. The value
// goes from hq to Bitwarden alone.
func (j *job) create(ctx context.Context, name, note string) (kept, error) {
	var projects []kept
	listed, err := j.limited(ctx, gitTimeout, "", "", "", "bws", "project", "list", "--output", "json")
	if err == nil {
		err = json.Unmarshal([]byte(listed), &projects)
	}
	if err == nil && len(projects) != 1 {
		err = fmt.Errorf("its access token reaches %d projects, and hq makes secrets only where it reaches one",
			len(projects))
	}
	var made kept
	if err == nil {
		listed, err = j.limited(
			ctx, gitTimeout, "", "", "", "bws", "secret", "create", name, rand.Text(), projects[0].ID,
			"--note", note, "--output", "json",
		)
	}
	if err == nil {
		err = json.Unmarshal([]byte(listed), &made)
	}
	return made, err
}

// recommends matches the word Recommended that a worker writes into an option though told not to, as in "Recommended:
// Period" or "Period (recommended)". The card marks its own recommendation, so the option shows without it.
var recommends = regexp.MustCompile(
	`(?i)^(?:\(recommended\)|recommended\s*[:\x{2013}\x{2014}-])\s*|` +
		`\s*(?:\(recommended\)|[\x{2013}\x{2014}-]\s*recommended)$`,
)

// submit sorts what the worker's turn came to into a review, a decision or a failure, pushes finished work to origin
// for review, and returns the result for the orchestrator to settle.
func (j *job) submit(ctx context.Context, run result, failed error) position {
	next := position{
		Phase: settling, By: orchestrator, Turn: j.at.Turn, Streak: j.at.Streak,
		Kind: review, Report: run.Report, Options: []string{accept},
		Rejected: j.at.Rejected, Reason: j.at.Reason, Since: j.at.Since, Accepted: j.at.Accepted, Conflicts: j.at.Conflicts,
		Merge: j.at.Merge,
	}
	var exit *exec.ExitError
	switch {
	case failed != nil:
		next.Kind, next.Options, next.Cause = failure, []string{retry}, runFailed
		next.Report = "The worker's run stopped before it gave a result.\n\n" + wentWrong + failed.Error()
		// A program that exited badly, git or claude, is hq's own failure. A spent share and what the worker returned
		// are not.
		if errors.Is(failed, errBudget) {
			next.Cause = budgetSpent
			next.Report = "The worker's run was stopped at this repository's share of your weekly limit, and hq could not " +
				"read when the week ends."
		} else if errors.As(cmp.Or(run.fault, failed), &exit) {
			next.Own = "the worker's turn failed: " + failed.Error()
		}
	// A secret is the worker's to use, not to see, and its work comes to the user before it merges.
	case run.Status == asksSecret:
		told, err := j.keep(ctx, strings.TrimSpace(run.Secret))
		if err == nil {
			return position{Turn: told, Streak: j.at.Streak, Rejected: j.at.Rejected, Reason: j.at.Reason, Since: j.at.Since}
		}
		next.Kind, next.Options, next.Cause = failure, []string{retry}, toolFailed
		next.Report = "hq could not make the secret the worker asked for.\n\n" + wentWrong + err.Error()
	case run.Status == asking:
		next.Kind, next.Options, next.Artifacts = decision, nil, run.Artifacts
		for _, option := range run.Options {
			next.Options = append(next.Options, recommends.ReplaceAllString(option, ""))
		}
		// A question links the task's own pull request while that is open, so earlier work can be read beside it.
		if j.hosted != "" {
			if pull := strings.Fields(j.pull(ctx)); len(pull) > 1 && pull[0] == opened {
				next.Link = pull[1]
			}
		}
	// Accept is offered only for work the worker itself calls finished.
	case run.Status != finished:
		next.Kind, next.Options, next.Cause = failure, []string{retry}, runFailed
		next.Report = "The worker stopped without finishing its work or asking you anything.\n\nIts report: " + run.Report
	}
	// Finished work goes to the task's own branch on origin, where it can be read and reviewed. A worker cannot push;
	// hq does.
	_, missing := j.git(ctx, j.task.Dir, "remote", "get-url", origin)
	if next.Kind == review && missing == nil {
		// Shown is the list of files the card gives, and Unpushed why the work is not on origin to be read, which the card or
		// the log entry says.
		commit, err := j.fetch(ctx)
		if err == nil {
			next.Shown, next.Link, err = j.publish(ctx, commit, false)
		}
		if err != nil {
			next.Unpushed = "Not pushed for review: " + err.Error()
		}
	}
	// The orchestrator decides first. What it cannot settle from the user's words, or cannot merge, goes to the user.
	next.Asked = uuid.New().String()
	return next
}
