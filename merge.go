package hq

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// The end of a test run holds its failures; the whole of it would bury the card.
	outputLimit = 2000
	// None started by this time means none will start unasked, so hq closes and reopens the pull request to start them,
	// and again after as long once more.
	startWait = 30 * time.Second
	// Checks that could not run, pending or never started, are run again this many times before hq gives up on them.
	rechecks = 2
	// GitHub says whether a pull request merges within seconds of a push. Past this many asks, the merge itself finds out.
	unknownLimit = 10
	// ciScript is the script that runs a repository's CI. hq runs it on the worker's commit before GitHub's checks.
	ciScript = ".github/scripts/ci"

	judgeSchema = `{"type":"object","properties":{"meets":{"type":"boolean"},"nothing_extra":{"type":"boolean"},` +
		`"low_risk":{"type":"boolean"},"certain":{"type":"boolean"},"why":{"type":"string"},` +
		`"criteria":{"type":"array","items":{"type":"object","properties":{"criterion":{"type":"string"},` +
		`"met":{"type":"boolean"}},"required":["criterion","met"]}}},` +
		`"required":["meets","nothing_extra","low_risk","certain","why","criteria"]}`
)

// land checks accepted work and merges it, again while the repository's branch keeps moving under it. It closes the
// task, sends work its worker can put right back to it, or leaves the work to the user.
func (j *job) land(ctx context.Context, asked entry) (position, error) {
	merging := merge{job: j, asked: asked, link: j.at.Link}
	j.at.Waits = ""
	// Note is why the orchestrator or the merge stopped short.
	for number := 1; ; number++ {
		merging.moved, j.at.Cause = false, ""
		j.at.Note = merging.pass(ctx)
		// Another merge that landed while this work was checked is no fault of the work's: it is checked again on top of it.
		if !merging.moved || number == unattended {
			break
		}
	}
	if j.at.Note == "" {
		// A close that cannot be stored leaves the task open; its worker is asked again at the next start.
		// A task marked done needs its worktree no more. Its branch stays, as the record of what the merge brought in.
		if j.site.settle(j.task.ID, accept, j.at.By) == nil {
			_, _ = j.limited(context.WithoutCancel(ctx), gitTimeout, j.task.Machine, "", "", "rm", "-rf", j.tree)
			// What merged may meet a goal, or change the goals, so they are read again. Goals are kept on hq's machine only.
			if j.task.Machine == "" {
				j.site.workers.Go(func() { j.site.round(j.site.ctx, j.task.Dir) })
			}
		}
		return position{Done: true}, nil
	}
	asked.Subject, asked.Answer, asked.Answered, asked.By, asked.Cause =
		j.subject(j.at.Shown, j.at.Checks, merging.link), "Sent back to the worker. "+j.at.Note, time.Now().UTC(),
		orchestrator, j.at.Cause
	// Checks that could not run put up no card: work not to blame waits with none on a task to fix CI or hq. Other work
	// goes back to its worker however often in a row, so only the budget it runs out of reaches the user.
	stall := j.at.Cause == stalled
	if stall && !merging.back && ctx.Err() == nil {
		j.unblock(ctx, j.at.Note, true)
		asked.Answer = "Waiting, with no card, on a task to fix CI or hq. " + j.at.Note
		if j.at.Waits != "" && write(j.site.asks, asked) == nil {
			j.at.Phase = waiting
			return j.at, nil
		}
		asked.Answer = "Sent back to the worker. " + j.at.Note
		merging.back, merging.red = true, true
	}
	// Work the worker can put right goes back to it without a card, a few times and never unlogged. Then the user sees it.
	if merging.own != "" && j.at.By == orchestrator && !merging.back {
		j.unblock(ctx, merging.own, false)
	}
	// Work sent back three times in a row waits, with no card, on a task that fixes hq's process, then goes back again.
	capped := j.at.Streak == unattended && !stall
	if merging.back && (j.at.By != device || merging.red) && capped {
		j.at.Turn = sentBack + j.at.Note + debugging[j.at.Cause]
		j.unblock(ctx, j.at.Note, true)
	}
	if j.at.By == device && !merging.red || !merging.back || capped || ctx.Err() != nil ||
		write(j.site.asks, asked) != nil {
		return j.leave(ctx, merging.link)
	}
	j.site.amend(j.task.ID, func(stored *entry) { stored.Sent++ })
	// The user's own Accept, tapped or typed, was for the work as it stood. What the worker puts right is settled anew.
	if j.at.By == device {
		j.at.Merge = ""
	}
	return position{
		Turn: sentBack + j.at.Note + debugging[j.at.Cause], Streak: j.at.Streak + 1,
		Rejected: j.at.Rejected, Reason: j.at.Reason, Since: j.at.Since, Accepted: j.at.Accepted, Conflicts: j.at.Conflicts,
		Merge: j.at.Merge,
	}, nil
}

// merge is accepted work on its way into the repository's branch: what its passes find and what the last one left.
type merge struct {
	*job
	// asked is the log entry of the orchestrator's acceptance, and link the pull request's address.
	asked entry
	link  string
	// The commits a pass works between, and where it pushes when origin is not GitHub.
	branch, target, head, before, tip string
	pushing                           bool
	// moved is set when the repository's branch moved while a pass checked the work.
	moved bool
	// back is set when the reason the work did not land is one its worker can put right. red is set when that reason is
	// the pull request's checks or a conflict, which go back to the worker even from the user's own tap.
	back, red bool
	// accepted is set when the user's Accept is for the worker's files this pass merges. Only then does it stand through
	// a conflict, and push hidden files.
	accepted bool
	// own is set when one of hq's own tools stopped the merge: what hq wrote of it and what the tool said, never the
	// worker's text.
	own string
	// judged is the digest of the diff the judge passed, and reason what it said of it.
	judged, reason string
	// resolved is how the worker resolved the conflicts after the user's Accept, the diff the judge then reads, and
	// touched the files that resolution changed.
	resolved string
	touched  []string
	// ran is what the card says of hq's run of the repository's CI script on the worker's commit.
	ran string
}

// pass checks the work once against the repository's branch as it is now, and lands it. It returns why the work did
// not land, or nothing when it has.
func (m *merge) pass(ctx context.Context) string {
	// A step given out again after its merge finds the work on GitHub's branch already. Merging it again would find
	// nothing.
	if m.hosted != "" && strings.HasPrefix(m.pull(ctx), "MERGED ") {
		return ""
	}
	note := m.locate(ctx)
	if note != "" {
		return note
	}
	// The user's Accept is for the worker's files their card was made from. A commit since that changes them is checked
	// as other work is, and put to them on a new card.
	tree, err := m.git(ctx, m.task.Dir, "rev-parse", m.before+"^{tree}")
	if err != nil {
		m.at.Cause = toolFailed
		return "Not merged: " + err.Error()
	}
	m.accepted = m.at.By == device && tree == m.at.Tree
	m.at.Tree = tree
	// The repository's branch goes into the work first, so what is listed, tested and judged is what lands.
	shown := m.at.Shown
	note = m.combine(ctx)
	if note != "" {
		return note
	}
	// Each check runs before the judge, so work left to the user is work GitHub would merge. The worker's commit is the
	// same on every pass, so its CI script runs until it has passed once.
	if m.ran == "" {
		m.at.Checks = ""
		note = m.script(ctx)
		if note != "" {
			return note
		}
	}
	if m.hosted != "" {
		// Once the branch has moved past the work, the pull request holds hq's merge of it: GitHub merges without the
		// merge drivers in .gitattributes, and runs no checks on a pull request it finds conflicting.
		note = m.checks(ctx, m.tip)
		if note != "" {
			return note
		}
	}
	note = m.stale(shown)
	if note != "" {
		return note
	}
	if m.at.By == orchestrator {
		note = m.vet(ctx)
		if note != "" {
			return note
		}
	}
	// GitHub merges only by a method the repository allows: a merge commit first, then a squash, then a rebase.
	var method string
	if m.hosted != "" {
		method, note = m.method(ctx)
		if note != "" {
			return note
		}
	}
	if m.at.By == orchestrator {
		m.asked.Subject, m.asked.Answer, m.asked.Answered, m.asked.By =
			m.subject(m.at.Shown, m.at.Checks, m.link, m.at.Unpushed, m.reason), accept, time.Now().UTC(), orchestrator
		// A merge that cannot be logged is not made: every decision made for the user must be one they can read.
		err := write(m.site.asks, m.asked)
		if err != nil {
			m.at.Cause = toolFailed
			return "Not merged: " + err.Error()
		}
	}
	if m.hosted == "" {
		return m.forward(ctx)
	}
	// The merge names the commit the checks passed on, so one the worker pushed since is not merged unchecked. It is
	// never cut off by a cancel.
	printed, err := m.gh(
		context.WithoutCancel(ctx), gitTimeout, "",
		"pr", "merge", m.label, method, "--match-head-commit", m.tip,
	)
	if err != nil && !strings.HasPrefix(m.pull(ctx), "MERGED ") {
		if m.at.By == orchestrator {
			_ = os.Remove(filepath.Join(m.site.asks, m.asked.ID+".md"))
		}
		said := err.Error() + "\n" + printed
		// GitHub merges without the repository's own merge drivers, onto its branch as it is by then. hq merges that
		// branch in again: what then clashes goes to the worker, and a clean merge is pushed, checked and merged.
		if strings.Contains(said, "cannot be cleanly created") || strings.Contains(said, "has merge conflicts") ||
			strings.Contains(said, "not up to date with the base branch") {
			m.moved, m.at.Cause = true, conflicted
			return "Not merged: GitHub still says the pull request conflicts with the repository's branch, after hq merged " +
				"that branch into the work " + strconv.Itoa(unattended) + " times without a conflict.\n" + said
		}
		m.at.Cause = mergeRefused
		return "Not merged: GitHub refused to merge the pull request.\n" +
			"Its reason is not a conflict, so a worker cannot put it right. GitHub said:\n" + said
	}
	return ""
}

// stale is why the user's Accept does not stand, when what they accepted has changed since their card: the worker's
// files, or the list of files that would land, which moves with the repository's branch.
func (m *merge) stale(shown string) string {
	switch {
	case m.at.By != device:
		return ""
	case !m.accepted:
		m.at.Cause = movedOn
		return "Not merged: the work has changed since this card was made. Accept again if it is right."
	case m.at.Shown != shown:
		m.at.Cause = movedOn
		return "Not merged: what would land has changed since this card was made. Accept again if the list above is right."
	}
	return ""
}

// vet is the orchestrator's check of work before it merges without the user. It returns why the work may not merge.
func (m *merge) vet(ctx context.Context) string {
	note := m.resolution(ctx)
	// The rules hold back work that may merge only with the user, and their word to merge is on the card.
	if note == "" && m.at.Merge == "" {
		note = m.rules(ctx)
	}
	if note == "" {
		note = m.files(ctx)
	}
	if note == "" {
		note = m.judge(ctx)
	}
	return note
}

// method is gh's flag for the merge method the user named, if the repository on GitHub allows it, or else the first
// one it allows. It returns why there is none.
func (m *merge) method(ctx context.Context) (string, string) {
	allowed, err := m.limited(
		ctx, gitTimeout, m.task.Machine, m.task.Dir, "", "gh", "repo", "view", m.hosted,
		"--json", "mergeCommitAllowed,squashMergeAllowed,rebaseMergeAllowed",
		"--jq", `[.mergeCommitAllowed, .squashMergeAllowed, .rebaseMergeAllowed] | map(tostring) | join(" ")`,
	)
	flags, said := []string{"--merge", squash, "--rebase"}, strings.Fields(allowed)
	for _, flag := range append([]string{m.at.Merge}, flags...) {
		index := slices.Index(flags, flag)
		if err == nil && index >= 0 && index < len(said) && said[index] == "true" {
			return flag, ""
		}
	}
	if err != nil {
		allowed += "\n" + err.Error()
	}
	m.at.Cause = toolFailed
	m.own = "hq could not read which merge methods the repository allows: " + strings.TrimSpace(allowed)
	return "", "Not merged: " + m.own
}

// locate finds the two ends of the merge: the repository's branch, with the checkout brought level with origin when
// that is not GitHub, and the worker's own commit. It returns why the work cannot be merged between them.
func (m *merge) locate(ctx context.Context) string {
	// Work left uncommitted would stay behind.
	dirty, err := m.worked(ctx, "status", "--porcelain")
	if err == nil && dirty != "" {
		err, m.back = errors.New("the worker left files uncommitted:\n"+dirty), true
	}
	// A checkout that is on no branch, as in the middle of a rebase, has nowhere for the work to go.
	var detached error
	m.branch, detached = m.git(ctx, m.task.Dir, "symbolic-ref", "-q", "HEAD")
	if detached != nil {
		detached = errors.New("the repository is not on a branch")
	}
	// Work for a repository with an origin lands there too, so the checkout is first brought level with origin's branch.
	// One that holds more lands the work in the checkout alone: commits the user has not pushed are theirs to publish.
	m.target, m.pushing = "", false
	if err == nil && detached == nil && m.hosted == "" {
		m.target, _ = m.git(ctx, m.task.Dir, "remote", "get-url", "--push", origin)
		_, unread := m.git(ctx, m.task.Dir, "fetch", m.target, m.branch)
		if m.target != "" && unread == nil {
			theirs, _ := m.git(ctx, m.task.Dir, "rev-parse", "FETCH_HEAD")
			_, _ = m.git(context.WithoutCancel(ctx), m.task.Dir, "merge", "--ff-only", "--no-overwrite-ignore", theirs)
			level, _ := m.git(ctx, m.task.Dir, "rev-parse", "HEAD")
			m.pushing = level == theirs
		}
	}
	var lost error
	m.head, lost = m.git(ctx, m.task.Dir, "rev-parse", "HEAD")
	// Work for GitHub lands on origin's branch, so that is what goes into it, as origin has it now.
	if m.hosted != "" && detached == nil {
		_, unfetched := m.git(ctx, m.task.Dir, "fetch", "-q", origin)
		m.head, lost = m.git(
			ctx, m.task.Dir, "rev-parse", "refs/remotes/origin/"+strings.TrimPrefix(m.branch, "refs/heads/"),
		)
		lost = errors.Join(unfetched, lost)
	}
	var gone error
	m.before, gone = m.fetch(ctx)
	err = errors.Join(err, detached, lost, gone)
	if err == nil {
		return ""
	}
	// Only git failing to read the repository's branch is hq's own. Files the worker left, a checkout on no branch,
	// and a clone of the worker's that cannot be read, whose errors can carry text the worker chose, are not.
	if lost != nil && detached == nil {
		m.own = "hq could not read the repository's branch: " + lost.Error()
	}
	switch {
	case dirty != "":
		m.at.Cause = leftUncommitted
	case m.own != "" || gone != nil:
		m.at.Cause = toolFailed
	default:
		m.at.Cause = movedOn
	}
	return "Not merged: " + err.Error()
}

// combine merges the repository's branch into the work and lists what would land. A conflict is left open in the
// worktree for the worker to resolve.
func (m *merge) combine(ctx context.Context) string {
	var clashing string
	var err error
	m.tip, clashing, err = m.merged(ctx, m.before, m.head)
	switch {
	// A conflict is left open for the worker, which knows what its change is for. Its commit ends the merge.
	case clashing != "":
		err = m.replay(ctx, m.head)
		if err != nil {
			m.at.Cause = toolFailed
			return "Not merged: the repository's branch changed the same lines as the work, " +
				"and hq could not leave the merge open in the worktree: " + err.Error()
		}
		m.back, m.red = true, true
		m.at.Cause = conflicted
		// The user's Accept stands while the worker resolves this, and any conflict after it, alone.
		if m.accepted {
			m.at.Accepted, m.at.Conflicts = m.before, nil
		}
		if m.at.Accepted != "" {
			m.at.Conflicts = append(m.at.Conflicts, strings.Split(clashing, "\n")...)
		}
		return "Not merged: the repository's branch changed the same lines as the work. " + clashed(clashing)
	case err != nil:
		m.at.Cause = conflicted
		return "Not merged: the repository's branch does not merge into the work.\n" + err.Error()
	}
	stat, err := m.git(ctx, m.task.Dir, "diff", "--stat", m.head, m.tip)
	if err != nil {
		m.at.Cause = toolFailed
		return "Not merged: " + err.Error()
	}
	m.at.Shown = stat
	return ""
}

// resolution reads how the worker resolved the conflicts hq sent the user's accepted work back for: the diff from git's
// merge of that work, each conflict marked, to what would land. It returns why the user is asked again instead.
func (m *merge) resolution(ctx context.Context) string {
	m.resolved, m.touched = "", nil
	if m.at.Accepted == "" {
		return ""
	}
	marked, _, err := m.merged(ctx, m.at.Accepted, m.head)
	changed := ""
	if err == nil {
		changed, err = m.git(ctx, m.task.Dir, "diff", "--name-only", "--no-renames", "-z", marked, m.tip)
	}
	if err == nil {
		m.resolved, err = m.git(ctx, m.task.Dir, "diff", "--text", "--no-ext-diff", "--no-textconv", marked, m.tip)
	}
	if err != nil {
		m.at.Cause = toolFailed
		return "Not merged: hq could not read how the worker resolved the conflict: " + err.Error()
	}
	extra := ""
	for _, path := range strings.Split(changed, "\x00") {
		if path != "" {
			m.touched = append(m.touched, path)
		}
		if path != "" && !slices.Contains(m.at.Conflicts, path) {
			extra += "\n" + path
		}
	}
	if extra != "" {
		m.at.Cause = heldByRule
		return "Not merged: you accepted this work, and hq sent it back for a conflict. " +
			"Since then the worker also changed files that did not conflict, so it needs your Accept again:" + extra
	}
	return ""
}

// rules is why the orchestrator may not merge this work without the user whatever a judge says of it: where the work
// is, how its task came to be, or that no test checks it.
func (m *merge) rules(ctx context.Context) string {
	// The rule below reads the principles folder on hq's own disk, which says nothing of a repository elsewhere.
	if m.task.Machine != "" {
		m.at.Cause = heldByRule
		return "Not merged: this work is on " + m.task.Machine +
			", where hq cannot yet check a change against your principles folder, so it merges only with you."
	}
	// The user's own Accept, which the worker's resolution of a conflict keeps, settles what they asked for.
	if m.wrote == "" && m.at.Accepted == "" {
		m.at.Cause = heldByRule
		return "Not merged: the message this task was made from is gone, so nothing shows what you asked for."
	}
	// A task hq proposed, in a review of its work or a loop's read of a repository, is the user's only by a tap, so its
	// work is theirs to read too.
	proposed, err := load(m.site.asks, m.task.ID)
	if err == nil && proposed.Kind == proposal && m.at.Accepted == "" {
		m.at.Cause = heldByRule
		return "Not merged: hq proposed this task itself, so its work merges only with you."
	}
	// A secret hq made for the task's worker is placed only on the user's word.
	if len(m.task.Secrets) > 0 && m.at.Accepted == "" {
		m.at.Cause = heldByRule
		return "Not merged: hq made a secret in your Bitwarden for this work, so it merges only with you: " +
			strings.Join(m.task.Secrets, ", ")
	}
	// Only tests are evidence, the worker's report is a claim. Each project's tests are its own checks on GitHub.
	workflows, _ := m.git(ctx, m.task.Dir, "ls-tree", "--name-only", m.before, ".github/workflows/")
	if m.hosted == "" || workflows == "" {
		m.at.Cause = heldByRule
		return "Not merged: no GitHub Actions workflow checks this work, and nothing merges untested without you."
	}
	return ""
}

// files is why a file the work changes may not merge without the user. A model's word alone never merges a link, a
// program, a hidden file such as a CI workflow, the user's principles, or the goals at the repository's root.
func (m *merge) files(ctx context.Context) string {
	raw, err := m.git(ctx, m.task.Dir, "diff", "--raw", "--no-renames", "-z", m.head, m.tip)
	if err != nil {
		m.at.Cause = toolFailed
		return "Not merged: " + err.Error()
	}
	if raw == "" {
		m.at.Cause = heldByRule
		return "Not merged: the worker committed nothing."
	}
	// The folder the store's principles are linked to holds the user's words whatever it is named, so it is found on disk.
	top, err := m.git(ctx, m.task.Dir, "rev-parse", "--show-toplevel")
	shared, lost := os.Stat(m.site.principles)
	err = errors.Join(err, lost)
	if err != nil {
		m.at.Cause = toolFailed
		return "Not merged: the folder your principles are kept in cannot be found, " +
			"so nothing shows this change leaves them alone: " + err.Error()
	}
	// Each change is two fields: the old and new file modes with the kind of change, then the path as it is on disk.
	changed := strings.Split(strings.TrimSuffix(raw, "\x00"), "\x00")
	for at := 0; at < len(changed); at += 2 {
		// A file the worker's resolution of a conflict left alone is as the user accepted it, with only what the
		// repository's branch brought. A link or a program is held for what it is, so it is asked of them again.
		accepted := m.at.Accepted != "" && !slices.Contains(m.touched, changed[min(at+1, len(changed)-1)])
		// Each folder above the file is asked of the disk, which knows two spellings of one folder where a comparison of
		// names does not.
		for dir := filepath.Dir(filepath.Join(top, changed[min(at+1, len(changed)-1)])); ; dir = filepath.Dir(dir) {
			above, err := os.Stat(dir)
			if err == nil && os.SameFile(above, shared) && !accepted || err != nil && !errors.Is(err, os.ErrNotExist) {
				m.at.Cause = heldByRule
				return "Not merged: " + changed[min(at+1, len(changed)-1)] +
					" is in the folder your principles are kept in, and they change only with you."
			}
			// The walk goes to the root: the repository may itself sit inside that folder.
			if dir == filepath.Dir(dir) {
				break
			}
		}
		modes, path := strings.Fields(changed[at]), changed[min(at+1, len(changed)-1)]
		// Mode 100644 is an ordinary file and 000000 none: a link, a program or a nested repository is something else.
		ordinary := at+1 < len(changed) && len(modes) == 5 && (modes[0] == ":100644" || modes[0] == ":000000") &&
			(modes[1] == "100644" || modes[1] == "000000")
		if !ordinary || !accepted && (strings.EqualFold(path, goalsFile) || slices.ContainsFunc(
			strings.Split(strings.ToLower(path), "/"), func(part string) bool {
				return strings.HasPrefix(part, ".") || part == strings.ToLower(commandmentsFile)
			},
		)) {
			m.at.Cause = heldByRule
			return "Not merged: " + path +
				" is a link, a program, a hidden file, your principles or your goals, and those merge only with you."
		}
	}
	return ""
}

// judge has the judge read the diff that would land, unless it passed that very diff in an earlier pass, and reads its
// verdict: the work may merge, goes back to its worker, or is the user's to weigh.
func (m *merge) judge(ctx context.Context) string {
	// As text and with no outside driver: the judge must be shown the bytes that land, whatever git is set to display.
	// Work the user accepted is judged by its worker's resolution alone. One that changed nothing has nothing to judge.
	diff, err := m.resolved, error(nil)
	if m.at.Accepted == "" {
		diff, err = m.git(ctx, m.task.Dir, "diff", "--text", "--no-ext-diff", "--no-textconv", m.head, m.tip)
	}
	if err != nil {
		m.at.Cause = toolFailed
		return "Not merged: " + err.Error()
	}
	if m.at.Accepted != "" && diff == "" {
		return ""
	}
	if len(diff) > diffLimit {
		m.at.Cause = heldByRule
		return "Not merged: the diff is too large to judge."
	}
	// A later pass whose diff is byte for byte the one the judge passed keeps that verdict: a second one could only flip
	// by chance.
	if digest(diff) == m.judged {
		return ""
	}
	// The diff is another agent's text. A marker it cannot guess keeps it from passing for the end of the diff.
	fence := rand.Text()
	// Every answer must be true to merge, so a verdict with a part missing sends the work to the user.
	var verdict struct {
		Meets    *bool  `json:"meets"`
		Exact    *bool  `json:"nothing_extra"`
		Safe     *bool  `json:"low_risk"`
		Certain  *bool  `json:"certain"`
		Why      string `json:"why"`
		Criteria []struct {
			Met bool `json:"met"`
		} `json:"criteria"`
	}
	prompt, criteria := m.brief, m.task.Criteria
	if m.at.Accepted != "" {
		prompt, criteria = prompt+resolvedAsk, nil
	}
	if len(criteria) > 0 {
		prompt += "\nThe checklist the orchestrator wrote from it, which the worker was given:\n- " +
			strings.Join(criteria, "\n- ") + "\n"
	}
	m.site.mu.Lock()
	document, exchanges, err := m.site.said()
	m.site.mu.Unlock()
	// Work its judge could not hold to the user's principles is the user's to weigh.
	if err != nil {
		m.at.Cause = toolFailed
		return "Not merged: hq could not read your principles, so the judge could not hold the work to them: " + err.Error()
	}
	if stated := principles(document, exchanges); stated != "" {
		prompt += "\nPrinciples the user has stated:\n" + stated
	}
	prompt += m.recall(ctx, diff, fence)
	// The judge reads what was asked and the diff, never the worker's report, so the worker cannot argue its case.
	_, err = m.consult(
		ctx, prompt+"\nThe diff, between two lines that read "+fence+":\n"+fence+"\n"+diff+"\n"+fence+"\n",
		judgeSchema, judgeRules, &verdict,
	)
	if err != nil {
		m.own = "the judge did not answer: " + err.Error()
		m.at.Cause = toolFailed
		return "Not merged: the judge did not answer: " + err.Error()
	}
	// A verdict with a part missing is no verdict, and the user weighs the work.
	if verdict.Meets == nil || verdict.Exact == nil || verdict.Safe == nil || verdict.Certain == nil {
		m.at.Cause = judgedNo
		return "Not merged. The judge gave no full verdict: " + verdict.Why
	}
	// A judge that cannot tell from the diff gives the worker no reason it could put right, so the user weighs the work.
	if !*verdict.Certain {
		m.at.Cause = judgedNo
		return "Not merged. The judge could not tell from the diff: " + verdict.Why
	}
	// Each item is matched to its verdict by place, and named in hq's own copy of its words. One with no verdict is not
	// met.
	unmet := ""
	for at, item := range criteria {
		if at >= len(verdict.Criteria) || !verdict.Criteria[at].Met {
			unmet += "\n- " + item
		}
	}
	if !*verdict.Meets || !*verdict.Exact || !*verdict.Safe || unmet != "" {
		// Work that is wrong, does more than was asked or misses an item goes back to its worker, risky or not. Only
		// right work that is risky is the user's to weigh.
		m.back = !*verdict.Meets || !*verdict.Exact || unmet != ""
		m.at.Cause = judgedNo
		found := "Not merged. The judge: " + verdict.Why
		if unmet != "" {
			found += "\nNot met:" + unmet
		}
		if !m.back {
			return found
		}
		// A second turn-down of the same diff, or for the same reason, is one the worker has not put right, so the user
		// weighs it.
		rejected, reason := digest(diff), cmp.Or(unmet, flat(verdict.Why))
		if rejected == m.at.Rejected || reason != "" && reason == m.at.Reason {
			m.back = false
			found += "\n\nThe judge turned this work down before, with the same diff or for the same reason, " +
				"so hq has not sent it back again."
		}
		m.at.Rejected, m.at.Reason, m.at.Since = rejected, reason, m.before
		return found
	}
	m.reason, m.judged = "The judge: "+verdict.Why, digest(diff)
	return ""
}

// recall is what the judge is shown of the last time it turned this work down: its reason then, and what the worker
// changed since. It is nothing when there was none, or when that change cannot be read, is empty or does not fit.
func (m *merge) recall(ctx context.Context, diff, fence string) string {
	if m.at.Reason == "" || m.at.Since == "" {
		return ""
	}
	since, err := m.git(ctx, m.task.Dir, "diff", "--text", "--no-ext-diff", "--no-textconv", m.at.Since, m.before)
	if err != nil || since == "" || len(diff)+len(since) > diffLimit {
		return ""
	}
	// Its own earlier reason is model text shaped by a diff, so it is fenced like the diff. The whole diff still follows.
	return "\nYou turned this work down before. Your reason then, between two lines that read " + fence + ":\n" +
		fence + "\n" + m.at.Reason + "\n" + fence + "\n" +
		"\nWhat the worker changed since, between two lines that read " + fence + ":\n" + fence + "\n" + since + "\n" +
		fence + "\n"
}

// script runs the repository's CI script on the worker's commit, in the worker's clone and on its machine, where the
// worker's own code runs already. It returns why the work does not pass. A commit without the script has none to run.
func (m *merge) script(ctx context.Context) string {
	m.ran = ""
	_, absent := m.git(ctx, m.task.Dir, "cat-file", "-e", m.before+":"+ciScript)
	if absent != nil {
		return ""
	}
	// All it prints is kept in the worker's scratch directory, where the worker can search it. Only its end comes back.
	printed, err := m.limited(
		ctx, checksTimeout, cmp.Or(m.task.Machine, m.site.pool), m.tree, "", "sh", "-c",
		`mkdir -p "$2" || exit; "$1" > "$2/ci.log" 2>&1; ended=$?; tail -c "$3" "$2/ci.log"; exit "$ended"`,
		"sh", filepath.Join(m.tree, ciScript), filepath.Join(m.tree, scratch), strconv.Itoa(outputLimit),
	)
	switch {
	case err == nil:
		m.ran = "hq ran " + ciScript + " on the worker's commit: passed."
		m.at.Checks = m.ran
		return ""
	case ctx.Err() != nil:
		return m.halted(ctx.Err())
	}
	m.ran = "hq ran " + ciScript + " on the worker's commit: failed."
	m.at.Checks = m.ran
	m.at.Cause, m.back, m.red = checksFailed, true, true
	return "Not merged: " + ciScript + " failed on the worker's commit, as it would in CI. All it printed is in " +
		scratch + "/ci.log in the worker's worktree, and it ended:\n" + strings.ToValidUTF8(printed, "") + "\n" + err.Error()
}

// checks pushes the commit to the pull request, waits for the checks on GitHub that count and lists them for the card.
// It returns why the work does not merge: a push or check that failed, checks that could not run, or a moved branch.
func (m *merge) checks(ctx context.Context, pushed string) string {
	var err error
	_, m.link, err = m.publish(ctx, pushed, m.accepted)
	if err != nil {
		m.at.Cause = pushFailed
		m.at.Checks = m.ran
		return "Not merged: " + err.Error()
	}
	required, err := m.required(ctx)
	if err != nil {
		return m.halted(err)
	}
	// ended is how each check that ran ended, by its name.
	ended := map[string]string{}
	runs, note := m.started(ctx, pushed, required)
	// Checks that could not run are run again, rechecks times, before hq gives up on them.
	for again := 0; note == ""; again++ {
		clear(ended)
		var pending []string
		for _, run := range strings.Fields(runs) {
			still := false
			if note == "" {
				note, still = m.watched(ctx, run, required, ended)
			}
			if still {
				pending = append(pending, run)
			}
		}
		missing := slices.DeleteFunc(slices.Clone(required), func(name string) bool { return ended[name] != "" })
		if note != "" || len(pending) == 0 && len(missing) == 0 {
			break
		}
		times := " each of the " + strconv.Itoa(rechecks+1) + " times hq ran them."
		what := "the checks on the pull request were still going after " + checksTimeout.String() + "," + times
		if len(pending) == 0 {
			what = "the repository's branch requires " + strings.Join(missing, ", ") +
				", and no check by that name ran on the pull request," + times + " hq reads only the checks of GitHub Actions."
		}
		if again == rechecks {
			note = m.stalled(ctx, what)
			break
		}
		note = m.rerun(ctx, runs, pending)
	}
	m.list(required, ended)
	switch {
	case note != "":
		return note
	// A run that was skipped or neutral tested nothing, and nothing merges untested without the user.
	case m.at.By == orchestrator && !slices.Contains(slices.Collect(maps.Values(ended)), "success"):
		m.at.Cause = heldByRule
		return "Not merged: no check on the pull request passed, and nothing merges untested without you."
	}
	// The merge lands on origin's branch as it is then. One that moved since the work was merged with it has not been
	// checked with the work.
	listed, err := m.git(ctx, m.task.Dir, "ls-remote", origin, m.branch)
	if err == nil && !strings.HasPrefix(listed, m.head+"\t") {
		return m.overtaken()
	}
	return m.mergeable(ctx)
}

// rerun runs the checks again: the runs still going, each cancelled first since GitHub runs again only a run that has
// ended, or else every run. It returns why the checks could not be run again.
func (m *merge) rerun(ctx context.Context, runs string, pending []string) string {
	again := pending
	if len(pending) == 0 {
		again = strings.Fields(runs)
	}
	for _, run := range again {
		var err error
		if len(pending) > 0 {
			_, err = m.gh(ctx, gitTimeout, "", "run", "cancel", run)
			if err == nil {
				_, err = m.reach(ctx, checksTimeout, "run", "watch", run)
			}
		}
		if err == nil {
			_, err = m.gh(ctx, gitTimeout, "", "run", "rerun", run)
		}
		switch {
		case ctx.Err() != nil:
			return m.halted(ctx.Err())
		case err != nil:
			return m.stalled(ctx, "hq could not run run "+run+" on the pull request again: "+err.Error())
		}
	}
	return ""
}

// required is the names of the checks the repository's branch requires on GitHub, by its protection and its rulesets.
func (m *merge) required(ctx context.Context) ([]string, error) {
	branch := strings.TrimPrefix(m.branch, "refs/heads/")
	protected, err := m.reach(
		ctx, gitTimeout, "api", "repos/"+m.hosted+"/branches/"+branch,
		"--jq", ".protection.required_status_checks.contexts[]?",
	)
	if err != nil {
		return nil, err
	}
	ruled, err := m.reach(
		ctx, gitTimeout, "api", "repos/"+m.hosted+"/rules/branches/"+branch,
		"--jq", `.[] | select(.type == "required_status_checks") | .parameters.required_status_checks[].context`,
	)
	names := slices.DeleteFunc(strings.Split(protected+"\n"+ruled, "\n"), func(name string) bool { return name == "" })
	slices.Sort(names)
	return slices.Compact(names), err
}

// started is the Actions runs on the pushed commit, once GitHub has started them, with none for a repository without
// workflows or required checks. When none start, hq closes and reopens the pull request, up to rechecks times.
func (m *merge) started(ctx context.Context, pushed string, required []string) (string, string) {
	list := []string{"run", "list", "--commit", pushed, "--json", "databaseId", "--jq", ".[].databaseId"}
	runs, err := m.reach(ctx, gitTimeout, list...)
	workflows, unread := m.git(ctx, m.task.Dir, "ls-tree", "--name-only", pushed, ".github/workflows/")
	if err == nil && workflows == "" && unread == nil && len(required) == 0 {
		return runs, ""
	}
	for since, reopened := time.Now(), 0; err == nil && runs == ""; {
		if time.Since(since) > startWait*time.Duration(reopened+1) {
			if reopened == rechecks {
				return "", m.stalled(ctx, "no check started on the pull request, even after hq closed and reopened it "+
					strconv.Itoa(rechecks)+" times to start them.")
			}
			// GitHub runs a pull request's workflows again when it is reopened.
			_, err = m.reach(ctx, gitTimeout, "pr", "close", m.label)
			if err == nil {
				_, err = m.reach(ctx, gitTimeout, "pr", "reopen", m.label)
			}
			reopened++
		}
		select {
		case <-ctx.Done():
			err = ctx.Err()
		case <-time.After(startPoll):
		}
		if err == nil {
			runs, err = m.reach(ctx, gitTimeout, list...)
		}
	}
	if err != nil {
		return "", m.halted(err)
	}
	return runs, ""
}

// watched waits for one run to end, and notes how each of its jobs ended. It returns why the work may not merge on it,
// a check that counts failed, and whether the run is still going after checksTimeout.
func (m *merge) watched(ctx context.Context, run string, required []string, ended map[string]string) (string, bool) {
	// A watch that runs out its limit leaves the run going, which its status then says.
	_, _ = m.reach(ctx, checksTimeout, "run", "watch", run)
	viewed := ""
	if ctx.Err() == nil {
		viewed, _ = m.reach(
			ctx, gitTimeout, "run", "view", run, "--json", "status,conclusion,jobs",
			"--jq", `.status, .conclusion, (.jobs[] | .name + "\t" + .conclusion)`,
		)
	}
	if ctx.Err() != nil {
		return m.halted(ctx.Err()), false
	}
	status, viewed, _ := strings.Cut(viewed, "\n")
	conclusion, jobs, _ := strings.Cut(viewed, "\n")
	// Skipped and neutral are no failure, as GitHub reads them for a required check.
	passing := []string{"success", "skipped", "neutral"}
	failed := len(required) == 0 && !slices.Contains(passing, conclusion)
	for line := range strings.Lines(jobs) {
		name, state, _ := strings.Cut(strings.TrimSpace(line), "\t")
		ended[name] = cmp.Or(state, "pending")
		failed = failed || slices.Contains(required, name) && !slices.Contains(passing, state)
	}
	if status != "completed" {
		return "", true
	}
	// A run that failed is the worker's to put right, with the log of the steps that failed.
	if failed {
		return m.blame(ctx, run, conclusion), false
	}
	return "", false
}

// list is what the card says of the checks: hq's run of the CI script, then each check on GitHub that counts and how it
// ended. One hq has no end for, as when another failed first, has no result.
func (m *merge) list(required []string, ended map[string]string) {
	names := required
	if len(required) == 0 {
		names = slices.Sorted(maps.Keys(ended))
	}
	lines := make([]string, 0, len(names)+2)
	lines = append(lines, m.ran, "Checks on GitHub that the repository's branch requires:")
	if len(required) == 0 {
		lines[1] = "Checks on GitHub. The repository's branch requires none, so each that ran counts:"
	}
	for _, name := range names {
		lines = append(lines, "- "+name+": "+cmp.Or(ended[name], "no result"))
	}
	if len(names) == 0 {
		lines[1] = "The pull request has no checks on GitHub."
	}
	m.at.Checks = strings.TrimSpace(strings.Join(lines, "\n"))
}

// mergeable is why GitHub would not merge the pull request into its branch: a conflict, or a branch out of date. The
// pull request holds hq's merge already, so the branch is merged into the worker's worktree and the work goes back.
func (m *merge) mergeable(ctx context.Context) string {
	// GitHub works out whether a pull request merges a moment after a push, and says UNKNOWN until then.
	state := "UNKNOWN"
	for asked := 0; strings.HasPrefix(state, "UNKNOWN") && asked < unknownLimit; asked++ {
		if asked > 0 {
			select {
			case <-ctx.Done():
				return m.halted(ctx.Err())
			case <-time.After(startPoll):
			}
		}
		var err error
		state, err = m.reach(
			ctx, gitTimeout, "pr", "view", m.label, "--json", "mergeable,mergeStateStatus",
			"--jq", `.mergeable + " " + .mergeStateStatus`,
		)
		if err != nil {
			return m.halted(err)
		}
	}
	found := ""
	switch {
	case strings.HasPrefix(state, "CONFLICTING") || strings.HasSuffix(state, " DIRTY"):
		found = "Not merged: GitHub says the pull request conflicts with the repository's branch."
	case strings.HasSuffix(state, " BEHIND"):
		found = "Not merged: GitHub says the pull request is out of date with the repository's branch."
	default:
		return ""
	}
	m.at.Cause = conflicted
	err := m.replay(ctx, m.head)
	if err != nil {
		m.at.Cause = toolFailed
		return found + " hq could not merge that branch into the worktree: " + err.Error()
	}
	m.back, m.red = true, true
	return found + " hq has merged that branch into your work. Resolve each conflict and commit the merge."
}

// stalled is why checks that hq ran again still could not run. It is never the user's to hear of: work whose own
// change touched .github goes back to its worker, and other work waits on a task to fix CI or hq.
func (m *merge) stalled(ctx context.Context, what string) string {
	m.at.Cause = stalled
	touched, err := m.git(ctx, m.task.Dir, "diff", "--name-only", m.head+"..."+m.before, "--", ".github/")
	m.back = err == nil && touched != ""
	m.red = m.back
	return "Not merged: " + what + " See the pull request at " + m.link + "."
}

// halted is what the card says when hq stopped waiting for the checks, which happens as hq stops or the task ends.
func (m *merge) halted(err error) string {
	m.at.Cause = toolFailed
	return "Not merged: hq stopped waiting for the checks on the pull request: " + err.Error()
}

// reach runs gh until GitHub answers, or ctx ends. What hq cannot read is shown on the task and asked for again, never
// put on a card. A watch that runs out its limit, checksTimeout, is a run still pending, and is returned.
func (m *merge) reach(ctx context.Context, limit time.Duration, args ...string) (string, error) {
	for wait, failed := startPoll, false; ; wait = min(2*wait, outage) {
		printed, err := m.gh(ctx, limit, "", args...)
		pending := limit == checksTimeout && errors.Is(err, context.DeadlineExceeded)
		if err == nil || ctx.Err() != nil || pending {
			if failed {
				m.site.amend(m.task.ID, func(stored *entry) { stored.Unread = "" })
			}
			return printed, err
		}
		failed = true
		m.site.amend(m.task.ID, func(stored *entry) {
			stored.Unread = "hq cannot read the checks on GitHub, and keeps trying: " + err.Error()
		})
		select {
		case <-ctx.Done():
			return printed, ctx.Err()
		case <-time.After(wait):
		}
	}
}

// blame says whose a failed run is. It is the worker's to put right, with the end of the log of the steps that failed,
// unless the same workflow fails on the repository's branch too, which leaves the work to the user.
func (m *merge) blame(ctx context.Context, run, conclusion string) string {
	failed, lost := m.gh(ctx, gitTimeout, "", "run", "view", run, "--log-failed")
	// A line is job, step and time, then the text. Past the first error come only cleanup steps, which would fill the
	// limit. The job and step of the last line read are the check that failed.
	var log strings.Builder
	where := ""
	for line := range strings.Lines(failed) {
		columns := strings.SplitN(line, "\t", 3)
		_, text, _ := strings.Cut(columns[len(columns)-1], " ")
		log.WriteString(text)
		if len(columns) == 3 {
			where = ", in job " + strconv.Quote(columns[0]) + ", step " + strconv.Quote(columns[1])
		}
		if strings.HasPrefix(text, "##[error]") {
			break
		}
	}
	// Without its log, the worker is still told that hq could not read it, and why.
	if lost != nil {
		log.WriteString("hq could not read the failed steps' log: " + lost.Error() + "\n")
	}
	m.at.Cause = checksFailed
	found := "Not merged: the checks on the pull request did not pass: run " + run + " ended " + conclusion + where + ".\n"
	tail := strings.ToValidUTF8(log.String()[max(0, log.Len()-outputLimit):], "")
	// The same workflow failing on the commit of the repository's branch that went into the work is no fault of the
	// worker's. A run there that was cancelled or waits on someone says nothing either way.
	workflow, unread := m.gh(
		ctx, gitTimeout, "", "run", "view", run, "--json", "workflowDatabaseId", "--jq", ".workflowDatabaseId",
	)
	if unread == nil && workflow != "" {
		base, err := m.gh(
			ctx, gitTimeout, "", "run", "list", "--commit", m.head, "--workflow", workflow, "--limit", "1",
			"--json", "conclusion", "--jq", ".[].conclusion",
		)
		if err == nil && slices.Contains([]string{"failure", "timed_out", "startup_failure"}, base) {
			return found + "The same check fails on the repository's branch too, " +
				"so hq has not sent this back to the worker.\n" + tail
		}
	}
	m.back, m.red = true, true
	return found + tail
}

// forward lands the checked commit off GitHub. Origin takes it, and only as a step on from the one the checks were made
// against; then the checkout is fast-forwarded to it. A refusal where the branch moved makes for another pass.
func (m *merge) forward(ctx context.Context) string {
	// This is the user's own checkout: only a fast-forward, never cut off by a cancel, and no file of theirs replaced.
	refused, printed, err := "origin refused the push", "", error(nil)
	if m.pushing {
		_, err = m.git(context.WithoutCancel(ctx), m.task.Dir, "push", "--no-follow-tags", m.target, m.tip+":"+m.branch)
	}
	if err == nil {
		refused = "the repository refused the merge"
		printed, err = m.git(context.WithoutCancel(ctx), m.task.Dir, "merge", "--ff-only", "--no-overwrite-ignore", m.tip)
	}
	if err == nil {
		return ""
	}
	// A refused push or fast-forward runs again once its branch moved; after the push went through, a second pass would
	// land the work twice. A branch that cannot be read is no sign that it moved, so the refusal stands.
	now, unread := m.git(ctx, m.task.Dir, "rev-parse", "HEAD")
	if m.pushing {
		var listed string
		listed, unread = m.git(ctx, m.task.Dir, "ls-remote", m.target, m.branch)
		now, _, _ = strings.Cut(listed, "\t")
	}
	if unread == nil && now != m.head && (!m.pushing || refused == "origin refused the push") {
		return m.overtaken()
	}
	m.at.Cause = mergeRefused
	return "Not merged: " + refused + ".\n" + err.Error() + "\n" + printed
}

// overtaken marks the pass as one the repository's branch moved under, to be made again, and returns what the card
// says once that has happened on every pass.
func (m *merge) overtaken() string {
	m.moved, m.at.Cause = true, movedOn
	return "Not merged: the repository's branch moved each of the " + strconv.Itoa(unattended) +
		" times hq checked this work, as other work merged there."
}

// clashed tells a worker which files a merge left open in its worktree, and how it ends that merge.
func clashed(files string) string {
	return "hq has left the merge open in the worktree, with conflicts in:\n" + files +
		"\nThe worker resolves each one so that both changes hold, then adds the files and commits, which ends the merge."
}
