package hq

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const fence = "---\n"

// entry is what the store keeps, one file each: an answered ask, a task, or a message to the orchestrator.
// YAML frontmatter comes first, then what was asked.
type entry struct {
	ID      string `yaml:"id"`
	Kind    string `yaml:"kind"`
	Session string `yaml:"session"`
	Dir     string `yaml:"dir"`
	// Repo is the repository's name on GitHub, owner/name, when its origin is there, and Pull the number of the task's
	// pull request there, once it has one.
	Repo string `yaml:"repo,omitempty"`
	Pull int    `yaml:"pull,omitempty"`
	// Machine names the machine a task's repository is on, when it is not hq's own.
	Machine string `yaml:"machine,omitempty"`
	// Unblocks names the task whose work hq's own tools stopped, for a task the orchestrator made to put that right.
	Unblocks string `yaml:"unblocks,omitempty"`
	// Pending marks a task an agent added with the token, until the user approves it. No worker starts it before then.
	Pending bool `yaml:"pending,omitempty"`
	// Moved names the task this one was moved from, in another directory, on the user's answer on its worker's card.
	Moved string `yaml:"moved,omitempty"`
	// Model is the one the orchestrator chose for a task's worker. Empty means the default.
	Model string `yaml:"model,omitempty"`
	// Start is when a task may next have a worker:
	// the time the orchestrator was told, or when a usage limit it met resets.
	Start    time.Time `yaml:"start,omitempty"`
	Created  time.Time `yaml:"created"`
	Answered time.Time `yaml:"answered"`
	By       string    `yaml:"by"`
	Answer   string    `yaml:"answer"`
	// Spent is what the task's worker session has cost so far, in dollars as Claude Code estimates them, and Lost what
	// its sessions that were lost had cost.
	Spent float64 `yaml:"spent,omitempty"`
	Lost  float64 `yaml:"lost,omitempty"`
	// Budget is the points of the weekly limit the task may use, zero for none, and Total the points it has used: its
	// worker's runs and the orchestrator's turns for it, over its whole life.
	Budget float64 `yaml:"budget,omitempty"`
	Total  float64 `yaml:"total,omitempty"`
	// Used is how many points of the weekly limit moved while the task's worker ran, in the week that ends at Week.
	Used float64   `yaml:"used,omitempty"`
	Week time.Time `yaml:"week,omitempty"`
	// What a task took: its worker's turns, the times hq sent its work back, and how long its cards waited on the user.
	Turns  int           `yaml:"turns,omitempty"`
	Sent   int           `yaml:"sent,omitempty"`
	Waited time.Duration `yaml:"waited,omitempty"`
	// Pushed is the digest of the last card of a task's, or of a proposal or a card to close a task, that the user's
	// devices were sent a push for.
	Pushed string `yaml:"pushed,omitempty"`
	// Raised is when the task's card that Pushed names was first put up, which the card keeps when a restart shows it.
	Raised time.Time `yaml:"raised,omitempty"`
	// Asking is the choice the read of a task left to the user before its worker starts, while its card waits.
	Asking *choice `yaml:"asking,omitempty"`
	// Rules is the version of the rules hq gave its agents when the task was added, so a change to them can be measured.
	Rules string `yaml:"rules,omitempty"`
	// Criteria is the checklist the orchestrator wrote from the user's words,
	// which the worker is given and the judge holds it to.
	Criteria []string `yaml:"criteria,omitempty"`
	// Stops is what a proposal of the review says should stop recurring once its task is done.
	// It is kept out of the task's text.
	Stops string `yaml:"stops,omitempty"`
	// Unverified is why the last review could not tell whether a waiting proposal's problem still happens.
	Unverified string `yaml:"unverified,omitempty"`
	// Cause is why hq sent work back or left it to the user, in one word that the Log page filters by. On a task that
	// fixes hq's process, it is why the work that task unblocks was sent back.
	Cause string `yaml:"cause,omitempty"`
	// Unread is why hq cannot read the checks on GitHub for the task's work, while it keeps trying.
	Unread string `yaml:"unread,omitempty"`
	// Secrets names the secrets hq made in the user's Bitwarden for a task's worker, whose work then merges only with
	// the user.
	Secrets []string `yaml:"secrets,omitempty"`
	// Verdict is what the judge would have done with a change that shows on a repository's pages, on the card the user
	// grades it on, which shows it only once they answer.
	Verdict string `yaml:"verdict,omitempty"`
	Subject string `yaml:"-"`
}

// Where names the session by its repository on GitHub, else by the last element of its working directory,
// and by its machine when that is not hq's own.
func (e entry) Where() string {
	name := cmp.Or(e.Repo, filepath.Base(e.Dir))
	if e.Machine != "" {
		return name + " on " + e.Machine
	}
	return name
}

// Waiting is how long the ask has been open, in words.
func (e entry) Waiting() string { return elapsed(time.Since(e.Created)) }

// elapsed says a span of time in words, in the largest of seconds, minutes, hours and days it holds one of.
func elapsed(span time.Duration) string {
	count, unit := span/time.Second, "second"
	switch {
	case span < time.Second:
		return "under a second"
	case span >= 24*time.Hour:
		count, unit = span/(24*time.Hour), "day"
	case span >= time.Hour:
		count, unit = span/time.Hour, "hour"
	case span >= time.Minute:
		count, unit = span/time.Minute, "minute"
	}
	if count == 1 {
		return "1 " + unit
	}
	return strconv.Itoa(int(count)) + " " + unit + "s"
}

// when writes a moment as the pages and alerts give it, in hq's time zone and on the user's 12-hour clock:
// "Dec 26 at 8:00 AM".
func when(moment time.Time) string {
	return moment.Local().Format("Jan 2 at 3:04 PM")
}

// unapproved is whether an agent added the task and the user has not approved it. The orchestrator reads none of it.
func (e entry) unapproved() bool { return e.Pending && e.Moved == "" }

// withheld names each task the orchestrator reads nothing of, an agent's the user has not approved, by its id.
func withheld(tasks []entry) map[string]bool {
	hidden := map[string]bool{}
	for _, task := range tasks {
		hidden[task.ID] = task.unapproved()
	}
	return hidden
}

// told is the tasks and the log as the orchestrator reads them: without each task an agent added that the user has not
// approved, or its entries in the log.
func told(tasks, logged []entry) ([]entry, []entry) {
	hidden := withheld(tasks)
	return slices.DeleteFunc(slices.Clone(tasks), entry.unapproved),
		slices.DeleteFunc(slices.Clone(logged), func(e entry) bool { return hidden[e.Session] })
}

// Lead is the first line of what was asked, without the words that mark a summary hq wrote.
func (e entry) Lead() string {
	lead, _, _ := strings.Cut(strings.TrimPrefix(e.Subject, inShort), "\n")
	return lead
}

// Rest is what was asked after its first line.
func (e entry) Rest() string {
	_, rest, _ := strings.Cut(e.Subject, "\n")
	return strings.TrimLeft(rest, "\n")
}

// Folded is whether a card shows its rest under Details: a worker's own text on a decision or review, or what failed.
func (e entry) Folded() bool {
	return e.Kind == decision || e.Kind == review || strings.HasPrefix(e.Rest(), wentWrong)
}

// replace swaps a whole new file into place: a reader never sees half of it, and a failed write leaves the old one.
func replace(path string, data []byte) error {
	err := os.WriteFile(path+".tmp", data, 0o600)
	if err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// write stores one entry.
func write(dir string, e entry) error {
	// These fields carry text from a model or a session, and YAML cannot always carry edge whitespace back.
	e.Answer, e.Dir = strings.TrimSpace(e.Answer), strings.TrimSpace(e.Dir)
	head, err := yaml.Marshal(e)
	if err == nil {
		// An entry that cannot be read back would break every page that lists its directory.
		err = yaml.Unmarshal(head, new(entry))
	}
	if err != nil {
		return fmt.Errorf("encode entry %s: %w", e.ID, err)
	}
	err = replace(filepath.Join(dir, e.ID+".md"), []byte(fence+string(head)+fence+"\n"+e.Subject+"\n"))
	if err != nil {
		return fmt.Errorf("store entry %s: %w", e.ID, err)
	}
	return nil
}

// load reads one entry. The id arrives from a form, so it must be a bare file name.
func load(dir, id string) (entry, error) {
	if id != filepath.Base(id) || strings.HasPrefix(id, ".") {
		return entry{}, fmt.Errorf("bad id %q", id)
	}
	data, err := os.ReadFile(filepath.Join(dir, id+".md"))
	if err != nil {
		return entry{}, fmt.Errorf("read entry %s: %w", id, err)
	}
	// The closing fence is matched at the start of a line: an indented "---" inside a YAML block is text.
	head, body, found := strings.Cut(strings.TrimPrefix(string(data), fence), "\n"+fence)
	if !found {
		return entry{}, fmt.Errorf("entry %s has no frontmatter", id)
	}
	var e entry
	err = yaml.Unmarshal([]byte(head), &e)
	if err != nil {
		return entry{}, fmt.Errorf("decode entry %s: %w", id, err)
	}
	// The file's name is the id whatever the file says: it is what the next write or removal goes by.
	e.ID, e.Subject = id, strings.TrimSpace(body)
	return e, nil
}

// answered lists every entry in dirs, newest answer first. One with no answer yet sorts last.
func answered(dirs ...string) ([]entry, error) {
	var entries []entry
	for _, dir := range dirs {
		files, err := os.ReadDir(dir)
		if err != nil {
			return nil, fmt.Errorf("list entries: %w", err)
		}
		for _, file := range files {
			id, isAsk := strings.CutSuffix(file.Name(), ".md")
			if !isAsk {
				continue
			}
			e, err := load(dir, id)
			if err != nil {
				return nil, err
			}
			entries = append(entries, e)
		}
	}
	slices.SortFunc(entries, func(a, b entry) int { return b.Answered.Compare(a.Answered) })
	return entries, nil
}

// said reads the document of the user's principles and what was said in the chat. The caller holds the lock.
func (s *server) said() (string, []entry, error) {
	document, err := s.commandments()
	if err != nil {
		return "", nil, err
	}
	exchanges, err := answered(s.chat)
	if err != nil {
		return "", nil, err
	}
	return document, exchanges, nil
}

// commandments reads the document of the user's principles, empty when the folder has none. The caller holds the lock.
func (s *server) commandments() (string, error) {
	document, err := os.ReadFile(filepath.Join(s.principles, commandmentsFile))
	// A folder that is gone is a link that points nowhere, and that is not the same as a folder with no document.
	if errors.Is(err, fs.ErrNotExist) {
		_, err = os.Stat(s.principles)
	}
	if err != nil {
		return "", fmt.Errorf("read the principles: %w", err)
	}
	return strings.TrimSpace(string(document)), nil
}

// cleared reads when the chat was last cleared, or the zero time if it never was. The caller holds the lock.
func (s *server) cleared() (time.Time, error) {
	data, err := os.ReadFile(filepath.Join(filepath.Dir(s.chat), clearedFile))
	if errors.Is(err, os.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("read when the chat was cleared: %w", err)
	}
	at, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(data)))
	if err != nil {
		return time.Time{}, fmt.Errorf("read when the chat was cleared: %w", err)
	}
	return at, nil
}
