package handlers

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"aura/internal/services"
	"aura/internal/sites"
)

type sitesView struct {
	Sites       []sites.Site
	Source      string
	Connected   bool
	Error       string
	Warnings    []string
	Total       int
	Online      int
	Offline     int
	Timeout     int
	TLSErrors   int
	Down        int
	Unlinked    int
	LastChecked time.Time
}

type sitesIndexData struct {
	sitesView
	Flash     string
	FlashType string
}

var siteFlashes = map[string]string{
	"checked":   "Site check completed.",
	"started":   "Service started.",
	"stopped":   "Service stopped.",
	"restarted": "Service restarted.",
	"unlinked":  "This site has no linked service.",
	"protected": "This service cannot be changed from Aura.",
	"invalid":   "Invalid site request.",
	"failed":    "Site action failed. Check the server logs.",
}

func loadSitesView() sitesView {
	result, err := sites.LoadCaddyConfig()
	if err != nil {
		return sitesView{
			Connected:   false,
			Error:       err.Error(),
			LastChecked: time.Now(),
		}
	}
	list := result.Sites
	linkWarnings := sites.LinkServices(list)
	sites.CheckAll(list)
	warnings := append([]string{}, result.Warnings...)
	warnings = append(warnings, linkWarnings...)
	view := sitesView{
		Sites:       list,
		Source:      result.Source,
		Connected:   true,
		Warnings:    uniqueWarnings(warnings),
		LastChecked: time.Now(),
	}
	for _, site := range list {
		view.Total++
		switch site.Reachability {
		case "online":
			view.Online++
		case "offline":
			view.Offline++
		case "timeout":
			view.Timeout++
		case "tls_error":
			view.TLSErrors++
		}
		if site.ServiceName == "" {
			view.Unlinked++
		}
	}
	view.Down = view.Offline + view.Timeout + view.TLSErrors
	return view
}

func uniqueWarnings(warnings []string) []string {
	seen := map[string]bool{}
	result := make([]string, 0, len(warnings))
	for _, warning := range warnings {
		warning = strings.TrimSpace(warning)
		if warning == "" || seen[warning] {
			continue
		}
		seen[warning] = true
		result = append(result, warning)
	}
	return result
}

func (h *Handlers) SitesIndex(w http.ResponseWriter, r *http.Request) {
	data := sitesIndexData{sitesView: loadSitesView()}
	status := r.URL.Query().Get("status")
	data.Flash = siteFlashes[status]
	data.FlashType = "success"
	switch status {
	case "failed", "invalid", "protected":
		data.FlashType = "danger"
	case "unlinked":
		data.FlashType = "warning"
	}
	h.render(w, http.StatusOK, "sites/index.html", page{
		Title:  "Sites & APIs",
		Active: "sites",
		Data:   data,
	})
}

func (h *Handlers) SitesList(w http.ResponseWriter, r *http.Request) {
	view := loadSitesView()
	w.Header().Set("X-Sites-List", "1")
	h.render(w, http.StatusOK, "sites_content", view)
}

func (h *Handlers) SitesCheck(w http.ResponseWriter, r *http.Request) {
	site, ok := h.findConfiguredSite(w, r)
	if !ok {
		return
	}
	if site.Wildcard {
		http.Redirect(w, r, "/sites?status=invalid", http.StatusSeeOther)
		return
	}
	checked := sites.CheckSite(site)
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		writeSitesJSON(w, http.StatusOK, checked)
		return
	}
	http.Redirect(w, r, "/sites?status=checked", http.StatusSeeOther)
}

func (h *Handlers) SitesCheckAll(w http.ResponseWriter, r *http.Request) {
	view := loadSitesView()
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		writeSitesJSON(w, http.StatusOK, view)
		return
	}
	http.Redirect(w, r, "/sites?status=checked", http.StatusSeeOther)
}

func (h *Handlers) SitesStart(w http.ResponseWriter, r *http.Request) {
	h.siteServiceAction(w, r, "start")
}

func (h *Handlers) SitesStop(w http.ResponseWriter, r *http.Request) {
	h.siteServiceAction(w, r, "stop")
}

func (h *Handlers) SitesRestart(w http.ResponseWriter, r *http.Request) {
	h.siteServiceAction(w, r, "restart")
}

func (h *Handlers) siteServiceAction(w http.ResponseWriter, r *http.Request, verb string) {
	site, ok := h.findConfiguredSite(w, r)
	if !ok {
		return
	}
	if site.ServiceName == "" {
		http.Redirect(w, r, "/sites?status=unlinked", http.StatusSeeOther)
		return
	}
	name := site.ServiceName
	if !services.ValidName(name) {
		http.Redirect(w, r, "/sites?status=invalid", http.StatusSeeOther)
		return
	}
	if name == services.ProtectedName {
		http.Redirect(w, r, "/sites?status=protected", http.StatusSeeOther)
		return
	}
	var err error
	switch verb {
	case "start":
		err = services.Start(name)
	case "stop":
		err = services.Stop(name)
	case "restart":
		err = services.Restart(name)
	}
	if err != nil {
		if errors.Is(err, services.ErrNotEditable) {
			http.Redirect(w, r, "/sites?status=protected", http.StatusSeeOther)
			return
		}
		log.Printf("%s site service %s: %v", verb, name, err)
		http.Redirect(w, r, "/sites?status=failed", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/sites?status="+verb, http.StatusSeeOther)
}

func (h *Handlers) SitesLogs(w http.ResponseWriter, r *http.Request) {
	site, ok := h.findConfiguredSite(w, r)
	if !ok {
		return
	}
	if site.ServiceName == "" || !services.ValidName(site.ServiceName) || site.ServiceName == services.ProtectedName {
		writeSitesJSON(w, http.StatusNotFound, map[string]string{"error": "This site has no linked service."})
		return
	}
	logs, err := services.Logs(site.ServiceName, 200)
	if err != nil {
		log.Printf("site logs %s: %v", site.ServiceName, err)
		writeSitesJSON(w, http.StatusInternalServerError, map[string]string{"error": "Failed to load service logs."})
		return
	}
	writeSitesJSON(w, http.StatusOK, map[string]string{"service": site.ServiceName, "logs": logs})
}

func (h *Handlers) findConfiguredSite(w http.ResponseWriter, r *http.Request) (sites.Site, bool) {
	host := strings.ToLower(strings.TrimSpace(r.PathValue("hostname")))
	if host == "" || strings.ContainsAny(host, " \t\r\n/\\?#@") {
		http.NotFound(w, r)
		return sites.Site{}, false
	}
	result, err := sites.LoadCaddyConfig()
	if err != nil {
		http.Error(w, "Caddy config is unavailable.", http.StatusServiceUnavailable)
		return sites.Site{}, false
	}
	list := result.Sites
	sites.LinkServices(list)
	for _, site := range list {
		if site.Hostname == host {
			return site, true
		}
	}
	http.NotFound(w, r)
	return sites.Site{}, false
}

func writeSitesJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("write json: %v", err)
	}
}
