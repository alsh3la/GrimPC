package main

import (
	"testing"
	"time"
)

func snap(section, key, value string) *Snapshot {
	return &Snapshot{Sections: map[string]map[string]Item{section: {key: {Name: key, Value: value}}}}
}

func TestCompare(t *testing.T) {
	c := compare(snap("services", "a", "Automatic"), snap("services", "a", "Off"))
	if len(c) != 1 || c[0].Kind != "changed" || c[0].Before != "Automatic" || !c[0].Admin || c[0].Undo == "" {
		t.Fatal(c)
	}
	if c = compare(snap("programs", "a", "1"), snap("programs", "b", "1")); len(c) != 2 || c[0].Kind != "removed" || c[1].Kind != "added" || c[0].Undo != "" {
		t.Fatal(c)
	}
	// A device that was plugged in is not news.
	if c = compare(snap("drivers", "a", "1"), snap("drivers", "b", "1")); len(c) != 0 {
		t.Fatal(c)
	}
	// What couldn't be read isn't "everything was removed".
	b := snap("services", "b", "x")
	b.Failed = map[string]string{"services": "no"}
	if c = compare(snap("services", "a", "x"), b); len(c) != 0 {
		t.Fatal(c)
	}
	if c = compare(snap("startup", "pc|run|x", "x"), snap("startup", "me|run|y", "y")); c[0].Admin || !c[1].Admin {
		t.Fatal(c)
	}
}

func TestSaved(t *testing.T) {
	s := Snapshots{t.TempDir()}
	x := snap("power", "sleep", "10 min")
	x.At = time.Now()
	if err := s.save(x); err != nil {
		t.Fatal(err)
	}
	if ids := s.ids(); len(ids) != 1 {
		t.Fatal(ids)
	}
	y, err := s.load(s.ids()[0])
	if err != nil || len(compare(x, y)) != 0 {
		t.Fatal(err, y)
	}
	if _, err := s.load(`..\x`); err == nil {
		t.Fatal("outside the folder")
	}
}

func TestDrop(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.Local)
	at := func(days, hours int) string {
		return now.AddDate(0, 0, -days).Add(time.Duration(hours) * time.Hour).Format(stamp)
	}
	ids := []string{at(200, 0), at(199, 0), at(40, 0), at(40, 2), at(1, 0), at(1, 1)}
	out := drop(ids, now)
	if len(out) != 2 || out[0] != ids[2] || out[1] != ids[0] {
		t.Fatal(out)
	}
}
