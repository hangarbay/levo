// Package store implements the persistence half of ascii/storage/local-store.ascii:
// durable run checkpoints and approval token state in SQLite (cgo-free driver).
//
// Approval token handles are never stored: the tokens table and the checkpoint
// token reference hold SHA-256 hashes of the handle. A database leak therefore
// does not yield usable handles.
package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" database/sql driver

	"github.com/hangarbay/levo/internal/domain"
)

var (
	// ErrClosed is returned when the store is closed or the run is closed.
	ErrClosed = errors.New("store: store is closed")
	// ErrInvalidTokenState is returned for an unknown approval state.
	ErrInvalidTokenState = errors.New("store: invalid token state")
	// ErrInvalidCheckpoint is returned when a checkpoint lacks a run id.
	ErrInvalidCheckpoint = errors.New("store: checkpoint requires run_id")
)

// Clock is the minimal time source for updated_at/created_at columns.
type Clock interface {
	Now() time.Time
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// Store is a SQLite-backed implementation of local-store. It serializes
// writes through a single connection to keep durability simple.
type Store struct {
	db     *sql.DB
	clock  Clock
	mu     sync.Mutex
	closed bool
}

var migrations = []string{
	`CREATE TABLE checkpoints (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		run_id TEXT NOT NULL,
		step_id TEXT NOT NULL,
		observation TEXT,
		action TEXT,
		token_ref TEXT,
		outcome TEXT,
		created_at INTEGER NOT NULL
	);
	CREATE INDEX idx_checkpoints_run ON checkpoints(run_id, id);`,
	`CREATE TABLE tokens (
		handle_hash TEXT PRIMARY KEY,
		run_id TEXT NOT NULL,
		step_id TEXT NOT NULL,
		action_digest TEXT NOT NULL,
		target TEXT NOT NULL,
		observed_state_digest TEXT NOT NULL,
		expires_at INTEGER NOT NULL,
		state TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	);
	CREATE INDEX idx_tokens_run_state ON tokens(run_id, state);`,
	`CREATE TABLE settings (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	);`,
}

// Open opens (creating if needed) the SQLite database at path and applies
// migrations.
func Open(path string) (*Store, error) {
	return OpenWithClock(path, nil)
}

// OpenWithClock is Open with an injected clock for deterministic tests.
func OpenWithClock(path string, clock Clock) (*Store, error) {
	if clock == nil {
		clock = systemClock{}
	}
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(FULL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	db.SetMaxOpenConns(1) // single writer: durable, simple ordering
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: ping: %w", err)
	}
	s := &Store{db: db, clock: clock}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at INTEGER NOT NULL
	)`); err != nil {
		return fmt.Errorf("store: migrations table: %w", err)
	}
	var current int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return fmt.Errorf("store: migration version: %w", err)
	}
	for i := current; i < len(migrations); i++ {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("store: begin migration %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("store: migration %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at) VALUES (?, ?)`, i+1, s.now()); err != nil {
			tx.Rollback()
			return fmt.Errorf("store: record migration %d: %w", i+1, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("store: commit migration %d: %w", i+1, err)
		}
	}
	return nil
}

func (s *Store) now() int64 { return s.clock.Now().UTC().Unix() }

// Close closes the database.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	return s.db.Close()
}

// HashHandle returns the lowercase hex SHA-256 of a token handle. This is the
// only form in which a handle is persisted.
func HashHandle(handle domain.TokenHandle) string {
	sum := sha256.Sum256([]byte(handle))
	return hex.EncodeToString(sum[:])
}

func validApprovalState(st domain.ApprovalState) bool {
	for _, v := range (domain.ApprovalState("")).Values() {
		if domain.ApprovalState(v) == st {
			return true
		}
	}
	return false
}

// SaveCheckpoint durably appends a checkpoint for cp.RunID.
func (s *Store) SaveCheckpoint(ctx context.Context, cp domain.Checkpoint) error {
	if cp.RunID == "" {
		return ErrInvalidCheckpoint
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	var obsJSON, actionJSON, tokenRef, outcome any
	if cp.Observation != nil {
		b, err := json.Marshal(cp.Observation)
		if err != nil {
			return fmt.Errorf("store: marshal observation: %w", err)
		}
		obsJSON = string(b)
	}
	if cp.Action != nil {
		b, err := json.Marshal(cp.Action)
		if err != nil {
			return fmt.Errorf("store: marshal action: %w", err)
		}
		actionJSON = string(b)
	}
	if cp.TokenID != nil {
		tokenRef = HashHandle(*cp.TokenID)
	}
	if cp.Outcome != nil {
		outcome = string(*cp.Outcome)
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO checkpoints(run_id, step_id, observation, action, token_ref, outcome, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		string(cp.RunID), string(cp.StepID), obsJSON, actionJSON, tokenRef, outcome, s.now())
	if err != nil {
		return fmt.Errorf("store: save checkpoint: %w", err)
	}
	return nil
}

// LoadLastCheckpoint returns the most recent checkpoint for runID, or
// (nil, nil) when the run has none. A stored token reference is returned in
// Checkpoint.TokenID as a hash reference (use LoadTokenStateByRef to resolve).
func (s *Store) LoadLastCheckpoint(ctx context.Context, runID domain.RunId) (*domain.Checkpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	row := s.db.QueryRowContext(ctx,
		`SELECT step_id, observation, action, token_ref, outcome
		 FROM checkpoints WHERE run_id = ? ORDER BY id DESC LIMIT 1`, string(runID))
	var stepID string
	var obsJSON, actionJSON, tokenRef, outcome sql.NullString
	err := row.Scan(&stepID, &obsJSON, &actionJSON, &tokenRef, &outcome)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: load checkpoint: %w", err)
	}
	cp := &domain.Checkpoint{RunID: runID, StepID: domain.StepId(stepID)}
	if obsJSON.Valid {
		var obs domain.Observation
		if err := json.Unmarshal([]byte(obsJSON.String), &obs); err != nil {
			return nil, fmt.Errorf("store: unmarshal observation: %w", err)
		}
		cp.Observation = &obs
	}
	if actionJSON.Valid {
		var act domain.Action
		if err := json.Unmarshal([]byte(actionJSON.String), &act); err != nil {
			return nil, fmt.Errorf("store: unmarshal action: %w", err)
		}
		cp.Action = &act
	}
	if tokenRef.Valid {
		ref := domain.TokenHandle(tokenRef.String)
		cp.TokenID = &ref
	}
	if outcome.Valid {
		o := domain.StepOutcome(outcome.String)
		cp.Outcome = &o
	}
	return cp, nil
}

// SaveTokenState upserts approval token state keyed by the SHA-256 of
// token.TokenID. The raw handle is never written.
func (s *Store) SaveTokenState(ctx context.Context, token domain.ApprovalToken) error {
	if token.TokenID == "" {
		return errors.New("store: token requires a handle")
	}
	if !validApprovalState(token.State) {
		return ErrInvalidTokenState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	target, err := json.Marshal(token.Target)
	if err != nil {
		return fmt.Errorf("store: marshal target: %w", err)
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO tokens(handle_hash, run_id, step_id, action_digest, target, observed_state_digest, expires_at, state, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(handle_hash) DO UPDATE SET
		   run_id = excluded.run_id,
		   step_id = excluded.step_id,
		   action_digest = excluded.action_digest,
		   target = excluded.target,
		   observed_state_digest = excluded.observed_state_digest,
		   expires_at = excluded.expires_at,
		   state = excluded.state,
		   updated_at = excluded.updated_at`,
		HashHandle(token.TokenID), string(token.RunID), string(token.StepID), token.ActionDigest,
		string(target), token.ObservedStateDigest, token.ExpiresAt, string(token.State), s.now())
	if err != nil {
		return fmt.Errorf("store: save token state: %w", err)
	}
	return nil
}

// LoadTokenState returns the stored state for handle, or (nil, nil) when the
// handle is unknown. The returned ApprovalToken has an empty TokenID: the
// handle is a lookup key and is not stored.
func (s *Store) LoadTokenState(ctx context.Context, handle domain.TokenHandle) (*domain.ApprovalToken, error) {
	return s.LoadTokenStateByRef(ctx, domain.TokenHandle(HashHandle(handle)))
}

// LoadTokenStateByRef resolves a token by its stored hash reference (the value
// returned in Checkpoint.TokenID after a load).
func (s *Store) LoadTokenStateByRef(ctx context.Context, ref domain.TokenHandle) (*domain.ApprovalToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	row := s.db.QueryRowContext(ctx,
		`SELECT run_id, step_id, action_digest, target, observed_state_digest, expires_at, state
		 FROM tokens WHERE handle_hash = ?`, string(ref))
	var runID, stepID, actionDigest, targetJSON, observedDigest, state string
	var expiresAt int64
	err := row.Scan(&runID, &stepID, &actionDigest, &targetJSON, &observedDigest, &expiresAt, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: load token state: %w", err)
	}
	var target domain.ActionTarget
	if err := json.Unmarshal([]byte(targetJSON), &target); err != nil {
		return nil, fmt.Errorf("store: unmarshal target: %w", err)
	}
	return &domain.ApprovalToken{
		RunID:               domain.RunId(runID),
		StepID:              domain.StepId(stepID),
		ActionDigest:        actionDigest,
		Target:              target,
		ObservedStateDigest: observedDigest,
		ExpiresAt:           expiresAt,
		State:               domain.ApprovalState(state),
	}, nil
}

// InvalidateUnconsumedTokens marks every Pending token of runID Invalidated
// and returns how many rows changed. The raw handles are unknown to the store
// and are not needed for invalidation.
func (s *Store) InvalidateUnconsumedTokens(ctx context.Context, runID domain.RunId) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, ErrClosed
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE tokens SET state = ?, updated_at = ? WHERE run_id = ? AND state = ?`,
		string(domain.ApprovalInvalidated), s.now(), string(runID), string(domain.ApprovalPending))
	if err != nil {
		return 0, fmt.Errorf("store: invalidate tokens: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store: invalidate rows: %w", err)
	}
	return int(n), nil
}

// TransitionTokenState atomically moves a token from state `from` to state
// `to`. It reports whether the row was updated; false means the token was not
// in `from` (another caller consumed or invalidated it, or it is unknown).
func (s *Store) TransitionTokenState(ctx context.Context, handle domain.TokenHandle, from, to domain.ApprovalState) (bool, error) {
	if !validApprovalState(from) || !validApprovalState(to) {
		return false, ErrInvalidTokenState
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false, ErrClosed
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE tokens SET state = ?, updated_at = ? WHERE handle_hash = ? AND state = ?`,
		string(to), s.now(), HashHandle(handle), string(from))
	if err != nil {
		return false, fmt.Errorf("store: transition token: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: transition rows: %w", err)
	}
	return n > 0, nil
}

// CountTokens returns the number of token rows for runID in state, for tests.
func (s *Store) CountTokens(ctx context.Context, runID domain.RunId, state domain.ApprovalState) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, ErrClosed
	}
	var n int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM tokens WHERE run_id = ? AND state = ?`, string(runID), string(state)).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count tokens: %w", err)
	}
	return n, nil
}

// SchemaVersion reports the applied migration version.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var v int
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v)
	return v, err
}

// SaveSetting stores a user/settings value by key, replacing any previous value.
func (s *Store) SaveSetting(ctx context.Context, key, value string) error {
	if key == "" {
		return errors.New("store: setting key is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO settings(key, value, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		key, value, s.now())
	if err != nil {
		return fmt.Errorf("store: save setting: %w", err)
	}
	return nil
}

// LoadSetting returns the stored value for key and whether it exists.
func (s *Store) LoadSetting(ctx context.Context, key string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", false, ErrClosed
	}
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("store: load setting: %w", err)
	}
	return value, true, nil
}
