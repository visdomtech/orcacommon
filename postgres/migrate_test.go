package postgres

import (
	"testing"

	"ariga.io/atlas/sql/migrate"
)

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		name string
		a    string
		b    string
		want int
	}{
		{name: "timestamp order", a: "20251201000000", b: "20260101000000", want: -1},
		{name: "timestamp equal", a: "20260101000000", b: "20260101000000", want: 0},
		{name: "semver numeric components", a: "1.8.9.9", b: "1.8.9.11", want: -1},
		{name: "semver missing component", a: "1.8.9", b: "1.8.9.0", want: 0},
		{name: "major version", a: "2.0.0", b: "1.9.9", want: 1},
		{name: "leading zeros", a: "1.02", b: "1.2", want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := compareVersions(tt.a, tt.b)
			if (got < 0) != (tt.want < 0) || (got > 0) != (tt.want > 0) {
				t.Fatalf("compareVersions(%q, %q) = %d, want sign %d", tt.a, tt.b, got, tt.want)
			}
		})
	}
}

func TestMigrationFileHash(t *testing.T) {
	hf := migrate.HashFile{
		{N: "20260101000000_baseline.sql", H: "abc123"},
	}
	hash, err := migrationFileHash(hf, "20260101000000_baseline.sql")
	if err != nil {
		t.Fatalf("migrationFileHash: %v", err)
	}
	if hash != "abc123" {
		t.Fatalf("migrationFileHash = %q, want abc123", hash)
	}
	if _, err := migrationFileHash(hf, "missing.sql"); err == nil {
		t.Fatal("expected error for missing checksum entry")
	}
	if _, err := migrationFileHash(migrate.HashFile{{N: "empty.sql", H: ""}}, "empty.sql"); err == nil {
		t.Fatal("expected error for empty checksum entry")
	}
}
