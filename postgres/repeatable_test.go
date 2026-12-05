package postgres

import (
	"testing"
	"testing/fstest"

	"ariga.io/atlas/sql/migrate"
)

func TestRepeatableDescription(t *testing.T) {
	tests := []struct {
		name     string
		file     string
		wantDesc string
		wantOK   bool
		wantErr  bool
	}{
		{name: "simple", file: "R__create_view.sql", wantDesc: "create_view", wantOK: true},
		{name: "underscores", file: "R__create_employee_view.sql", wantDesc: "create_employee_view", wantOK: true},
		{name: "versioned", file: "20260101000000_create_table.sql", wantOK: false},
		{name: "lowercase prefix", file: "r__create_view.sql", wantOK: false},
		{name: "uppercase suffix", file: "R__create_view.SQL", wantOK: false},
		{name: "not sql", file: "R__create_view.sql.bak", wantOK: false},
		{name: "no suffix", file: "R__create_view", wantOK: false},
		{name: "empty description", file: "R__.sql", wantOK: true, wantErr: true},
		{name: "whitespace description", file: "R__ .sql", wantOK: true, wantErr: true},
		{name: "prefix only", file: "R__", wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			desc, ok, err := repeatableDescription(tt.file)
			if (err != nil) != tt.wantErr {
				t.Fatalf("repeatableDescription(%q) error = %v, wantErr %v", tt.file, err, tt.wantErr)
			}
			if ok != tt.wantOK {
				t.Fatalf("repeatableDescription(%q) ok = %v, want %v", tt.file, ok, tt.wantOK)
			}
			if desc != tt.wantDesc {
				t.Fatalf("repeatableDescription(%q) desc = %q, want %q", tt.file, desc, tt.wantDesc)
			}
		})
	}
}

func TestRepeatableChecksum(t *testing.T) {
	const hello = "hello"
	const want = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	if got := repeatableChecksum([]byte(hello)); got != want {
		t.Fatalf("repeatableChecksum(%q) = %q, want %q", hello, got, want)
	}
	if got := repeatableChecksum([]byte("hello")); got != want {
		t.Fatalf("same bytes produced different checksum: %q", got)
	}
	if got := repeatableChecksum([]byte("Hello")); got == want {
		t.Fatal("case change did not change checksum")
	}
}

func TestEmbedDir_AcceptsMultipleRepeatables(t *testing.T) {
	fsys := fstest.MapFS{
		"20260101000000_create_table.sql": &fstest.MapFile{Data: []byte("CREATE TABLE a (id int);")},
		"R__a_view.sql":                   &fstest.MapFile{Data: []byte("CREATE VIEW a_view AS SELECT 1;")},
		"R__b_view.sql":                   &fstest.MapFile{Data: []byte("CREATE VIEW b_view AS SELECT 2;")},
		"atlas.sum":                       &fstest.MapFile{Data: []byte("h1:placeholder\n")},
	}
	dir, err := embedDir(fsys, "repeatable-embed")
	if err != nil {
		t.Fatalf("embedDir with repeatables: %v", err)
	}
	files, err := dir.Files()
	if err != nil {
		t.Fatalf("dir.Files: %v", err)
	}
	if len(files) != 3 {
		t.Fatalf("expected 3 files, got %d", len(files))
	}
}

func TestSplitMigrationDir(t *testing.T) {
	dir := migrate.OpenMemDir("repeatable-split-test")
	t.Cleanup(func() { _ = dir.Close() })

	for name, data := range map[string]string{
		"20260101000000_create_table.sql": "CREATE TABLE repeatable_split (id int);",
		"20260102000000_add_column.sql":   "ALTER TABLE repeatable_split ADD COLUMN value text;",
		"R__a_view.sql":                   "CREATE VIEW repeatable_split_view AS SELECT id, value FROM repeatable_split;",
		"R__b_function.sql":               "CREATE FUNCTION repeatable_split_fn() RETURNS int LANGUAGE sql AS $$ SELECT 1; $$;",
	} {
		if err := dir.WriteFile(name, []byte(data)); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	sum, err := dir.Checksum()
	if err != nil {
		t.Fatalf("checksum: %v", err)
	}
	if err := migrate.WriteSumFile(dir, sum); err != nil {
		t.Fatalf("write sum: %v", err)
	}

	filtered, repeatables, err := splitMigrationDir(dir)
	if err != nil {
		t.Fatalf("splitMigrationDir: %v", err)
	}
	files, err := filtered.Files()
	if err != nil {
		t.Fatalf("filtered files: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("expected 2 versioned files, got %d", len(files))
	}
	if len(repeatables) != 2 {
		t.Fatalf("expected 2 repeatable files, got %d", len(repeatables))
	}
	if repeatables[0].description != "a_view" || repeatables[1].description != "b_function" {
		t.Fatalf("repeatable order = %q, %q", repeatables[0].description, repeatables[1].description)
	}
	for _, file := range files {
		if file.Name() == "R__a_view.sql" || file.Name() == "R__b_function.sql" {
			t.Fatalf("repeatable file leaked into Atlas view: %s", file.Name())
		}
	}
}

func TestSplitMigrationDir_RejectsStaleChecksum(t *testing.T) {
	dir := migrate.OpenMemDir("repeatable-split-stale-test")
	t.Cleanup(func() { _ = dir.Close() })

	if err := dir.WriteFile("R__a_view.sql", []byte("CREATE VIEW stale_view AS SELECT 1;")); err != nil {
		t.Fatalf("write repeatable: %v", err)
	}
	if err := dir.WriteFile("atlas.sum", []byte("h1:not-the-source-sum\n")); err != nil {
		t.Fatalf("write stale sum: %v", err)
	}

	if _, _, err := splitMigrationDir(dir); err == nil {
		t.Fatal("expected stale checksum error")
	}
}
