package hq

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	// Repo is the repository's name on GitHub, owner/name, when its origin is there.
	Repo string `yaml:"repo,omitempty"`
	// Machine names the machine a task's repository is on, when it is not hq's own.
	Machine string `yaml:"machine,omitempty"`
	// Unblocks names the task whose work hq's own tools stopped, for a task the orchestrator made to put that right.
	Unblocks string `yaml:"unblocks,omitempty"`
	// Pending marks a task an agent added with the token, until the user approves it. No worker starts it before then.
	Pending bool `yaml:"pending,omitempty"`
	// Model is the one the orchestrator chose for a task's worker. Empty means the default.
	Model string `yaml:"model,omitempty"`
	// Start is when a task may next have a worker:
	// the time the orchestrator was told, or when a usage limit it met resets.
	Start    time.Time `yaml:"start,omitempty"`
	Created  time.Time `yaml:"created"`
	Answered time.Time `yaml:"answered"`
	By       string    `yaml:"by"`
	Answer   string    `yaml:"answer"`
	// Spent is what a task's worker has cost so far, in dollars as Claude Code estimates them.
	Spent float64 `yaml:"spent,omitempty"`
	// Used is how many points of the weekly limit moved while the task's worker ran, in the week that ends at Week.
	Used float64   `yaml:"used,omitempty"`
	Week time.Time `yaml:"week,omitempty"`
	// What a task took: its worker's turns, the times hq sent its work back, and how long its cards waited on the user.
	Turns  int           `yaml:"turns,omitempty"`
	Sent   int           `yaml:"sent,omitempty"`
	Waited time.Duration `yaml:"waited,omitempty"`
	// Rules is the version of the rules hq gave its agents when the task was added, so a change to them can be measured.
	Rules string `yaml:"rules,omitempty"`
	// Criteria is the checklist the orchestrator wrote from the user's words,
	// which the worker is given and the judge holds it to.
	Criteria []string `yaml:"criteria,omitempty"`
	// Stops is what a task the review of hq's work made should stop recurring once it is done.
	// It is kept out of the task's text.
	Stops string `yaml:"stops,omitempty"`
	// Fixes names the earlier task whose merged work this task puts right, as the orchestrator read it from the task.
	Fixes string `yaml:"fixes,omitempty"`
	// Cause is why hq sent work back or left it to the user, in one word that the Log page filters by.
	Cause   string `yaml:"cause,omitempty"`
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

// Proposed reports whether hq's review of its own work made the task.
// Its session is then that review's log entry, not a message of the user's.
func (e entry) Proposed() bool { return strings.HasPrefix(e.Session, evaluation+"-") }

// Waiting is how long the ask has been open.
func (e entry) Waiting() string { return time.Since(e.Created).Truncate(time.Second).String() }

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
