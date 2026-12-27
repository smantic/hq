package hq

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"uuid"

	"github.com/smantic/hq/judge"
)

const (
	// answerAsk ends the prompt of the turn that answers a worker's question for the user.
	answerAsk = "Answer the worker's question, or leave it to the user.\n"
)

// figure finds the first number in an answer that gives a task more dollars.
var figure = regexp.MustCompile(`\d+(\.\d+)?`)

// wait puts the result on the queue as a card and waits for what ends the wait: the user's answer, the merge of the
// task made to unblock the work, a push to the repository's branch that conflicts with it, or the end of the task.
func (j *job) wait(ctx context.Context, asked entry) (position, error) {
	// A card is known by what it asks, not by its summary, which the orchestrator words anew each time it is put up.
	told := digest(fmt.Sprintf("%q", append(
		[]string{j.at.Asked, j.at.Kind, j.at.Report, j.at.Shown, j.at.Note, j.at.Link, j.at.Checks},
		j.at.Options...,
	)))
	// Each showing of the card is a card of its own, so a tap on one from before hq restarted is refused.
	asked.ID, asked.Created = uuid.New().String(), j.raised(told)
	card := j.card(asked)
	// However the wait ends, the work waits on no task with no card any more.
	defer func() {
		j.site.mu.Lock()
		delete(j.site.parked, j.task.ID)
		j.site.mu.Unlock()
	}()
	// Finished work on GitHub is merged with its branch each time GitHub's webhook says that branch moved, so a conflict
	// goes back to its worker at once. A worker's question is read again then, as its options may no longer hold.
	base := ""
	if j.hosted != "" && (j.at.Kind == review || j.at.Kind == decision) {
		base, _ = j.git(ctx, j.task.Dir, "symbolic-ref", "-q", "--short", "HEAD")
	}
	pushed := j.listen(base)
	// GitHub's webhook may never reach hq, so hq reads the branch every poll for work on a review card, and for work that
	// waits with no card on a task to fix CI or hq, which someone else may have fixed by moving the branch.
	var ticks <-chan time.Time
	branch := ""
	if j.hosted != "" && (j.at.Waits != "" && j.at.Cause == stalled || base != "" && j.at.Kind == review) {
		branch, _ = j.git(ctx, j.task.Dir, "symbolic-ref", "-q", "--short", "HEAD")
	}
	if branch != "" && j.site.poll > 0 {
		ticker := time.NewTicker(j.site.poll)
		defer ticker.Stop()
		ticks = ticker.C
	}
	// Work stalled on the commit its checks failed on waits until the branch leaves it.
	seen := j.at.Broken
	for shown := false; ; {
		fix, changed, err := j.show(ctx, card, told, &shown)
		if err != nil {
			return j.at, err
		}
		if changed != nil && !fix.Answered.IsZero() {
			if next, goes := j.unblocked(asked, card, fix); goes {
				return next, nil
			}
			j.at.Waits = ""
			continue
		}
		select {
		case <-changed:
		case <-ticks:
			next, ended := j.polled(ctx, branch, base, &seen, asked, card)
			if ended {
				return next, nil
			}
		case <-pushed:
			// listen is taken before origin is fetched, so a push that lands during the fetch still wakes this.
			pushed = j.listen(base)
			next, sent := j.moved(ctx, base, asked, card)
			if sent {
				return next, nil
			}
		case answer, answered := <-card.done:
			// A card that was withdrawn unanswered went with its task.
			if !answered {
				return j.at, context.Canceled
			}
			return j.follow(ctx, asked, answer), nil
		case <-ctx.Done():
			// The card goes with its worker, so a tap while hq stops is refused instead of logged and lost.
			j.site.release(func(h *held) bool { return h == card })
			return j.at, ctx.Err()
		}
	}
}

// polled reads the branch on GitHub and is what a move from seen does to the waiting work: stalled work is checked
// again, and other work is merged with it as on a push. It returns true once the wait ends.
func (j *job) polled(ctx context.Context, branch, base string, seen *string, asked entry, card *held) (position, bool) {
	listed, err := j.git(ctx, j.task.Dir, "ls-remote", origin, "refs/heads/"+branch)
	head, _, _ := strings.Cut(listed, "\t")
	if err != nil || head == "" || head == *seen {
		return position{}, false
	}
	*seen = head
	if j.at.Waits != "" && j.at.Cause == stalled {
		j.at.Phase, j.at.Waits = settling, ""
		return j.at, true
	}
	return j.moved(ctx, base, asked, card)
}

// show reads the task the work waits on, with the channel closed when a task changes, and puts the card on the queue
// once. Work that waits on a task to fix CI or hq's process gets no card, unless that task closes unmerged.
func (j *job) show(ctx context.Context, card *held, told string, shown *bool) (entry, chan struct{}, error) {
	// The channel is taken before the task is read, so a close between the two still wakes this.
	var changed chan struct{}
	j.site.mu.Lock()
	fix, err := load(j.site.tasks, j.at.Waits)
	if j.at.Waits != "" && err == nil {
		changed = j.site.changed
	}
	// Checked under the lock that settle holds, so a canceled task never gains a card.
	showing := !*shown && (changed == nil || fix.Cause == "")
	// The Tasks page says what such work waits on.
	if changed != nil && fix.Cause != "" && fix.Answered.IsZero() {
		j.site.parked[j.task.ID] = fix.ID
	} else {
		delete(j.site.parked, j.task.ID)
	}
	if showing && ctx.Err() != nil {
		j.site.mu.Unlock()
		return fix, changed, ctx.Err()
	}
	if showing {
		j.site.open, *shown = append(j.site.open, card), true
	}
	j.site.mu.Unlock()
	if showing {
		j.tell(ctx, card, told, cmp.Or(j.at.Summary, j.at.Report))
	}
	return fix, changed, nil
}

// unblocked is where the work goes once the task made for it has closed, with true. Merged, the work goes on as Retry
// has it, except that work held for a fix to hq's process is sent back. Otherwise, it is left on its card.
func (j *job) unblocked(asked entry, card *held, fix entry) (position, bool) {
	// Work whose checks could not run has them read again once the task to fix CI or hq closes, merged or not.
	if fix.Cause == stalled {
		j.at.Phase, j.at.Waits = settling, ""
		return j.at, true
	}
	if fix.Answer != accept {
		return position{}, false
	}
	j.site.release(func(h *held) bool { return h == card })
	switch {
	case j.at.Kind == failure:
		return position{Turn: j.at.Turn, Merge: j.at.Merge}, true
	case fix.Cause == "":
		j.at.Phase, j.at.By, j.at.Reply, j.at.Streak, j.at.Waits = settling, orchestrator, "", 0, ""
		return j.at, true
	}
	// A send-back that cannot be logged is not made, and the card that was held back is shown.
	asked.ID, asked.Answered, asked.By, asked.Cause = j.at.Asked, time.Now().UTC(), orchestrator, j.at.Cause
	asked.Answer = "Sent back to the worker, once the task to fix hq's process had merged. " +
		strings.TrimSuffix(strings.TrimPrefix(j.at.Turn, sentBack), debugging[j.at.Cause])
	if write(j.site.asks, asked) != nil {
		return position{}, false
	}
	j.site.amend(j.task.ID, func(stored *entry) { stored.Sent++ })
	return position{
		Turn: j.at.Turn, Streak: j.at.Streak, Rejected: j.at.Rejected, Reason: j.at.Reason, Since: j.at.Since,
	}, true
}

// card is the card the result is put to the user on: its answers under a heading, and the pictures and videos of a
// worker's question.
func (j *job) card(asked entry) *held {
	labels := slices.Clone(j.at.Options)
	if j.at.Kind == decision || j.at.Kind == review || j.at.Kind == failure && !slices.Contains(labels, closeTask) {
		labels = append(labels, closeTask)
	}
	offered := choices(j.at.Kind, j.at.Cause, labels)
	// Accept is marked only on the judge's pass: the turn that sums a card up does not vouch for the work.
	offered.Recommended = j.at.Recommend
	if j.at.Advice != accept {
		offered.Recommended = cmp.Or(j.at.Recommend, j.at.Advice)
	}
	// Typed words wait for dollars on a task that used its budget, so only a number is asked for there.
	if j.at.Cause == exhausted {
		offered.Question = "How many dollars more? Its worker goes on with them. Pick an answer, or type another amount."
	}
	card := &held{entry: asked, Link: j.at.Link, Choices: []choice{offered}, done: make(chan string, 1)}
	// A worktree on another machine is not on hq's disk to be read, and a file of any other kind is not shown.
	for _, path := range j.at.Artifacts {
		served, known := media[strings.ToLower(filepath.Ext(path))]
		if known && j.task.Machine == "" && filepath.IsLocal(path) {
			card.Artifacts = append(card.Artifacts, artifact{
				Video: strings.HasPrefix(served, "video/"), tree: j.tree, path: path,
			})
		}
	}
	return card
}

// tell pushes the card at once, as text, since nobody sits at a worker's terminal. A card whose question, digested as
// told, was pushed before a restart is not pushed again. A push that fails still leaves the card on the queue.
func (j *job) tell(ctx context.Context, card *held, told, text string) {
	if j.task.Pushed != told {
		j.site.push(ctx, card.entry, text)
	}
	// A push hq stopped during is sent again at the next start.
	if ctx.Err() == nil {
		j.task.Pushed, j.task.Raised = told, card.Created
		j.site.amend(j.task.ID, func(stored *entry) { stored.Pushed, stored.Raised = told, card.Created })
	}
}

// raised is when the card digested as told was first put up: now, or for a card a restart shows again, the time it
// was put up before.
func (j *job) raised(told string) time.Time {
	if j.task.Pushed == told && !j.task.Raised.IsZero() {
		return j.task.Raised
	}
	return time.Now().UTC()
}

// listen is the channel GitHub's webhook closes when base moves on the task's repository. With no base there is none.
func (j *job) listen(base string) chan struct{} {
	if base == "" {
		return nil
	}
	j.site.mu.Lock()
	defer j.site.mu.Unlock()
	if j.site.pushed[j.hosted+" "+base] == nil {
		j.site.pushed[j.hosted+" "+base] = make(chan struct{})
	}
	return j.site.pushed[j.hosted+" "+base]
}

// clash merges the branch that moved into the work waiting on its card. If they conflict it leaves the merge open, logs
// the send-back, withdraws the card and returns the worker's next turn, with true. Work held no more is checked again.
func (j *job) clash(ctx context.Context, base string, asked entry, card *held) (position, bool) {
	_, unfetched := j.git(ctx, j.task.Dir, "fetch", "-q", origin)
	head, lost := j.git(ctx, j.task.Dir, "rev-parse", "refs/remotes/origin/"+base)
	before, gone := j.fetch(ctx)
	if errors.Join(unfetched, lost, gone) != nil {
		return position{}, false
	}
	// A merge that fails with no conflict is the card's to settle, and a send-back that cannot be logged is not made.
	tip, clashing, err := j.merged(ctx, before, head)
	if err != nil {
		return position{}, false
	}
	// Work held only for what merges with the user alone is checked again once the branch holds that as the work does,
	// and work too large to judge once what would land of it fits. A conflict is then met as at any merge.
	probe := *j
	again := j.at.Recommend == accept && (&merge{job: &probe, head: head, tip: tip}).reserved(ctx) == ""
	if j.at.Note == tooLarge {
		landing, err := j.git(ctx, j.task.Dir, "diff", "--text", "--no-ext-diff", "--no-textconv", head, tip)
		again = err == nil && len(landing) <= judge.Limit
	}
	if again {
		j.site.release(func(h *held) bool { return h == card })
		j.at.Phase, j.at.By, j.at.Reply = settling, orchestrator, ""
		return j.at, true
	}
	if clashing == "" {
		return position{}, false
	}
	// Files the worker left uncommitted would block leaving the merge open, and its card already says so.
	dirty, unread := j.worked(ctx, "status", "--porcelain")
	if unread != nil || dirty != "" || j.replay(ctx, head) != nil {
		return position{}, false
	}
	sent := "Not merged: GitHub says the repository's branch moved, and it now changes the same lines as the work. " +
		clashed(clashing)
	asked.ID, asked.Answer, asked.Answered, asked.By, asked.Cause =
		j.at.Asked, "Sent back to the worker. "+sent, time.Now().UTC(), orchestrator, conflicted
	if write(j.site.asks, asked) != nil {
		_, _ = j.worked(context.WithoutCancel(ctx), "merge", "--abort")
		return position{}, false
	}
	j.site.release(func(h *held) bool { return h == card })
	j.site.amend(j.task.ID, func(stored *entry) { stored.Sent++ })
	return position{
		Turn:   sentBack + sent + conflictAdvice,
		Streak: j.at.Streak, Rejected: j.at.Rejected, Reason: j.at.Reason, Since: j.at.Since,
	}, true
}

// moved is what a push to the branch does to a card. Work waiting on review is merged with it, and a worker's question
// is read again: an answer now goes to the worker, and a card that lost options is shown anew, with true.
func (j *job) moved(ctx context.Context, base string, asked entry, card *held) (position, bool) {
	if j.at.Kind != decision {
		return j.clash(ctx, base, asked, card)
	}
	offered, noted, recommended := j.at.Options, j.at.Note, j.at.Recommend
	reply := j.answer(ctx, asked, card)
	if reply != "" {
		j.at.Turn = reply
		return j.onward(), true
	}
	j.site.mu.Lock()
	// A tap while the turn ran is the user's answer, which the card's wait then follows.
	shown := !slices.Equal(offered, j.at.Options) && slices.Contains(j.site.open, card)
	if shown {
		j.site.withdraw(func(h *held) bool { return h == card })
	}
	j.site.mu.Unlock()
	if !shown {
		j.at.Options, j.at.Note, j.at.Recommend = offered, noted, recommended
		return position{}, false
	}
	left, _ := j.leave(ctx, j.at.Link)
	return left, true
}

// follow is where the task goes on the user's answer to its card: the settling of that answer, the worker's next turn
// for a task they approved, or the end of one they canceled.
func (j *job) follow(ctx context.Context, asked entry, answer string) position {
	// The card's time counts from when it was first put up, and a card put up after this answer is a new one.
	j.site.amend(j.task.ID, func(stored *entry) {
		stored.Waited += time.Since(asked.Created)
		stored.Raised = time.Time{}
	})
	j.heed(ctx, asked, answer)
	// Closed from the card, the task is canceled as from the Tasks page, with no worker turn and no checklist.
	does, method, change := asks(answer)
	if ends(j.at.Kind, answer) {
		_ = j.site.settle(j.task.ID, canceled, device)
		return position{Done: true}
	}
	// Words that ask to merge on a review are Accept, by the method they name. Words that ask for a change first send the
	// worker that change alone, and its work merges once it passes the judge and the checks, with no card.
	if j.at.Kind == review {
		j.at.Merge = ""
		if does == accept {
			j.at.Merge, answer = cmp.Or(method, accept), cmp.Or(change, accept)
		}
	}
	// Dollars given to a task that has used its budget are added to what it has used, and the same turn runs again.
	// Other words are the worker's next turn, which waits for dollars.
	if j.at.Cause == exhausted {
		dollars, err := strconv.ParseFloat(figure.FindString(answer), 64)
		if err == nil && dollars > 0 {
			// To the cent, the budget reads as the dollars it was given.
			j.site.amend(j.task.ID, func(stored *entry) {
				stored.Budget = math.Round((max(stored.Budget, stored.Total)+dollars)*100) / 100
			})
			answer = retry
		}
	}
	// Retry on a review has the orchestrator check the same work again, as when its worker reported it.
	if j.at.Kind == review && answer == retry {
		j.at.Phase, j.at.By, j.at.Reply, j.at.Streak = settling, orchestrator, "", 0
		return j.at
	}
	// Approved, the task goes on to its worker like one from the form. Words the user typed are added as changes they
	// asked for.
	if j.at.Kind == approval {
		j.site.amend(j.task.ID, func(stored *entry) {
			stored.Pending = false
			if answer != approve {
				stored.Subject += changesAsked + answer
			}
		})
		j.site.mu.Lock()
		j.site.hand()
		several := len(j.site.order) > 1
		j.site.mu.Unlock()
		// The orchestrator reads the task only now, so it orders the task beside the others now.
		if several {
			j.site.workers.Go(func() { j.site.reorder(j.site.ctx) })
		}
		return position{Turn: j.at.Turn}
	}
	// A move adds the same task, with the answers in its text, in the other directory, where it waits for the user's
	// approval. This one then closes.
	moving := j.at.Move != "" && strings.HasPrefix(answer, moveTo) && slices.Contains(j.at.Options, answer)
	if j.at.Kind == decision && moving {
		err := j.site.add(ctx, entry{
			ID: uuid.New().String(), Subject: j.task.Subject, Dir: j.at.Move, Model: j.task.Model, Session: j.task.Session,
			Moved: j.task.ID, Pending: true, Budget: j.task.Budget, Total: j.task.Total,
		})
		if err != nil {
			j.at.Note = "Not moved: " + err.Error()
			return j.at
		}
		// The task closes as canceled by whoever the Log says gave the answer: the user, or the orchestrator on their words.
		j.site.mu.Lock()
		given, _ := load(j.site.asks, asked.ID)
		j.site.mu.Unlock()
		_ = j.site.settle(j.task.ID, canceled, cmp.Or(given.By, device))
		return position{Done: true}
	}
	// Changes the user asks for on a review, and their answer to the worker's question, become part of the task, which
	// the judge and a fresh worker read.
	added := ""
	switch {
	case j.at.Kind == review && answer != accept:
		added = changesAsked + answer
	case j.at.Kind == decision:
		added = decided + answer
	}
	if added != "" {
		j.site.amend(j.task.ID, func(stored *entry) { stored.Subject += added })
	}
	j.at.Phase, j.at.By, j.at.Reply, j.at.Streak = settling, device, answer, 0
	return j.at
}

// heed keeps in the judge's history what the user's own answer on a review says of the verdict that put the work to
// them: Accept says the work was right, and words that send it back say it was not.
func (j *job) heed(ctx context.Context, asked entry, answer string) {
	j.site.mu.Lock()
	given, _ := load(j.site.asks, asked.ID)
	j.site.mu.Unlock()
	does, _, _ := asks(answer)
	judged := j.at.Cause == judgedNo || j.at.Cause == graded || j.at.Cause == heldByRule && j.at.Recommend == accept
	if j.at.Kind != review || !judged || given.By != device || answer == retry || does == closeTask || !j.yours() {
		return
	}
	// The judge's verdict is kept under the id of the settling that put the card up, and each showing of the card has
	// an id of its own.
	cases, err := judge.Recall(ctx, j.site.historyGit)
	at := slices.IndexFunc(cases, func(kept judge.Case) bool { return kept.Session == j.at.Asked })
	if err == nil && at >= 0 && cases[at].Agrees == nil {
		agrees := approved(answer) == cases[at].Passed()
		cases[at].Agrees, cases[at].Words, cases[at].Replied = &agrees, answer, time.Now().UTC()
		err = judge.Keep(ctx, j.site.historyGit, cases[at])
	}
	j.site.missed(err)
}

// ends reports whether an answer on a card of a kind closes its task: Close task, or words that ask for it, or Cancel
// on a task an agent added.
func ends(kind, answer string) bool {
	does, _, _ := asks(answer)
	return does == closeTask || kind == approval && answer == cancel
}

// apart reports whether an answer closes the task on a card of a kind that asks something else, so the card sets it
// apart: on the Queue page and in the terminal UI alike.
func apart(kind, label string) bool { return kind != closing && ends(kind, label) }

// Notes are what a proposal's card says under its text, on the Queue page and in the terminal UI alike.
func (h *held) Notes() []string {
	var notes []string
	if h.Stops != "" {
		notes = append(notes, "When it is done, this should stop: "+h.Stops)
	}
	if h.Budget > 0 {
		notes = append(notes, "If you add it, it may cost "+amount(h.Budget)+".")
	}
	if h.Unverified != "" {
		notes = append(notes, "Not verified: the last review could not tell whether this still happens. "+h.Unverified)
	}
	return notes
}

// phrase is fixed words a typed answer is read by: Close task or Accept, and gh's flag for the merge method they name.
// Words that ask for neither, such as "rebase", bring the work up to date with its branch, as every merge does.
type phrase struct{ words, does, method string }

// phrases are the fixed words typed answers are read by, longest first, so "squash and merge" is read before "merge".
var phrases = func() []phrase {
	list := make([]phrase, 0, 128)
	for _, words := range []string{
		"close task", "close the task", "close this task", "cancel task", "cancel the task", "cancel this task",
	} {
		list = append(list, phrase{words, closeTask, ""})
	}
	for _, verb := range []phrase{
		{"merge", accept, ""}, {"accept", accept, ""}, {"accept and merge", accept, ""}, {"approve", accept, ""},
		{"squash and merge", accept, squash}, {"squash merge", accept, squash},
		{"rebase and merge", accept, "--rebase"}, {"rebase", "", ""},
	} {
		for _, object := range []string{
			"", " it", " this", " the pr", " this pr", " the pull request", " this pull request", " the work", " the fix",
			" the change", " the changes",
		} {
			list = append(list, phrase{verb.words + object, verb.does, verb.method})
		}
	}
	slices.SortStableFunc(list, func(a, b phrase) int { return len(b.words) - len(a.words) })
	return list
}()

// asks reads a card's answer by the phrases: Close task for words that start with one that closes, and Accept, with the
// method named and any change asked before, for words that end with ones that merge, joined by words such as "then".
func asks(answer string) (string, string, string) {
	said, method := strings.TrimRight(flat(answer), " .!"), ""
	if folded(said, "please ", true) {
		said = said[len("please "):]
	}
	for _, closes := range phrases {
		rest, found := strings.CutPrefix(strings.ToLower(said), closes.words)
		if closes.does == closeTask && found && strings.TrimLeftFunc(rest, unicode.IsLetter) == rest {
			return closeTask, "", ""
		}
	}
	merging := false
	for said != "" {
		// Words that only say where or when, as in "merge the pr for this task after rebasing into main", come off first.
		whole := said
		for cut := true; cut; {
			cut = false
			for _, words := range []string{
				" for this task", " into main", " onto main", " on main", " to main", " after rebasing", " after a rebase",
				" please", " now",
			} {
				if folded(said, words, false) {
					said, cut = said[:len(said)-len(words)], true
				}
			}
		}
		at := slices.IndexFunc(phrases, func(merges phrase) bool {
			return merges.does != closeTask && folded(said, merges.words, false)
		})
		if at < 0 {
			said = whole
			break
		}
		// A phrase counts only as the whole answer or after a joining word: "do not merge" asks for no merge.
		before := said[:len(said)-len(phrases[at].words)]
		joins := []string{
			", and then ", " and then ", ", then ", "; then ", ". then ", " then ", ", and ", " and ", "; ", ". ", ", ",
		}
		join := slices.IndexFunc(joins, func(join string) bool { return folded(before, join, false) })
		if before != "" && join < 0 {
			said = whole
			break
		}
		merging = merging || phrases[at].does == accept
		method = cmp.Or(method, phrases[at].method)
		said = ""
		if before != "" {
			said = before[:len(before)-len(joins[join])]
		}
	}
	if !merging {
		return "", "", ""
	}
	return accept, method, said
}

// folded reports whether text starts, or else ends, with words, in any case.
func folded(text, words string, start bool) bool {
	if len(text) < len(words) {
		return false
	}
	if start {
		return strings.EqualFold(text[:len(words)], words)
	}
	return strings.EqualFold(text[len(text)-len(words):], words)
}

// settle has the orchestrator settle the worker's result if it can, or carries out the user's answer to it. It returns
// the worker's next turn, the end of the task, or the wait for the user when the result is left to them.
func (j *job) settle(ctx context.Context, asked entry) (position, error) {
	reply := j.at.Reply
	switch {
	case j.at.By == device:
	// A turn hq's own programs stopped is the user's card, once the orchestrator has looked for a task to put it right.
	case j.at.Kind == failure:
		if j.at.Own != "" {
			j.unblock(ctx, j.at.Own, false)
		}
	// Work that could not be pushed is settled all the same: the user reads only what is left to them.
	case j.at.Kind == review:
		reply = accept
	case j.at.Kind == decision:
		reply = j.answer(ctx, asked, nil)
	}
	if j.at.Kind == review && reply == accept {
		return j.land(ctx, asked)
	}
	if reply == "" {
		return j.leave(ctx, j.at.Link)
	}
	// Retry sends the turn that failed again: the user's last answer may never have reached the session.
	if j.at.Kind != failure || reply != retry {
		j.at.Turn = reply
	}
	// The user's answer to the worker's question is part of the task now, so the checklist is written again with it and
	// given to the worker.
	if j.at.Kind == decision && j.at.By == device && j.list(ctx) {
		j.at.Turn += checklist + strings.Join(j.task.Criteria, "\n- ")
	}
	return j.onward(), nil
}

// onward is the worker's next turn, with j.at.Turn as its text and what the task has been through so far.
func (j *job) onward() position {
	return position{
		Turn: j.at.Turn, Streak: j.at.Streak, Rejected: j.at.Rejected, Reason: j.at.Reason, Since: j.at.Since,
		Accepted: j.at.Accepted, Conflicts: j.at.Conflicts, Merge: j.at.Merge,
	}
}

// leave puts what is left to the user to them on a card, with what the orchestrator found. It returns the position the
// card is shown from, with a summary in plain words for a decision or a review when one can be written.
func (j *job) leave(ctx context.Context, link string) (position, error) {
	// What stopped the orchestrator, such as a tool of hq's that failed, may be put right outside the work.
	// Work left to the user on a review merges only on their next answer.
	if j.at.Kind == review {
		j.at.Options, j.at.Merge = []string{accept}, ""
		if j.at.By == orchestrator && j.at.Cause != graded {
			j.at.Options = append(j.at.Options, retry)
		}
	}
	j.at.Phase, j.at.By, j.at.Reply, j.at.Summary, j.at.Move = waiting, device, "", "", ""
	// A review card asks for the user's Accept anew, so an earlier one no longer stands.
	if j.at.Kind == review {
		j.at.Accepted, j.at.Conflicts = "", nil
	}
	if j.at.Kind == decision || j.at.Kind == review {
		j.summarize(ctx, link)
	}
	return j.at, nil
}

// summarize leads a decision or a review card with a summary in plain words when one can be written, and offers the
// move the orchestrator finds for a decision.
func (j *job) summarize(ctx context.Context, link string) {
	// The card's text and the diff come from another agent. Markers it cannot guess keep either from passing for the end.
	fence := rand.Text()
	prompt := j.brief + "\nThe card asks for a " + j.at.Kind + ". Its text, between two lines that read " + fence + ":\n" +
		fence + "\n" + j.subject(j.at.Shown, j.at.Checks, link, j.at.Unpushed, j.at.Note) + "\n" + fence + "\n"
	// Each answer comes with what it does, so the one the turn recommends is picked by what it leads to.
	prompt += "\nIts options:\n"
	for _, offered := range choices(j.at.Kind, j.at.Cause, j.at.Options).Options {
		prompt += "- " + offered.Label
		if offered.Does != "" {
			prompt += ": " + offered.Does
		}
		prompt += "\n"
	}
	var known []string
	var tasks []entry
	if j.at.Kind == decision {
		j.site.mu.Lock()
		tasks, _ = answered(j.site.tasks)
		j.site.mu.Unlock()
		known = dirs(tasks)
		prompt += "\nThe task's directory: " + j.task.Dir + "\nThe directories on hq's list:\n" + about(known)
	}
	// The worker's change alone, from where its branch left the user's. One too large is left out, and the card's text
	// stands.
	diff, err := j.git(ctx, j.task.Dir, "diff", "--text", "--no-ext-diff", "--no-textconv", "HEAD...hq/"+j.task.ID)
	if j.at.Kind == review && err == nil && diff != "" && len(diff) <= judge.Limit {
		prompt += "\nThe diff, between two lines that read " + fence + ":\n" + fence + "\n" + diff + "\n" + fence + "\n"
	}
	var summary struct {
		Summary   string `json:"summary"`
		Recommend string `json:"recommend"`
		Move      string `json:"move"`
	}
	// The card holds all it says without a summary, so a turn that fails leaves the summary out.
	_, err = j.consult(ctx, prompt+"\n"+summaryAsk, summarySchema, summaryRules, &summary)
	if err == nil {
		j.at.Summary = flat(summary.Summary)
	}
	// The card marks only an answer it offers, and none on a change the user grades before they see the judge's verdict.
	j.at.Advice = ""
	if err == nil && j.at.Cause != graded && slices.Contains(j.at.Options, summary.Recommend) {
		j.at.Advice = summary.Recommend
	}
	// The move is offered only to another repository a task has used here, so the turn cannot send the task somewhere new.
	move := filepath.Clean(strings.TrimSpace(summary.Move))
	to := named(tasks, move)
	other := move != j.task.Dir && (to == "" || to != j.task.Repo)
	if err == nil && summary.Move != "" && other && j.task.Machine == "" && slices.Contains(known, move) {
		// The option names the repository as every page does, and the move goes to the directory kept beside it.
		j.at.Move = move
		j.at.Options = append(slices.DeleteFunc(slices.Clone(j.at.Options), func(label string) bool {
			return strings.HasPrefix(label, moveTo)
		}), moveTo+entry{Dir: move, Repo: to}.Where())
	}
}

// unblock is for a stop that was hq's own, or with mend for work hq would send back a fourth time in a row: once for
// this work, the orchestrator may add a task to put it right, which runs first. Fixes never breed fixes.
func (j *job) unblock(ctx context.Context, own string, mend bool) {
	if j.task.Unblocks != "" || j.task.Machine != "" {
		return
	}
	// A task that fixes hq's process carries the cause the work was sent back for, which tells it from one that unblocks.
	rules, cause := unblockRules, ""
	switch {
	case mend && j.at.Cause == stalled:
		rules, cause = stallRules, stalled
	case mend:
		rules, cause = mendRules, j.at.Cause
	}
	j.site.mu.Lock()
	tasks, err := answered(j.site.tasks)
	j.site.mu.Unlock()
	made := slices.IndexFunc(tasks, func(other entry) bool { return other.Unblocks == j.task.ID })
	// One fault of a repository's CI stops every task in it, and they all wait on the one task open to fix it.
	if made < 0 && cause == stalled {
		made = slices.IndexFunc(tasks, func(other entry) bool {
			return other.Cause == stalled && other.Dir == j.task.Dir && other.Answered.IsZero()
		})
	}
	if err == nil && made < 0 {
		var fix struct {
			Text   string  `json:"text"`
			Dir    string  `json:"dir"`
			Budget float64 `json:"budget"`
		}
		fence := rand.Text()
		var spent spend
		spent, err = j.consult(
			ctx,
			"What the user wrote:\n"+j.wrote+"\n\nDirectories you may add the task in:\n- "+strings.Join(dirs(tasks), "\n- ")+
				"\n\nWhat stopped the work, between two lines that read "+fence+":\n"+fence+"\n"+own+"\n"+fence+"\n\n"+
				spending(tasks, j.task.Dir),
			unblockSchema, rules, &fix,
		)
		j.refused = spent.Refused
		// Only a directory the user has used may get the task, and only while the work it unblocks is still open.
		fix.Text = strings.TrimSpace(fix.Text)
		if err == nil && ctx.Err() == nil && fix.Text != "" && slices.Contains(dirs(tasks), filepath.Clean(fix.Dir)) {
			id := uuid.New().String()
			adding := entry{ID: id, Subject: fix.Text, Dir: fix.Dir, Unblocks: j.task.ID, Cause: cause, Budget: fix.Budget}
			if j.site.add(ctx, adding) == nil {
				j.at.Waits = id
				j.at.Note += j.added(fix.Text, cause)
			}
		}
	} else if err == nil && tasks[made].Answered.IsZero() {
		j.at.Waits = tasks[made].ID
		j.at.Note += j.added(tasks[made].Subject, tasks[made].Cause)
	}
}

// added is what the card says of the task hq added for the work, and of what happens once it merges.
func (j *job) added(text, cause string) string {
	switch {
	case cause == stalled:
		return "\n\nhq added a task to fix CI or hq for this: " + text +
			"\nOnce it closes, hq runs this work's checks again."
	case cause != "":
		return "\n\nhq added a task to fix its process for this: " + text +
			"\nOnce it merges, hq sends this back to the worker. If it is sent back again after that, it comes to you."
	case j.at.Kind == failure:
		return "\n\nhq added a task to unblock this: " + text + "\nOnce it merges, hq runs its worker again."
	}
	return "\n\nhq added a task to unblock this: " + text + "\nOnce it merges, hq checks this work again."
}

// answer has the orchestrator answer the worker's question with one of its options, unless the user must decide it,
// and logs that. It returns the answer, or nothing when the question is left to the user, with why in the note.
func (j *job) answer(ctx context.Context, asked entry, card *held) string {
	j.site.mu.Lock()
	document, exchanges, _ := j.site.said()
	logged, unread := answered(j.site.asks)
	j.site.mu.Unlock()
	stated := principles(document, exchanges)
	// What was answered before is what keeps a worker from asking in circles, so without it nothing is answered.
	j.at.Recommend = ""
	if unread != nil {
		j.at.Note = "hq could not read the answers given before for this task, so the orchestrator did not answer for " +
			"you. What went wrong: " + unread.Error()
		return ""
	}
	// The turn keeps no memory, so it is shown what was asked before: a worker going in circles is a reason to escalate.
	slices.SortFunc(logged, func(a, b entry) int { return a.Answered.Compare(b.Answered) })
	earlier := ""
	for _, past := range logged {
		if j.ours(past) && past.Kind == decision {
			// The answer and who gave it lead. The question is the worker's own text and comes last, marked as such.
			earlier += "- Answered by the " + strings.Replace(past.By, device, "user", 1) + ": " + flat(past.Answer) +
				". The worker had asked: " + flat(past.Subject) + "\n"
		}
	}
	var answer struct {
		Answer    string   `json:"answer"`
		Quote     string   `json:"quote"`
		Recommend string   `json:"recommend"`
		Why       string   `json:"why"`
		Invalid   []string `json:"invalid"`
	}
	spent, err := j.consult(
		ctx,
		"Principles the user has stated:\n"+stated+"\n"+j.brief+"\n"+j.landed(ctx)+
			"\nQuestions already answered for this task, oldest first:\n"+earlier+
			"\nThe worker's question:\n"+j.at.Report+"\n\nOptions:\n- "+strings.Join(j.at.Options, "\n- ")+"\n\n"+answerAsk,
		answerSchema, answerRules, &answer,
	)
	j.refused = spent.Refused
	asked.Subject += "\n\n"
	// Words are logged as the user's only when hq finds them in a principle or in what the user wrote.
	if quoted(stated+j.wrote, answer.Quote) {
		asked.Subject += "Evidence, in your words: " + flat(answer.Quote) + "\n"
	}
	asked.Subject += "Why: " + flat(answer.Why)
	asked.Answer, asked.Answered, asked.By = answer.Answer, time.Now().UTC(), orchestrator
	offered := j.at.Options
	if err == nil {
		j.at.Options = slices.DeleteFunc(slices.Clone(offered), func(option string) bool {
			return slices.Contains(answer.Invalid, option)
		})
	}
	// The card marks only an answer it still offers.
	if slices.Contains(j.at.Options, answer.Recommend) {
		j.at.Recommend = answer.Recommend
	}
	switch {
	case err != nil:
		j.at.Note = "The orchestrator's turn failed, so it did not answer for you. What went wrong: " + err.Error()
	case answer.Answer == "":
		j.at.Note = "Why this is yours to decide: " + flat(answer.Why)
	case !slices.Contains(offered, answer.Answer):
		j.at.Note = "The orchestrator picked an answer the worker did not offer, so it left this to you."
	case !slices.Contains(j.at.Options, answer.Answer):
		j.at.Note = "The orchestrator picked an answer it found cannot be done now, so it left this to you."
	default:
		// An answer that cannot be logged is not given: every decision made for the user must be one they can read.
		// A card the user answered while the turn ran keeps their answer.
		j.site.mu.Lock()
		err = errSettled
		if card == nil || slices.Contains(j.site.open, card) {
			err = write(j.site.asks, asked)
		}
		if err == nil && card != nil {
			j.site.withdraw(func(h *held) bool { return h == card })
		}
		j.site.mu.Unlock()
		if err != nil {
			j.at.Note = "hq could not log the orchestrator's answer, so it did not give it. What went wrong: " + err.Error()
			j.at.Recommend = answer.Answer
			return ""
		}
		return answer.Answer
	}
	return ""
}
