package db

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestEmbeddedMigrationsAreOrdered(t *testing.T) {
	ms, err := Migrations()
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) == 0 {
		t.Fatal("no migrations embedded")
	}
	for i, m := range ms {
		if m.Version != i+1 {
			t.Errorf("migration %s has version %d, want %d (no gaps)", m.Name, m.Version, i+1)
		}
	}
}

func TestLoadMigrationsRejectsBadNames(t *testing.T) {
	cases := map[string]fstest.MapFS{
		"no number": {"m/init.sql": {Data: []byte("SELECT 1")}},
		"duplicate": {
			"m/0001_a.sql": {Data: []byte("SELECT 1")},
			"m/0001_b.sql": {Data: []byte("SELECT 1")},
		},
	}
	for name, fsys := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := loadMigrations(fsys, "m"); err == nil {
				t.Error("expected an error")
			}
		})
	}
}

func TestLoadMigrationsSortsNumerically(t *testing.T) {
	fsys := fstest.MapFS{
		"m/10_late.sql": {Data: []byte("SELECT 10")},
		"m/2_early.sql": {Data: []byte("SELECT 2")},
		"m/README.md":   {Data: []byte("ignored")},
	}
	ms, err := loadMigrations(fsys, "m")
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 2 || ms[0].Version != 2 || !strings.Contains(ms[1].SQL, "10") {
		t.Errorf("unexpected order: %+v", ms)
	}
}
