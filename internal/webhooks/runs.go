package webhooks

import (
	"database/sql"
	"time"
)

const (
	RunQueued  = "queued"
	RunRunning = "running"
	RunSuccess = "success"
	RunFailed  = "failed"
)

const runLimit = 30

type Run struct {
	ID         int64
	WebhookID  int64
	Status     string
	Log        string
	RemoteAddr string
	ReceivedAt time.Time
	StartedAt  sql.NullTime
	FinishedAt sql.NullTime
}

func (r Run) StatusBadge() string {
	switch r.Status {
	case RunSuccess:
		return "text-bg-success"
	case RunFailed:
		return "text-bg-danger"
	case RunQueued:
		return "text-bg-info"
	default:
		return "text-bg-warning"
	}
}

func (r Run) Active() bool {
	return r.Status == RunQueued || r.Status == RunRunning
}

func (r Run) Duration() string {
	if !r.StartedAt.Valid {
		return "—"
	}
	end := time.Now().UTC()
	if r.FinishedAt.Valid {
		end = r.FinishedAt.Time
	}
	return end.Sub(r.StartedAt.Time).Round(time.Second).String()
}

const runColumns = "id, webhook_id, status, log, remote_addr, received_at, started_at, finished_at"

func scanRun(row scanner) (Run, error) {
	var r Run
	err := row.Scan(&r.ID, &r.WebhookID, &r.Status, &r.Log, &r.RemoteAddr, &r.ReceivedAt, &r.StartedAt, &r.FinishedAt)
	return r, err
}

func (s *Store) CreateRun(webhookID int64, remoteAddr string) (Run, error) {
	r := Run{WebhookID: webhookID, Status: RunQueued, RemoteAddr: remoteAddr, ReceivedAt: time.Now().UTC()}
	res, err := s.db.Exec(
		"INSERT INTO webhook_runs (webhook_id, status, remote_addr, received_at) VALUES (?, ?, ?, ?)",
		r.WebhookID, r.Status, r.RemoteAddr, r.ReceivedAt,
	)
	if err != nil {
		return r, err
	}
	r.ID, err = res.LastInsertId()
	if err != nil {
		return r, err
	}
	return r, s.pruneRuns(webhookID)
}

func (s *Store) pruneRuns(webhookID int64) error {
	_, err := s.db.Exec(
		`DELETE FROM webhook_runs WHERE webhook_id = ? AND status NOT IN (?, ?) AND id NOT IN (
			SELECT id FROM webhook_runs WHERE webhook_id = ? ORDER BY id DESC LIMIT ?
		)`,
		webhookID, RunQueued, RunRunning, webhookID, runLimit,
	)
	return err
}

func (s *Store) PruneAllRuns() error {
	_, err := s.db.Exec(
		`DELETE FROM webhook_runs WHERE status NOT IN (?, ?) AND id NOT IN (
			SELECT newer.id FROM webhook_runs AS newer WHERE newer.webhook_id = webhook_runs.webhook_id ORDER BY newer.id DESC LIMIT ?
		)`,
		RunQueued, RunRunning, runLimit,
	)
	return err
}

func (s *Store) GetRun(id int64) (Run, error) {
	return scanRun(s.db.QueryRow("SELECT "+runColumns+" FROM webhook_runs WHERE id = ?", id))
}

func (s *Store) MarkRunning(r *Run) error {
	r.Status = RunRunning
	r.StartedAt = sql.NullTime{Time: time.Now().UTC(), Valid: true}
	res, err := s.db.Exec("UPDATE webhook_runs SET status = ?, started_at = ? WHERE id = ?", r.Status, r.StartedAt.Time, r.ID)
	if err != nil {
		return err
	}
	return affected(res)
}

func (s *Store) SaveRunLog(r *Run) error {
	_, err := s.db.Exec("UPDATE webhook_runs SET log = ? WHERE id = ?", r.Log, r.ID)
	return err
}

func (s *Store) FinishRun(r *Run) error {
	r.FinishedAt = sql.NullTime{Time: time.Now().UTC(), Valid: true}
	if !r.StartedAt.Valid {
		r.StartedAt = r.FinishedAt
	}
	res, err := s.db.Exec(
		"UPDATE webhook_runs SET status = ?, log = ?, started_at = ?, finished_at = ? WHERE id = ?",
		r.Status, r.Log, r.StartedAt.Time, r.FinishedAt.Time, r.ID,
	)
	if err != nil {
		return err
	}
	if err := affected(res); err != nil {
		return err
	}
	return s.pruneRuns(r.WebhookID)
}

func (s *Store) FailInterruptedRuns() error {
	_, err := s.db.Exec(
		"UPDATE webhook_runs SET status = ?, log = log || ?, finished_at = ? WHERE status IN (?, ?)",
		RunFailed, "Interrupted: Aura was restarted before this run finished.\n", time.Now().UTC(), RunQueued, RunRunning,
	)
	return err
}

func (s *Store) ListRuns(webhookID int64) ([]Run, error) {
	rows, err := s.db.Query(
		"SELECT "+runColumns+" FROM webhook_runs WHERE webhook_id = ? ORDER BY id DESC LIMIT ?",
		webhookID, runLimit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

func (s *Store) LastRuns() (map[int64]Run, error) {
	rows, err := s.db.Query(
		"SELECT " + runColumns + " FROM webhook_runs WHERE id IN (SELECT MAX(id) FROM webhook_runs GROUP BY webhook_id)",
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	runs := map[int64]Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs[r.WebhookID] = r
	}
	return runs, rows.Err()
}
