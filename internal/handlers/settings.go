package handlers

import (
	"errors"
	"log"
	"net/http"
	"os/exec"
	"time"

	"aura/internal/modules"
	"aura/internal/startup"
	"aura/internal/timezone"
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
	Flash      string
	Error      string
}

var settingsFlashes = map[string]string{
	"settings_updated":   "Settings updated.",
	"web_server_enabled": "Web server enabled.",
	"docker_enabled":     "Docker enabled.",
}

var settingsErrors = map[string]string{
	"timezone_invalid":  "Choose a valid timezone.",
	"timezone_failed":   "Could not save the timezone. Check the server logs.",
	"clock_invalid":     "Choose a valid time format.",
	"clock_failed":      "Could not save the time format. Check the server logs.",
	"web_server_failed": "Could not enable the web server. Check the system checks below and the server logs.",
	"docker_failed":     "Could not enable Docker. Check the system checks below and the server logs.",
}

func (h *Handlers) SettingsIndex(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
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
