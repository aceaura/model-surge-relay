package chat

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aceaura/model-surge-relay/backend/apperr"
	"github.com/aceaura/model-surge-relay/backend/domain"
)

type repository interface {
	listSessions(ctx context.Context) ([]Session, error)
	createSession(ctx context.Context, session Session) (Session, error)
	renameSession(ctx context.Context, id, title string) error
	deleteSession(ctx context.Context, id string) error
	getSession(ctx context.Context, id string) (Session, error)
	setRoute(ctx context.Context, id, downstreamID string, proto domain.Protocol) error
	listMessages(ctx context.Context, sessionID string) ([]Message, error)
	appendMessage(ctx context.Context, message Message, autoTitle string) (Message, error)
	clearMessages(ctx context.Context, sessionID string) error
}

type pgRepository struct {
	pool *pgxpool.Pool
}

const sessionColumns = `id, title, downstream_id, protocol, created_at, updated_at`
const messageColumns = `id, session_id, role, content, request_id, meta, attachments, created_at`

type scanner interface {
	Scan(dest ...any) error
}

func (r *pgRepository) listSessions(ctx context.Context) ([]Session, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+sessionColumns+` FROM chat_sessions ORDER BY updated_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sessions := make([]Session, 0)
	for rows.Next() {
		session, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		sessions = append(sessions, session)
	}
	return sessions, rows.Err()
}

func (r *pgRepository) createSession(ctx context.Context, session Session) (Session, error) {
	return scanSession(r.pool.QueryRow(ctx, `INSERT INTO chat_sessions (id, title, downstream_id, protocol)
		VALUES ($1, $2, $3, $4) RETURNING `+sessionColumns,
		session.ID, session.Title, session.DownstreamID, session.Protocol))
}

func (r *pgRepository) renameSession(ctx context.Context, id, title string) error {
	result, err := r.pool.Exec(ctx, `UPDATE chat_sessions SET title = $1, updated_at = now() WHERE id = $2`, title, id)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return apperr.New(apperr.NotFound, "chat session not found")
	}
	return nil
}

func (r *pgRepository) deleteSession(ctx context.Context, id string) error {
	result, err := r.pool.Exec(ctx, `DELETE FROM chat_sessions WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return apperr.New(apperr.NotFound, "chat session not found")
	}
	return nil
}

func (r *pgRepository) getSession(ctx context.Context, id string) (Session, error) {
	session, err := scanSession(r.pool.QueryRow(ctx, `SELECT `+sessionColumns+` FROM chat_sessions WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, apperr.New(apperr.NotFound, "chat session not found")
	}
	return session, err
}

func scanSession(row scanner) (Session, error) {
	var session Session
	var protocol string
	if err := row.Scan(&session.ID, &session.Title, &session.DownstreamID, &protocol, &session.CreatedAt, &session.UpdatedAt); err != nil {
		return Session{}, err
	}
	session.Protocol = domain.Protocol(protocol)
	session.CreatedAt = session.CreatedAt.UTC()
	session.UpdatedAt = session.UpdatedAt.UTC()
	return session, nil
}

func (r *pgRepository) setRoute(ctx context.Context, id, downstreamID string, proto domain.Protocol) error {
	result, err := r.pool.Exec(ctx, `UPDATE chat_sessions SET downstream_id = $2, protocol = $3 WHERE id = $1`, id, downstreamID, proto)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return apperr.New(apperr.NotFound, "chat session not found")
	}
	return nil
}

func (r *pgRepository) listMessages(ctx context.Context, sessionID string) ([]Message, error) {
	rows, err := r.pool.Query(ctx, `SELECT `+messageColumns+` FROM chat_messages WHERE session_id = $1 ORDER BY id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	messages := make([]Message, 0)
	for rows.Next() {
		message, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		messages = append(messages, message)
	}
	return messages, rows.Err()
}

func (r *pgRepository) appendMessage(ctx context.Context, message Message, autoTitle string) (Message, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Message{}, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))

	var rawMeta []byte
	if message.Meta != nil {
		rawMeta, err = json.Marshal(message.Meta)
		if err != nil {
			return Message{}, err
		}
	}
	var requestID any
	if message.RequestID != "" {
		requestID = message.RequestID
	}
	attachments := message.Attachments
	if message.Role != RoleUser || attachments == nil {
		attachments = []Attachment{}
	}
	rawAttachments, err := json.Marshal(attachments)
	if err != nil {
		return Message{}, err
	}
	message, err = scanMessage(tx.QueryRow(ctx, `INSERT INTO chat_messages (session_id, role, content, request_id, meta, attachments)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6::jsonb) RETURNING `+messageColumns,
		message.SessionID, message.Role, message.Content, requestID, rawMeta, rawAttachments))
	if err != nil {
		return Message{}, err
	}
	result, err := tx.Exec(ctx, `UPDATE chat_sessions SET updated_at = now(),
		title = CASE WHEN $2 <> '' AND title = '新对话' THEN $2 ELSE title END WHERE id = $1`, message.SessionID, autoTitle)
	if err != nil {
		return Message{}, err
	}
	if result.RowsAffected() == 0 {
		return Message{}, apperr.New(apperr.NotFound, "chat session not found")
	}
	if err := tx.Commit(ctx); err != nil {
		return Message{}, err
	}
	return message, nil
}

func (r *pgRepository) clearMessages(ctx context.Context, sessionID string) error {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	result, err := tx.Exec(ctx, `UPDATE chat_sessions SET updated_at = now() WHERE id = $1`, sessionID)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return apperr.New(apperr.NotFound, "chat session not found")
	}
	if _, err := tx.Exec(ctx, `DELETE FROM chat_messages WHERE session_id = $1`, sessionID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func scanMessage(row scanner) (Message, error) {
	var message Message
	var role string
	var requestID *string
	var rawMeta, rawAttachments []byte
	if err := row.Scan(&message.ID, &message.SessionID, &role, &message.Content, &requestID, &rawMeta, &rawAttachments, &message.CreatedAt); err != nil {
		return Message{}, err
	}
	message.Role = Role(role)
	if requestID != nil {
		message.RequestID = *requestID
	}
	if len(rawMeta) != 0 {
		var meta Metadata
		if err := json.Unmarshal(rawMeta, &meta); err != nil {
			return Message{}, errors.New("decode chat message metadata")
		}
		message.Meta = &meta
	}
	message.Attachments = []Attachment{}
	if len(rawAttachments) != 0 {
		if err := json.Unmarshal(rawAttachments, &message.Attachments); err != nil {
			return Message{}, errors.New("decode chat message attachments")
		}
		if message.Attachments == nil {
			message.Attachments = []Attachment{}
		}
	}
	message.CreatedAt = message.CreatedAt.UTC()
	return message, nil
}
