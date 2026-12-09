package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/nexusknox/devvault/internal/models"
)

// SessionRepository persists login sessions.
type SessionRepository struct {
	db DBTX
}

func NewSessionRepository(db DBTX) *SessionRepository {
	return &SessionRepository{db: db}
}

const sessionColumns = `id, token_hash, user_id, ip_address, user_agent, expires_at, last_seen_at, created_at, updated_at`

func scanSession(row scanner) (*models.Session, error) {
	var s models.Session
	err := row.Scan(&s.ID, &s.TokenHash, &s.UserID, &s.IPAddress, &s.UserAgent,
		&s.ExpiresAt, &s.LastSeenAt, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// Create inserts s and fills in its ID and timestamps.
func (r *SessionRepository) Create(ctx context.Context, s *models.Session) error {
	err := r.db.QueryRowContext(ctx, `
		INSERT INTO sessions (token_hash, user_id, ip_address, user_agent, expires_at, last_seen_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, created_at, updated_at`,
		s.TokenHash, s.UserID, s.IPAddress, s.UserAgent, s.ExpiresAt, s.LastSeenAt,
	).Scan(&s.ID, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return fmt.Errorf("insert session: %w", err)
	}
	return nil
}

// GetByTokenHash returns models.ErrNotFound if no session matches. Expiry is
// checked by the caller so it can be tested with a controllable clock.
func (r *SessionRepository) GetByTokenHash(ctx context.Context, hash []byte) (*models.Session, error) {
	s, err := scanSession(r.db.QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE token_hash = $1`, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, models.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("select session: %w", err)
	}
	return s, nil
}

// ListByUser returns a user's sessions that are still valid at now, most
// recently used first.
func (r *SessionRepository) ListByUser(ctx context.Context, userID int64, now time.Time) ([]models.Session, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+sessionColumns+` FROM sessions
		WHERE user_id = $1 AND expires_at > $2 ORDER BY last_seen_at DESC, id DESC`, userID, now)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	defer rows.Close()
	var out []models.Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, fmt.Errorf("scan session: %w", err)
		}
		out = append(out, *s)
	}
	return out, rows.Err()
}

// Touch records activity on a session.
func (r *SessionRepository) Touch(ctx context.Context, id int64, at time.Time) error {
	if _, err := r.db.ExecContext(ctx, `UPDATE sessions SET last_seen_at = $2 WHERE id = $1`, id, at); err != nil {
		return fmt.Errorf("touch session: %w", err)
	}
	return nil
}

// DeleteByTokenHash removes one session. Deleting a missing session is not an error.
func (r *SessionRepository) DeleteByTokenHash(ctx context.Context, hash []byte) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = $1`, hash); err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

// DeleteForUser removes session id only if it belongs to userID. It returns
// models.ErrNotFound otherwise, so users cannot revoke others' sessions.
func (r *SessionRepository) DeleteForUser(ctx context.Context, id, userID int64) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return expectOne(res)
}

// DeleteOthers removes all of a user's sessions except the one with keepID.
func (r *SessionRepository) DeleteOthers(ctx context.Context, userID, keepID int64) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = $1 AND id <> $2`, userID, keepID)
	if err != nil {
		return 0, fmt.Errorf("delete other sessions: %w", err)
	}
	return res.RowsAffected()
}

// DeleteExpired removes sessions that expired at or before now and returns
// how many were removed.
func (r *SessionRepository) DeleteExpired(ctx context.Context, now time.Time) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= $1`, now)
	if err != nil {
		return 0, fmt.Errorf("delete expired sessions: %w", err)
	}
	return res.RowsAffected()
}
