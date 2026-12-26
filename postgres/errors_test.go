package postgres

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestSQLStatePredicates(t *testing.T) {
	unique := fmt.Errorf("insert failed: %w", &pgconn.PgError{Code: "23505", ConstraintName: "users_email_key"})
	if !IsSQLState(unique, SQLStateUniqueViolation) || !IsUniqueViolation(unique) {
		t.Fatal("IsUniqueViolation should match wrapped 23505")
	}
	if IsForeignKeyViolation(unique) || IsCheckViolation(unique) || IsNotNullViolation(unique) || IsExclusionViolation(unique) {
		t.Fatal("other violation predicates must not match 23505")
	}
	if ConstraintName(unique) != "users_email_key" {
		t.Fatalf("ConstraintName = %q", ConstraintName(unique))
	}
	if ConstraintName(errors.New("plain")) != "" {
		t.Fatal("ConstraintName on non-pg error should be empty")
	}
	if !IsRetryableTxError(&pgconn.PgError{Code: SQLStateSerializationFailure}) || !IsRetryableTxError(&pgconn.PgError{Code: SQLStateDeadlockDetected}) {
		t.Fatal("IsRetryableTxError should match 40001 and 40P01")
	}
	if IsRetryableTxError(unique) {
		t.Fatal("23505 is not retryable")
	}
}
