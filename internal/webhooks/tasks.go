package webhooks

import (
	"strings"
	"time"

	"aura/internal/containers"
	"aura/internal/modules"
)

const (
	TypeCommands  = "commands"
	TypePull      = "pull_repository"
	TypeContainer = "container_state"
	TypeRedeploy  = "redeploy_container"
	TypeImage     = "pull_image"
	TypeCompose   = "compose_state"
)

const (
	StateStart   = "start"
	StateRestart = "restart"
	StateStop    = "stop"
	StateUp      = "up"
	StateDown    = "down"
)

const (
	maxCommandsLength = 64 << 10
	maxImageLength    = 255
)

type TaskType struct {
	Type        string
	Label       string
	Icon        string
	Description string
	Docker      bool
}

var taskTypes = []TaskType{
	{Type: TypeCommands, Label: "Run commands", Icon: "ri-terminal-box-line", Description: "Run bash commands on the server."},
	{Type: TypePull, Label: "Pull repository", Icon: "ri-git-repository-line", Description: "Pull the latest changes of a repository."},
	{Type: TypeContainer, Label: "Change container state", Icon: "ri-box-3-line", Description: "Start, restart or stop a container.", Docker: true},
	{Type: TypeRedeploy, Label: "Redeploy container", Icon: "ri-restart-line", Description: "Pull the latest image and recreate a container.", Docker: true},
	{Type: TypeImage, Label: "Pull image", Icon: "ri-download-cloud-2-line", Description: "Pull the latest version of a Docker image.", Docker: true},
	{Type: TypeCompose, Label: "Compose up or down", Icon: "ri-stack-line", Description: "Bring a compose file up or down using its commands.", Docker: true},
}

func Types() []TaskType {
	if modules.DockerEnabled() {
		return taskTypes
	}
	list := make([]TaskType, 0, len(taskTypes))
	for _, info := range taskTypes {
		if !info.Docker {
			list = append(list, info)
		}
	}
	return list
}

func typeInfo(t string) (TaskType, bool) {
	for _, info := range taskTypes {
		if info.Type == t {
			return info, true
		}
	}
	return TaskType{}, false
}

func ValidType(t string) bool {
	_, ok := typeInfo(t)
	return ok
}

type StateOption struct {
	Value string
	Label string
}

func States() []StateOption {
	return []StateOption{
		{Value: StateStart, Label: "Start"},
		{Value: StateRestart, Label: "Restart"},
		{Value: StateStop, Label: "Stop"},
	}
}

func ComposeStates() []StateOption {
	return []StateOption{
		{Value: StateUp, Label: "Up"},
		{Value: StateDown, Label: "Down"},
	}
}

func StateLabel(state string) string {
	for _, option := range append(States(), ComposeStates()...) {
		if option.Value == state {
			return option.Label
		}
	}
	return state
}

type Task struct {
	ID            int64
	WebhookID     int64
	Type          string
	Position      int
	Commands      string
	RepositoryID  int64
	Container     string
	State         string
	Image         string
	ComposeID     int64
	ComposeFolder string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (t Task) TypeLabel() string {
	if info, ok := typeInfo(t.Type); ok {
		return info.Label
	}
	return t.Type
}

func (t Task) Icon() string {
	if info, ok := typeInfo(t.Type); ok {
		return info.Icon
	}
	return "ri-question-line"
}

func (t Task) StateLabel() string {
	return StateLabel(t.State)
}

func (t Task) StateClass() string {
	switch t.State {
	case StateStart, StateUp:
		return "text-success"
	case StateStop, StateDown:
		return "text-danger"
	}
	return "text-warning"
}

func (t Task) FirstCommand() string {
	for _, line := range strings.Split(t.Commands, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

func (t Task) CommandLines() int {
	count := 0
	for _, line := range strings.Split(t.Commands, "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count
}

func (t Task) IsCommands() bool  { return t.Type == TypeCommands }
func (t Task) IsPull() bool      { return t.Type == TypePull }
func (t Task) IsContainer() bool { return t.Type == TypeContainer }
func (t Task) IsRedeploy() bool  { return t.Type == TypeRedeploy }
func (t Task) IsImage() bool     { return t.Type == TypeImage }
func (t Task) IsCompose() bool   { return t.Type == TypeCompose }

func (t *Task) Normalize() {
	t.Type = strings.TrimSpace(t.Type)
	t.Commands = strings.TrimSpace(strings.ReplaceAll(t.Commands, "\r\n", "\n"))
	t.Container = strings.TrimSpace(t.Container)
	t.State = strings.TrimSpace(t.State)
	t.Image = strings.TrimSpace(t.Image)
	t.ComposeFolder = strings.TrimSpace(t.ComposeFolder)
	switch t.Type {
	case TypeCommands:
		t.RepositoryID, t.Container, t.State, t.Image = 0, "", "", ""
	case TypePull:
		t.Commands, t.Container, t.State, t.Image = "", "", "", ""
	case TypeContainer:
		t.Commands, t.RepositoryID, t.Image = "", 0, ""
	case TypeRedeploy:
		t.Commands, t.RepositoryID, t.State, t.Image = "", 0, "", ""
	case TypeImage:
		t.Commands, t.RepositoryID, t.Container, t.State = "", 0, "", ""
	case TypeCompose:
		t.Commands, t.RepositoryID, t.Container, t.Image = "", 0, "", ""
	}
	if t.Type != TypeCompose {
		t.ComposeID, t.ComposeFolder = 0, ""
	}
}

func (t Task) Validate() map[string]string {
	errs := map[string]string{}
	if info, ok := typeInfo(t.Type); ok && info.Docker && !modules.DockerEnabled() {
		errs["Type"] = "Docker is not enabled. Enable it from Settings."
		return errs
	}
	switch t.Type {
	case TypeCommands:
		if t.Commands == "" {
			errs["Commands"] = "Commands are required."
		} else if len(t.Commands) > maxCommandsLength {
			errs["Commands"] = "Commands are too long."
		}
	case TypePull:
		if t.RepositoryID <= 0 {
			errs["RepositoryID"] = "Select a repository."
		}
	case TypeContainer:
		if t.Container == "" {
			errs["Container"] = "Select a container."
		} else if !containers.ValidID(t.Container) {
			errs["Container"] = "Select a valid container."
		}
		switch t.State {
		case StateStart, StateRestart, StateStop:
		default:
			errs["State"] = "Select a state."
		}
	case TypeRedeploy:
		if t.Container == "" {
			errs["Container"] = "Select a container."
		} else if !containers.ValidID(t.Container) {
			errs["Container"] = "Select a valid container."
		}
	case TypeImage:
		if t.Image == "" {
			errs["Image"] = "Image is required."
		} else if len(t.Image) > maxImageLength || !containers.ValidImageRef(t.Image) {
			errs["Image"] = "Enter a valid image, like nginx:latest."
		}
	case TypeCompose:
		if t.ComposeID <= 0 {
			errs["ComposeID"] = "Select a compose."
		}
		if t.ComposeFolder == "" {
			errs["ComposeFolder"] = "Select a compose file."
		}
		switch t.State {
		case StateUp, StateDown:
		default:
			errs["State"] = "Select an action."
		}
	default:
		errs["Type"] = "Select a valid task."
	}
	return errs
}

const taskColumns = "id, webhook_id, type, position, commands, repository_id, container, state, image, compose_id, compose_folder, created_at, updated_at"

func scanTask(row scanner) (Task, error) {
	var t Task
	err := row.Scan(&t.ID, &t.WebhookID, &t.Type, &t.Position, &t.Commands, &t.RepositoryID, &t.Container, &t.State, &t.Image, &t.ComposeID, &t.ComposeFolder, &t.CreatedAt, &t.UpdatedAt)
	return t, err
}

func (s *Store) ListTasks(webhookID int64) ([]Task, error) {
	rows, err := s.db.Query("SELECT "+taskColumns+" FROM webhook_tasks WHERE webhook_id = ? ORDER BY position, id", webhookID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

func (s *Store) GetTask(webhookID, id int64) (Task, error) {
	return scanTask(s.db.QueryRow("SELECT "+taskColumns+" FROM webhook_tasks WHERE webhook_id = ? AND id = ?", webhookID, id))
}

func (s *Store) CountTasks() (map[int64]int, error) {
	rows, err := s.db.Query("SELECT webhook_id, COUNT(*) FROM webhook_tasks GROUP BY webhook_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		counts[id] = n
	}
	return counts, rows.Err()
}

func (s *Store) CreateTask(t *Task) error {
	now := time.Now().UTC()
	var position int
	if err := s.db.QueryRow("SELECT COALESCE(MAX(position), 0) + 1 FROM webhook_tasks WHERE webhook_id = ?", t.WebhookID).Scan(&position); err != nil {
		return err
	}
	res, err := s.db.Exec(
		`INSERT INTO webhook_tasks (webhook_id, type, position, commands, repository_id, container, state, image, compose_id, compose_folder, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.WebhookID, t.Type, position, t.Commands, t.RepositoryID, t.Container, t.State, t.Image, t.ComposeID, t.ComposeFolder, now, now,
	)
	if err != nil {
		return err
	}
	t.ID, err = res.LastInsertId()
	t.Position, t.CreatedAt, t.UpdatedAt = position, now, now
	return err
}

func (s *Store) UpdateTask(t *Task) error {
	now := time.Now().UTC()
	res, err := s.db.Exec(
		"UPDATE webhook_tasks SET commands = ?, repository_id = ?, container = ?, state = ?, image = ?, compose_id = ?, compose_folder = ?, updated_at = ? WHERE webhook_id = ? AND id = ?",
		t.Commands, t.RepositoryID, t.Container, t.State, t.Image, t.ComposeID, t.ComposeFolder, now, t.WebhookID, t.ID,
	)
	if err != nil {
		return err
	}
	t.UpdatedAt = now
	return affected(res)
}

func (s *Store) DeleteTask(webhookID, id int64) error {
	res, err := s.db.Exec("DELETE FROM webhook_tasks WHERE webhook_id = ? AND id = ?", webhookID, id)
	if err != nil {
		return err
	}
	return affected(res)
}

func (s *Store) ReorderTasks(webhookID int64, ids []int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, id := range ids {
		if _, err := tx.Exec("UPDATE webhook_tasks SET position = ? WHERE webhook_id = ? AND id = ?", i+1, webhookID, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
