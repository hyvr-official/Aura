package handlers

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os/exec"
	"time"

	"aura/internal/modules"
	"aura/internal/startup"
	"aura/internal/timezone"
	"aura/internal/updates"
)

type settingsData struct {
	Report     startup.Report
	WebServer  bool
	Docker     bool
	Timezone   string
	Timezones  []string
	ServerZone string
	Clock      string
	Now        time.Time
	Version    string
	HasLatest  bool
	Update     string
	CheckedAt  time.Time
	Installing bool
	Flash      string
	Error      string
}

var settingsFlashes = map[string]string{
	"settings_updated":   "Settings updated.",
	"web_server_enabled": "Web server enabled.",
	"docker_enabled":     "Docker enabled.",
	"update_checked":     "Checked for updates.",
	"update_installed":   "Aura has been updated.",
}

var settingsErrors = map[string]string{
	"timezone_invalid":    "Choose a valid timezone.",
	"timezone_failed":     "Could not save the timezone. Check the server logs.",
	"clock_invalid":       "Choose a valid time format.",
	"clock_failed":        "Could not save the time format. Check the server logs.",
	"web_server_failed":   "Could not enable the web server. Check the system checks below and the server logs.",
	"docker_failed":       "Could not enable Docker. Check the system checks below and the server logs.",
	"update_check_failed": "Could not check for updates. Check the server logs.",
}

func (h *Handlers) SettingsIndex(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	switch status {
	case "update_checked", "update_installed", "update_check_failed":
	default:
		if !updates.Installing() {
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			if err := updates.Check(ctx); err != nil {
				log.Printf("check for updates: %v", err)
			}
			cancel()
		}
	}
	_, hasLatest := updates.Latest()
	h.render(w, http.StatusOK, "settings/index.html", page{
		Title:  "Settings",
		Active: "settings",
		Data: settingsData{
			Report:     startup.Last(),
			WebServer:  modules.WebServerEnabled(),
			Docker:     modules.DockerEnabled(),
			Timezone:   timezone.Name(),
			Timezones:  timezone.Options(),
			ServerZone: timezone.ServerName(),
			Clock:      timezone.Clock(),
			Now:        time.Now(),
			Version:    updates.Current(),
			HasLatest:  hasLatest,
			Update:     updates.Available(),
			CheckedAt:  updates.CheckedAt(),
			Installing: updates.Installing(),
			Flash:      settingsFlashes[status],
			Error:      settingsErrors[status],
		},
	})
}

func (h *Handlers) SettingsSave(w http.ResponseWriter, r *http.Request) {
	if err := h.timezones.Save(r.PostFormValue("timezone")); err != nil {
		if errors.Is(err, timezone.ErrInvalid) {
			http.Redirect(w, r, "/settings?status=timezone_invalid", http.StatusSeeOther)
			return
		}
		log.Printf("save timezone: %v", err)
		http.Redirect(w, r, "/settings?status=timezone_failed", http.StatusSeeOther)
		return
	}
	if err := h.timezones.SaveClock(r.PostFormValue("time_format")); err != nil {
		if errors.Is(err, timezone.ErrInvalid) {
			http.Redirect(w, r, "/settings?status=clock_invalid", http.StatusSeeOther)
			return
		}
		log.Printf("save time format: %v", err)
		http.Redirect(w, r, "/settings?status=clock_failed", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/settings?status=settings_updated", http.StatusSeeOther)
}

func (h *Handlers) SettingsEnableWebServer(w http.ResponseWriter, r *http.Request) {
	if modules.WebServerEnabled() {
		http.Redirect(w, r, "/settings", http.StatusSeeOther)
		return
	}
	if err := h.modules.SetWebServer(true); err != nil {
		log.Printf("enable web server: %v", err)
		http.Redirect(w, r, "/settings?status=web_server_failed", http.StatusSeeOther)
		return
	}
	startup.Run()
	if _, err := exec.LookPath("nginx"); err != nil {
		log.Printf("enable web server: nginx not installed")
		if err := h.modules.SetWebServer(false); err != nil {
			log.Printf("revert web server: %v", err)
		}
		http.Redirect(w, r, "/settings?status=web_server_failed", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/settings?status=web_server_enabled", http.StatusSeeOther)
}

func (h *Handlers) SettingsEnableDocker(w http.ResponseWriter, r *http.Request) {
	if modules.DockerEnabled() {
		http.Redirect(w, r, "/settings", http.StatusSeeOther)
		return
	}
	if err := h.modules.SetDocker(true); err != nil {
		log.Printf("enable docker: %v", err)
		http.Redirect(w, r, "/settings?status=docker_failed", http.StatusSeeOther)
		return
	}
	startup.Run()
	if _, err := exec.LookPath("docker"); err != nil {
		log.Printf("enable docker: docker not installed")
		if err := h.modules.SetDocker(false); err != nil {
			log.Printf("revert docker: %v", err)
		}
		http.Redirect(w, r, "/settings?status=docker_failed", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/settings?status=docker_enabled", http.StatusSeeOther)
}

func (h *Handlers) SettingsChecks(w http.ResponseWriter, r *http.Request) {
	h.renderChecks(w)
}

func (h *Handlers) renderChecks(w http.ResponseWriter) {
	report := startup.Run()
	w.Header().Set("X-Checks-Results", "1")
	h.render(w, http.StatusOK, "checks_results", report)
}

func (h *Handlers) SettingsCheckUpdates(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := updates.Check(ctx); err != nil {
		log.Printf("check updates: %v", err)
		http.Redirect(w, r, "/settings?status=update_check_failed#updates", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/settings?status=update_checked#updates", http.StatusSeeOther)
}

func (h *Handlers) SettingsInstallUpdate(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	version, err := updates.Install(ctx)
	if err != nil {
		log.Printf("install update: %v", err)
		status := http.StatusInternalServerError
		message := "Could not install the update. Check the server logs."
		if errors.Is(err, updates.ErrNoUpdate) || errors.Is(err, updates.ErrInstalling) {
			status = http.StatusConflict
			message = "Could not install the update: " + err.Error() + "."
		}
		writeJSON(w, status, map[string]string{"error": message})
		return
	}
	log.Printf("installed Aura %s, restarting", version)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": version})
}

func (h *Handlers) SettingsUpdateStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"version":    updates.Current(),
		"installing": updates.Installing(),
	})
}
