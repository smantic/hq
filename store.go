package hq

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const fence = "---\n"

// entry is an ask as it is stored once answered: YAML frontmatter, then what was asked.
type entry struct {
	ID       string    `yaml:"id"`
	Kind     string    `yaml:"kind"`
	Session  string    `yaml:"session"`
	Dir      string    `yaml:"dir"`
	Created  time.Time `yaml:"created"`
	Answered time.Time `yaml:"answered"`
	By       string    `yaml:"by"`
	Answer   string    `yaml:"answer"`
	Subject  string    `yaml:"-"`
}

// Where names the session by the last element of its working directory.
func (e entry) Where() string { return filepath.Base(e.Dir) }

// Waiting is how long the ask has been open.
func (e entry) Waiting() string { return time.Since(e.Created).Truncate(time.Second).String() }

// replace swaps a whole new file into place: a reader never sees half of it, and a failed write leaves the old one.
func replace(path string, data []byte) error {
	if err := os.WriteFile(path+".tmp", data, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// write stores an answered ask.
func write(dir string, e entry) error {
	head, err := yaml.Marshal(e)
	if err != nil {
		return fmt.Errorf("encode ask %s: %w", e.ID, err)
	}
	if err := replace(filepath.Join(dir, e.ID+".md"), []byte(fence+string(head)+fence+"\n"+e.Subject+"\n")); err != nil {
		return fmt.Errorf("store ask %s: %w", e.ID, err)
	}
	return nil
}

// load reads one stored ask. The id arrives from a form, so it must be a bare file name.
func load(dir, id string) (entry, error) {
	if id != filepath.Base(id) || strings.HasPrefix(id, ".") {
		return entry{}, fmt.Errorf("bad ask id %q", id)
	}
	data, err := os.ReadFile(filepath.Join(dir, id+".md"))
	if err != nil {
		return entry{}, fmt.Errorf("read ask %s: %w", id, err)
	}
	// The closing fence is matched at the start of a line: an indented "---" inside a YAML block is text.
	head, body, found := strings.Cut(strings.TrimPrefix(string(data), fence), "\n"+fence)
	if !found {
		return entry{}, fmt.Errorf("ask %s has no frontmatter", id)
	}
	var e entry
	if err := yaml.Unmarshal([]byte(head), &e); err != nil {
		return entry{}, fmt.Errorf("decode ask %s: %w", id, err)
	}
	e.Subject = strings.TrimSpace(body)
	return e, nil
}

// answered lists every stored ask, newest answer first.
func answered(dir string) ([]entry, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("list asks: %w", err)
	}
	var entries []entry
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
	slices.SortFunc(entries, func(a, b entry) int { return b.Answered.Compare(a.Answered) })
	return entries, nil
}
