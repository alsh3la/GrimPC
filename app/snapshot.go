package main

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

/* What changed: a snapshot is a list of plain facts about this PC. Two of them compared give the changes. */

type Item struct {
	Name   string `json:"name"`
	Value  string `json:"value"`            // what is compared
	Detail string `json:"detail,omitempty"` // shown, not compared
	Raw    string `json:"raw,omitempty"`    // needed to put it back
}

type facts = map[string]Item

type Snapshot struct {
	ID       string                     `json:"id"`
	At       time.Time                  `json:"at"`
	Why      string                     `json:"why"` // daily, start, asked, undo
	Sections map[string]map[string]Item `json:"sections"`
	Failed   map[string]string          `json:"failed,omitempty"` // sections that couldn't be read
}

type Change struct {
	ID      string `json:"id"`
	Section string `json:"section"`
	Key     string `json:"key"`
	Name    string `json:"name"`
	Kind    string `json:"kind"` // added, removed, changed
	Before  string `json:"before"`
	After   string `json:"after"`
	Detail  string `json:"detail,omitempty"`
	Undo    string `json:"undo,omitempty"` // what the button does; empty when it can't be put back
	Admin   bool   `json:"admin,omitempty"`
}

// The order they are shown in: what breaks things most often comes first.
var sections = []string{"drivers", "updates", "sound", "display", "power", "startup", "tasks", "services", "programs", "network", "system"}

// Coming and going says nothing in these: plugging in a USB stick adds a driver.
var onlyChanges = map[string]bool{"drivers": true, "sound": true, "display": true}

func compare(a, b *Snapshot) []Change {
	out := []Change{}
	for _, section := range sections {
		if a.Failed[section] != "" || b.Failed[section] != "" {
			continue
		}
		before, after := a.Sections[section], b.Sections[section]
		if before == nil || after == nil {
			continue
		}
		var list []Change
		for key, was := range before {
			now, there := after[key]
			switch {
			case !there && !onlyChanges[section]:
				list = append(list, Change{Kind: "removed", Key: key, Name: was.Name, Before: was.Value, Detail: was.Detail})
			case there && now.Value != was.Value:
				list = append(list, Change{Kind: "changed", Key: key, Name: now.Name, Before: was.Value, After: now.Value, Detail: now.Detail})
			}
		}
		for key, now := range after {
			if _, there := before[key]; !there && !onlyChanges[section] {
				list = append(list, Change{Kind: "added", Key: key, Name: now.Name, After: now.Value, Detail: now.Detail})
			}
		}
		sort.Slice(list, func(i, j int) bool {
			if x, y := strings.ToLower(list[i].Name), strings.ToLower(list[j].Name); x != y {
				return x < y
			}
			return list[i].Key < list[j].Key
		})
		for i := range list {
			c := &list[i]
			c.Section, c.ID = section, section+"|"+c.Key
			c.Undo, c.Admin = undoable(*c)
		}
		out = append(out, list...)
	}
	return out
}

// undoable says what putting a change back does. Only things that are a setting; never installing or removing programs.
func undoable(c Change) (string, bool) {
	wholePC := strings.HasPrefix(c.Key, "pc|")
	switch c.Section {
	case "startup":
		switch c.Kind {
		case "added":
			return "Stop it from starting with Windows", wholePC
		case "changed":
			return "Put it back", wholePC
		case "removed":
			if strings.Contains(c.Key, "|run") {
				return "Let it start with Windows again", wholePC
			}
		}
	case "tasks":
		if c.Kind == "added" {
			return "Turn the task off", true
		}
		if c.Kind == "changed" {
			return "Put it back", true
		}
	case "services":
		if c.Kind == "changed" {
			return "Put the start type back", true
		}
	case "power":
		if c.Kind == "changed" {
			return "Put it back", false
		}
	case "sound":
		if strings.HasPrefix(c.Key, "default|") {
			return "Use it again", false
		}
	}
	return "", false
}

/* Saved snapshots. */

type Snapshots struct{ dir string }

const stamp = "20060102-150405"

var snapshotID = regexp.MustCompile(`^\d{8}-\d{6}$`)

func (s Snapshots) save(x *Snapshot) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	x.ID = x.At.Format(stamp)
	path := filepath.Join(s.dir, x.ID+".json.gz")
	f, err := os.CreateTemp(s.dir, ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	z := gzip.NewWriter(f)
	err = errors.Join(json.NewEncoder(z).Encode(x), z.Close(), f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (s Snapshots) load(id string) (*Snapshot, error) {
	if !snapshotID.MatchString(id) {
		return nil, os.ErrNotExist
	}
	f, err := os.Open(filepath.Join(s.dir, id+".json.gz"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	x := &Snapshot{}
	return x, json.NewDecoder(z).Decode(x)
}

// ids lists what is saved, oldest first.
func (s Snapshots) ids() []string {
	list, _ := os.ReadDir(s.dir)
	out := []string{}
	for _, f := range list {
		if id, ok := strings.CutSuffix(f.Name(), ".json.gz"); ok && snapshotID.MatchString(id) {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func when(id string) time.Time {
	t, _ := time.ParseInLocation(stamp, id, time.Local)
	return t
}

// tidy keeps everything of the last two weeks, then one a day up to three months, then one a month.
func (s Snapshots) tidy(now time.Time) {
	for _, id := range drop(s.ids(), now) {
		os.Remove(filepath.Join(s.dir, id+".json.gz"))
	}
}

func drop(ids []string, now time.Time) (out []string) {
	seen := map[string]bool{}
	for i := len(ids) - 1; i >= 0; i-- { // the last one of each stretch stays
		age, group := now.Sub(when(ids[i])), ids[i]
		if age > 90*24*time.Hour {
			group = ids[i][:6]
		} else if age > 14*24*time.Hour {
			group = ids[i][:8]
		}
		if seen[group] {
			out = append(out, ids[i])
		}
		seen[group] = true
	}
	return
}
