package webhooks

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"strings"
	"time"
)

type Webhook struct {
	ID        int64
	Name      string
	Token     string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (w *Webhook) Normalize() {
	w.Name = strings.TrimSpace(w.Name)
}

func (w Webhook) Validate() map[string]string {
	errs := map[string]string{}
	if w.Name == "" {
		errs["Name"] = "Name is required."
	} else if len(w.Name) > 200 {
		errs["Name"] = "Name must be at most 200 characters."
	}
	return errs
}

func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

type scanner interface {
	Scan(dest ...any) error
}

const webhookColumns = "id, name, token, created_at, updated_at"

func scanWebhook(row scanner) (Webhook, error) {
	var w Webhook
	err := row.Scan(&w.ID, &w.Name, &w.Token, &w.CreatedAt, &w.UpdatedAt)
	return w, err
}

func (s *Store) List() ([]Webhook, error) {
	rows, err := s.db.Query("SELECT " + webhookColumns + " FROM webhooks ORDER BY id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Webhook
	for rows.Next() {
		w, err := scanWebhook(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, w)
	}
	return list, rows.Err()
}

func (s *Store) Get(id int64) (Webhook, error) {
	return scanWebhook(s.db.QueryRow("SELECT "+webhookColumns+" FROM webhooks WHERE id = ?", id))
}

func (s *Store) GetByToken(token string) (Webhook, error) {
	if token == "" {
		return Webhook{}, sql.ErrNoRows
	}
	return scanWebhook(s.db.QueryRow("SELECT "+webhookColumns+" FROM webhooks WHERE token = ?", token))
}

func (s *Store) Create(w *Webhook) error {
	token, err := NewToken()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	res, err := s.db.Exec(
		"INSERT INTO webhooks (name, token, created_at, updated_at) VALUES (?, ?, ?, ?)",
		w.Name, token, now, now,
	)
	if err != nil {
		return err
	}
	w.ID, err = res.LastInsertId()
	w.Token, w.CreatedAt, w.UpdatedAt = token, now, now
	return err
}

func (s *Store) UpdateName(id int64, name string) error {
	res, err := s.db.Exec("UPDATE webhooks SET name = ?, updated_at = ? WHERE id = ?", name, time.Now().UTC(), id)
	if err != nil {
		return err
	}
	return affected(res)
}

func (s *Store) RegenerateToken(id int64) error {
	token, err := NewToken()
	if err != nil {
		return err
	}
	res, err := s.db.Exec("UPDATE webhooks SET token = ?, updated_at = ? WHERE id = ?", token, time.Now().UTC(), id)
	if err != nil {
		return err
	}
	return affected(res)
}

func (s *Store) Delete(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec("DELETE FROM webhooks WHERE id = ?", id)
	if err != nil {
		return err
	}
	if err := affected(res); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM webhook_tasks WHERE webhook_id = ?", id); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM webhook_runs WHERE webhook_id = ?", id); err != nil {
		return err
	}
	return tx.Commit()
}

func affected(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
