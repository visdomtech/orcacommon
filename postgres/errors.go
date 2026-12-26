package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// PostgreSQL SQLSTATE error codes used by service repositories.
const (
	SQLStateUniqueViolation      = "23505"
	SQLStateForeignKeyViolation  = "23503"
	SQLStateNotNullViolation     = "23502"
	SQLStateCheckViolation       = "23514"
	SQLStateExclusionViolation   = "23P01"
	SQLStateSerializationFailure = "40001"
	SQLStateDeadlockDetected     = "40P01"
)

// IsSQLState reports whether err wraps a *pgconn.PgError with the given SQLSTATE code.
func IsSQLState(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}

// IsUniqueViolation reports SQLSTATE 23505 (unique_violation).
func IsUniqueViolation(err error) bool { return IsSQLState(err, SQLStateUniqueViolation) }

// IsForeignKeyViolation reports SQLSTATE 23503 (foreign_key_violation).
func IsForeignKeyViolation(err error) bool { return IsSQLState(err, SQLStateForeignKeyViolation) }

// IsNotNullViolation reports SQLSTATE 23502 (not_null_violation).
func IsNotNullViolation(err error) bool { return IsSQLState(err, SQLStateNotNullViolation) }

// IsCheckViolation reports SQLSTATE 23514 (check_violation).
func IsCheckViolation(err error) bool { return IsSQLState(err, SQLStateCheckViolation) }

// IsExclusionViolation reports SQLSTATE 23P01 (exclusion_violation).
func IsExclusionViolation(err error) bool { return IsSQLState(err, SQLStateExclusionViolation) }

// IsRetryableTxError reports SQLSTATE 40001 (serialization_failure) or 40P01 (deadlock_detected).
func IsRetryableTxError(err error) bool {
	return IsSQLState(err, SQLStateSerializationFailure) || IsSQLState(err, SQLStateDeadlockDetected)
}

// ConstraintName returns pgErr.ConstraintName if err wraps *pgconn.PgError,
// or "" otherwise.
func ConstraintName(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.ConstraintName
	}
	return ""
}

// Querier is satisfied by *pgxpool.Pool and pgx.Tx for pool/tx-agnostic DAOs.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// TxQuerier extends Querier with Begin (satisfied by *pgxpool.Pool and pgx.Tx).
type TxQuerier interface {
	Querier
	Begin(ctx context.Context) (pgx.Tx, error)
}
