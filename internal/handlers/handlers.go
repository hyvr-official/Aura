package handlers

import (
	"html/template"
	"log"
	"net"
	"net/http"
	"strings"

	"aura/internal/auth"
	"aura/internal/backups"
	"aura/internal/config"
	"aura/internal/console"
	"aura/internal/files"
	"aura/internal/projects"
	"aura/internal/repositories"
	"aura/internal/timezone"
	"aura/internal/webhooks"
)

type Handlers struct {
	cfg        *config.Config
	sessions   *auth.SessionStore
	passwords  *auth.PasswordStore
	templates  *template.Template
	backups    *backups.Store
	runner     *backups.Runner
	files      *files.Manager
	repos      *repositories.Store
	git        *repositories.Git
	projects   *projects.Store
	docker     *projects.Docker
	commands   *console.Store
	timezones  *timezone.Store
	webhooks   *webhooks.Store
	hookRunner *webhooks.Runner
}

func New(cfg *config.Config, sessions *auth.SessionStore, passwords *auth.PasswordStore, templates *template.Template, backups *backups.Store, runner *backups.Runner, files *files.Manager, repos *repositories.Store, git *repositories.Git, projectStore *projects.Store, docker *projects.Docker, commands *console.Store, timezones *timezone.Store, webhookStore *webhooks.Store, hookRunner *webhooks.Runner) *Handlers {
	return &Handlers{cfg: cfg, sessions: sessions, passwords: passwords, templates: templates, backups: backups, runner: runner, files: files, repos: repos, git: git, projects: projectStore, docker: docker, commands: commands, timezones: timezones, webhooks: webhookStore, hookRunner: hookRunner}
}

func (h *Handlers) render(w http.ResponseWriter, status int, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := h.templates.ExecuteTemplate(w, name, data); err != nil {
		log.Printf("render %s: %v", name, err)
	}
}

type page struct {
	Title  string
	Active string
	Data   any
}

func requestHost(r *http.Request) string {
	host := r.Host
	if name, _, err := net.SplitHostPort(r.Host); err == nil {
		host = name
	}
	return strings.Trim(host, "[]")
}
