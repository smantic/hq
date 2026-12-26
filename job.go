package hq

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// job is a task in the middle of one step: the task and where it stands, with what every part of the step reads of it.
type job struct {
	site *server
	task entry
	at   position
	// tree is the task's worktree, hosted its repository on GitHub or empty, and label its pull request's branch as gh
	// names it: owner:branch when it comes from a fork.
	tree, hosted, label string
	// wrote is what the user wrote for the task in their own words, and brief the head of each prompt that says so.
	wrote, brief string
	// lineage is the task and each it was moved from, whose answers are its own too.
	lineage []string
	// refused is when the usage limit resets that refused a turn of this step deciding where the work goes: the judge, a
	// test drive, an answer to the worker's question, or the turn that adds a task to unblock it.
	refused time.Time
}

// onGitHub is the owner and name of the repository at address on GitHub, or empty for one elsewhere. The address is
// read as configured, before any insteadOf rewrite, and only one plainly GitHub's counts: a host with its name is not.
func onGitHub(address string) string {
	for _, prefix := range []string{"git@github.com:", "https://github.com/", "ssh://git@github.com/"} {
		if path, found := strings.CutPrefix(address, prefix); found {
			return strings.TrimSuffix(path, ".git")
		}
	}
	return ""
}

// job works out what one step needs of a task: its worktree, its repository on GitHub, and what the user wrote for it.
func (s *server) job(ctx context.Context, task entry, at position) *job {
	work := &job{site: s, task: task, at: at, tree: filepath.Join(s.trees, task.ID), label: "hq/" + task.ID}
	// hq's store is not on another machine. There the worktree goes beside the repository, in a folder named after it.
	if task.Machine != "" {
		work.tree = filepath.Join(task.Dir+".hq", task.ID)
	}
	// A repository on GitHub takes its work from there and lands it by pull request.
	address, err := work.git(ctx, task.Dir, "config", "--get", "remote.origin.url")
	work.hosted = onGitHub(address)
	// The pages name a repository on GitHub by its owner and name. A git that did not answer, as when the task was just
	// closed, leaves the name as it was.
	if err == nil && work.hosted != task.Repo {
		s.amend(task.ID, func(stored *entry) { stored.Repo = work.hosted })
		work.task.Repo = work.hosted
	}
	// A task the orchestrator added is in its wording. What the user wrote is the message it was made from.
	wrote, worded := task.Subject, ""
	// A task hq made to unblock another is judged by what the user wrote for that one, never by the orchestrator's words.
	if task.Unblocks != "" {
		blocked, _ := load(s.tasks, task.Unblocks)
		wrote = blocked.Subject
		if blocked.Session != "" {
			message, _ := load(s.chat, blocked.Session)
			wrote = message.Subject
		}
		worded = "The task the orchestrator made to unblock that work, which hq's own tools stopped:\n" + task.Subject
		if task.Cause != "" {
			worded = "The task the orchestrator made to fix hq's process for that work, which hq sent back three times " +
				"in a row:\n" + task.Subject
		}
		// Such a task has no checklist: the judge holds it to its purpose. One stored for it is dropped.
		if len(task.Criteria) > 0 {
			s.amend(task.ID, func(stored *entry) { stored.Criteria = nil })
			work.task.Criteria = nil
		}
	} else if task.Session != "" {
		message, _ := load(s.chat, task.Session)
		wrote, worded = message.Subject, "The task the orchestrator made from it:\n"+task.Subject
	}
	work.lineage = []string{task.ID}
	s.mu.Lock()
	for from := task.Moved; from != "" && !slices.Contains(work.lineage, from); {
		work.lineage = append(work.lineage, from)
		earlier, _ := load(s.tasks, from)
		from = earlier.Moved
	}
	s.mu.Unlock()
	// What the user asked for on this task's review cards, and answered on its decision cards, is in their own words
	// too. Only a paired device writes those answers.
	if worded != "" {
		s.mu.Lock()
		logged, _ := answered(s.asks)
		s.mu.Unlock()
		slices.SortFunc(logged, func(a, b entry) int { return a.Answered.Compare(b.Answered) })
		for _, past := range logged {
			switch {
			case !work.ours(past) || past.By != device:
			case past.Kind == review && past.Answer != accept && past.Answer != retry:
				wrote += changesAsked + past.Answer
			case past.Kind == decision:
				wrote += decided + past.Answer
			}
		}
	}
	work.wrote, work.brief = wrote, "What the user wrote:\n"+wrote+"\n"
	if worded != "" {
		work.brief += "\n" + worded + "\n"
	}
	return work
}

// ours reports whether a logged answer was given for this task, or for one it was moved from, less the move itself.
func (j *job) ours(past entry) bool {
	return past.Session == j.task.ID ||
		slices.Contains(j.lineage, past.Session) && !strings.HasPrefix(past.Answer, moveTo)
}

// subject is the text of the card or log entry for the result the task stands at: the summary when there is one, the
// worker's report, then parts.
func (j *job) subject(parts ...string) string {
	lead := ""
	if j.at.Summary != "" {
		lead = inShort + j.at.Summary
	}
	return strings.Join(slices.DeleteFunc(
		slices.Concat([]string{lead, j.at.Report}, parts),
		func(part string) bool { return part == "" },
	), "\n\n")
}

// consult runs one turn of the orchestrator's for the task, within chatTimeout, with any flags given, and counts what
// it cost against the task's budget.
func (j *job) consult(ctx context.Context, prompt, schema, rules string, result any, flags ...string) (spend, error) {
	limited, stop := context.WithTimeout(ctx, chatTimeout)
	defer stop()
	spent, err := j.site.claude(
		limited, "", "", filepath.Dir(j.site.chat), prompt, schema, result, slices.Concat(flags, silent, []string{rules})...,
	)
	j.charge(spent, spent.Dollars)
	return spent, err
}

// charge counts dollars one of the task's runs cost against its budget and, for a run that named its week, against its
// repository's share of that week.
func (j *job) charge(spent spend, dollars float64) {
	if dollars <= 0 {
		return
	}
	j.site.amend(j.task.ID, func(stored *entry) {
		stored.Total += dollars
		// A run that said nothing of the weekly limit leaves what the task used this week as it was.
		if spent.Week.IsZero() {
			return
		}
		if !spent.Week.Equal(stored.Week) {
			stored.Used, stored.Week = 0, spent.Week
		}
		stored.Used += dollars
	})
}
