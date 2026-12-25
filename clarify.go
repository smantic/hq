package hq

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"uuid"
)

// reading is what the orchestrator's read of a task gives: each choice left open, with its answers, the recommended
// one first and why, the user's words that settle it, whether only they may decide it, and the budget it recommends.
type reading struct {
	Questions []struct {
		Question  string   `json:"question"`
		Options   []string `json:"options"`
		Quote     string   `json:"quote"`
		Why       string   `json:"why"`
		Important bool     `json:"important"`
	} `json:"questions"`
	Budget float64 `json:"budget"`
}

// clarify has the orchestrator read a task typed on the Tasks page before its worker first starts. The first choice
// left to the user waits for their answer. It reports whether the step ends there, with the position and error.
func (j *job) clarify(ctx context.Context) (position, bool, error) {
	// One that hq has held back for a limit was read before it was held: only hq gives such a task a start time.
	// One moved here was read where it was first added.
	_, missing := j.limited(ctx, gitTimeout, j.task.Machine, "", "", "test", "-e", filepath.Join(j.tree, ".git"))
	if missing == nil || ctx.Err() != nil || j.task.Session != "" || j.task.Unblocks != "" || j.task.Moved != "" ||
		!j.task.Start.IsZero() {
		return j.at, false, nil //nolint:nilerr // a work tree not made yet is an answer, not a failure
	}
	// A choice whose card was up when hq stopped is asked again as it was, with no new read.
	if j.task.Asking != nil {
		asking, err := j.inquire(ctx, *j.task.Asking)
		return j.at, asking, err
	}
	open, read, err := j.read(ctx, "")
	switch {
	case ctx.Err() != nil:
		return j.at, true, ctx.Err()
	// Refused at a usage limit, the task is read once the limit resets. Its worker would be refused as well.
	case err != nil && !read.Refused.IsZero():
		select {
		case <-time.After(max(time.Until(read.Refused), shortestWait)):
			return j.at, true, nil
		case <-ctx.Done():
			return j.at, true, ctx.Err()
		}
	case err != nil:
		return position{ //nolint:nilerr // the failure is reported to the user in the position
			Phase: waiting, By: device, Turn: j.at.Turn, Kind: failure,
			Report:  "The orchestrator could not read the task before its worker started.\n\n" + wentWrong + err.Error(),
			Options: []string{retry}, Cause: toolFailed,
		}, true, nil
	case len(open) > 0:
		// The task is read again with the answer, and may be asked about again.
		asking, err := j.inquire(ctx, open[0])
		return j.at, asking, err
	}
	return j.at, false, nil
}

// read has the orchestrator read the task against the repository as it is now, and returns the choices it leaves to
// the user. A card on the queue is given as shown, so a choice it still leaves open keeps its words.
func (j *job) read(ctx context.Context, shown string) ([]choice, spend, error) {
	j.site.mu.Lock()
	document, exchanges, _ := j.site.said()
	tasks, _ := answered(j.site.tasks)
	j.site.mu.Unlock()
	var check reading
	stated := principles(document, exchanges)
	read, err := j.consult(
		ctx,
		"Principles the user has stated:\n"+stated+"\nThe directory: "+j.task.Where()+
			"\n\nThe task:\n"+j.task.Subject+"\n\n"+j.landed(ctx)+"\n"+spending(tasks, j.task.Dir)+"\n"+shown+clarifyAsk,
		clarifySchema, clarifyRules, &check,
	)
	if err != nil {
		return nil, read, err
	}
	// The first budget the orchestrator gives is the task's. Only the user's answer on its card raises it.
	if check.Budget > 0 {
		j.site.amend(j.task.ID, func(stored *entry) {
			if stored.Budget == 0 {
				stored.Budget = check.Budget
			}
		})
	}
	open, err := j.sift(stated, check)
	return open, read, err
}

// landed lists the latest commits on the repository's main branch, as origin has it for GitHub, and the open pull
// requests its owner and collaborators have there, for a turn that reads a task. What cannot be read says so.
func (j *job) landed(ctx context.Context) string {
	branch := "HEAD"
	if j.hosted != "" {
		_, _ = j.git(ctx, j.task.Dir, "fetch", "-q", origin)
		named, err := j.git(ctx, j.task.Dir, "symbolic-ref", "-q", "--short", "HEAD")
		if err == nil {
			branch = "origin/" + named
		}
	}
	log, err := j.git(ctx, j.task.Dir, "log", "-n", "50", "--format=- %h %s", branch)
	if err != nil {
		log = "could not be read: " + err.Error()
	}
	listed := "The latest commits on main, the latest first:\n" + log + "\n"
	if j.hosted == "" {
		return listed
	}
	printed, err := j.gh(
		ctx, gitTimeout, "", "api", "repos/"+j.hosted+"/pulls?state=open&per_page=100", "--paginate",
		"--jq", ".[] | {association: .author_association, number, title, body}",
	)
	pulls, count := "", 0
	for line := range strings.Lines(printed) {
		var pull struct {
			Association, Title, Body string
			Number                   int
		}
		if err == nil {
			err = json.Unmarshal([]byte(line), &pull)
		}
		// Anyone may open a pull request on a public repository, so only those of people its owner let in are read.
		if count < 30 && slices.Contains([]string{"OWNER", "MEMBER", "COLLABORATOR"}, pull.Association) {
			count++
			pulls += fmt.Sprintf("- #%d %s\n%s\n\n", pull.Number, pull.Title, pull.Body)
		}
	}
	switch {
	case err != nil:
		pulls = "could not be read: " + err.Error()
	case pulls == "":
		pulls = "none"
	}
	// A pull request's text is often another agent's. A marker it cannot guess keeps it from passing for the end.
	fence := rand.Text()
	return listed + "\nOpen pull requests, between two lines that read " + fence + ":\n" + fence + "\n" +
		strings.TrimRight(pulls, "\n") + "\n" + fence + "\n"
}

// spending lists up to ten tasks closed in dir, the latest first, each with how it ended and the points it used, for a
// turn that recommends a budget. A task closed before it was measured is left out.
func spending(tasks []entry, dir string) string {
	closed := slices.DeleteFunc(slices.Clone(tasks), func(task entry) bool {
		return task.Dir != dir || task.Answered.IsZero() || task.Total == 0
	})
	slices.SortFunc(closed, func(a, b entry) int { return b.Answered.Compare(a.Answered) })
	listed := "Tasks closed in this directory, the latest first, with the points each used:\n"
	if len(closed) == 0 {
		listed += "none yet\n"
	}
	for _, task := range closed[:min(len(closed), 10)] {
		title, _, _ := strings.Cut(task.Subject, "\n")
		listed += fmt.Sprintf("- %s, %.1f points: %s\n", task.Answer, task.Total, title)
	}
	return listed
}

// sift answers each choice that is not the user's to decide, or that their own words settle, with its first option,
// and logs those answers with the orchestrator's reason and the words. It returns the choices left to the user.
func (j *job) sift(stated string, check reading) ([]choice, error) {
	var open []choice
	now := time.Now().UTC()
	settled := entry{
		ID: readID + j.task.ID, Kind: question, Session: j.task.ID, Dir: j.task.Dir, Repo: j.task.Repo,
		Machine: j.task.Machine, Created: now, Answered: now, By: orchestrator,
	}
	for _, listed := range check.Questions {
		asked := choice{Question: flat(listed.Question), Why: flat(listed.Why)}
		for _, label := range listed.Options {
			label = flat(label)
			if label != "" {
				asked.Options = append(asked.Options, option{Label: label})
			}
		}
		evidence := quoted(stated+j.task.Subject, listed.Quote)
		switch {
		case asked.Question == "":
		case len(asked.Options) > 0 && (!listed.Important || evidence):
			settled.Answer += asked.Question + " Answer: " + asked.Options[0].Label + "\n"
			settled.Subject += asked.Question + "\n"
			if evidence {
				settled.Subject += "Evidence, in your words: " + flat(listed.Quote) + "\n"
			}
			settled.Subject += "Why: " + flat(listed.Why) + "\n\n"
		default:
			open = append(open, asked)
		}
	}
	// Each read replaces what the one before it settled, so the worker is never told an answer the user's reply has
	// since changed.
	if settled.Answer == "" {
		_ = os.Remove(filepath.Join(j.site.asks, settled.ID+".md"))
		return open, nil
	}
	// An answer that cannot be logged is not given: every decision made for the user must be one they can read.
	return open, write(j.site.asks, settled)
}

// inquire puts a question to the user on a card and waits for the answer, which joins the task's text, so a restart
// asks only what is still open. On GitHub the task is read again each time its branch moves: false once nothing is.
func (j *job) inquire(ctx context.Context, asked choice) (bool, error) {
	base := ""
	if j.hosted != "" {
		base, _ = j.git(ctx, j.task.Dir, "symbolic-ref", "-q", "--short", "HEAD")
	}
	pushed := j.listen(base)
	// The card marks the answer the orchestrator would give, the first of its options, and its text says why.
	text := strings.TrimSpace(asked.Question + "\n\n" + asked.Why)
	recommended := ""
	if len(asked.Options) > 0 {
		recommended = asked.Options[0].Label
	}
	shown := "A card on the queue asks the user this now:\n" + asked.Question + "\nIts options:\n"
	for _, offered := range asked.Options {
		shown += "- " + offered.Label + "\n"
	}
	shown += "If it is still the user's to decide, list it first in these words, " +
		"without each option that no longer holds.\n\n"
	// The card is known by its question, its options and why the orchestrator would pick the first.
	told := digest(asked.Why + "\n" + shown)
	card := &held{
		entry: entry{
			ID: uuid.New().String(), Kind: question, Session: j.task.ID, Dir: j.task.Dir, Repo: j.task.Repo,
			Machine: j.task.Machine, Created: j.raised(told), Subject: text,
		},
		Choices: []choice{{
			Question: legends[question],
			Options: append(
				slices.Clip(asked.Options), option{Label: closeTask, Does: does[[2]string{question, closeTask}]},
			),
			Recommended: recommended,
		}},
		done: make(chan string, 1),
	}
	j.site.mu.Lock()
	// Checked under the lock that settle holds, so a canceled task never gains a card.
	if ctx.Err() != nil {
		j.site.mu.Unlock()
		return true, ctx.Err()
	}
	j.site.open = append(j.site.open, card)
	j.site.mu.Unlock()
	j.site.amend(j.task.ID, func(stored *entry) { stored.Asking = &asked })
	j.tell(ctx, card, told, text)
	for {
		select {
		case answer, answered := <-card.done:
			// A card that was withdrawn unanswered went with its task.
			does, _, _ := asks(answer)
			switch {
			case answered && does == closeTask:
				_ = j.site.settle(j.task.ID, canceled, device)
			case answered:
				j.site.amend(j.task.ID, func(stored *entry) {
					stored.Subject += "\n\nhq asked: " + asked.Question + "\nYou answered: " + answer
					stored.Waited += time.Since(card.Created)
					stored.Asking, stored.Pushed, stored.Raised = nil, "", time.Time{}
				})
			}
			return true, ctx.Err()
		case <-pushed:
			// listen is taken before origin is fetched, so a push that lands during the read still wakes this.
			pushed = j.listen(base)
			left, _, err := j.read(ctx, shown)
			same := len(left) > 0 && left[0].Question == asked.Question && slices.Equal(left[0].Options, asked.Options)
			if err != nil || same {
				continue
			}
			j.site.mu.Lock()
			// A tap while the read ran is the user's answer, which the next pass takes.
			still := slices.Contains(j.site.open, card)
			if still {
				j.site.withdraw(func(h *held) bool { return h == card })
			}
			j.site.mu.Unlock()
			switch {
			case !still:
				continue
			case len(left) == 0:
				j.site.amend(j.task.ID, func(stored *entry) { stored.Asking = nil })
				return false, nil
			}
			return j.inquire(ctx, left[0])
		case <-ctx.Done():
			j.site.release(func(h *held) bool { return h == card })
			return true, ctx.Err()
		}
	}
}
