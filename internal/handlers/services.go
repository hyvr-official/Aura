package handlers

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"aura/internal/services"
)

type servicesListData struct {
	Services       []services.Service
	SystemdMissing bool
}

type servicesIndexData struct {
	List      servicesListData
	Flash     string
	FlashType string
}

var serviceFlashes = map[string]string{
	"started":   "Service started.",
	"stopped":   "Service stopped.",
	"restarted": "Service restarted.",
	"enabled":   "Auto start enabled.",
	"disabled":  "Auto start disabled.",
	"created":   "Service created.",
	"updated":   "Service updated.",
	"deleted":   "Service removed.",
	"invalid":   "Invalid service details.",
	"exists":    "A service with this name already exists.",
	"protected": "This service cannot be changed from Aura.",
	"nofile":    "This service has no unit file that can be removed.",
	"failed":    "Service action failed. Check the server logs.",
}

func loadServicesList() (servicesListData, error) {
	data := servicesListData{}
	list, err := services.List()
	if errors.Is(err, services.ErrSystemdMissing) {
		data.SystemdMissing = true
		return data, nil
	}
	if err != nil {
		return data, err
	}
	data.Services = list
	return data, nil
}

func (h *Handlers) ServicesIndex(w http.ResponseWriter, r *http.Request) {
	list, err := loadServicesList()
	if err != nil {
		serverError(w, "list services", err)
		return
	}
	data := servicesIndexData{List: list}
	status := r.URL.Query().Get("status")
	data.Flash = serviceFlashes[status]
	data.FlashType = "success"
	switch status {
	case "failed", "invalid", "exists", "protected", "nofile":
		data.FlashType = "danger"
	}
	h.render(w, http.StatusOK, "services/index.html", page{
		Title:  "Services",
		Active: "services",
		Data:   data,
	})
}

func (h *Handlers) ServicesList(w http.ResponseWriter, r *http.Request) {
	list, err := loadServicesList()
	if err != nil {
		serverError(w, "list services", err)
		return
	}
	w.Header().Set("X-Services-List", "1")
	h.render(w, http.StatusOK, "services_list", list)
}

func (h *Handlers) ServicesStatus(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !services.ValidName(name) {
		http.NotFound(w, r)
		return
	}
	status, err := services.Status(name)
	if err != nil {
		serverError(w, "service status", err)
		return
	}
	logs, err := services.Logs(name, 200)
	if err != nil {
		logs = err.Error()
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"name": name, "status": status, "logs": logs})
}

func (h *Handlers) ServicesDefinition(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !services.ValidName(name) {
		http.NotFound(w, r)
		return
	}
	content, err := services.Load(name)
	if errors.Is(err, services.ErrNotEditable) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, "load service", err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"name": name, "content": content})
}

func (h *Handlers) ServicesStart(w http.ResponseWriter, r *http.Request) {
	h.serviceAction(w, r, "start", services.Start, "started")
}

func (h *Handlers) ServicesStop(w http.ResponseWriter, r *http.Request) {
	h.serviceAction(w, r, "stop", services.Stop, "stopped")
}

func (h *Handlers) ServicesRestart(w http.ResponseWriter, r *http.Request) {
	h.serviceAction(w, r, "restart", services.Restart, "restarted")
}

func (h *Handlers) ServicesEnable(w http.ResponseWriter, r *http.Request) {
	h.serviceAction(w, r, "enable", services.Enable, "enabled")
}

func (h *Handlers) ServicesDisable(w http.ResponseWriter, r *http.Request) {
	h.serviceAction(w, r, "disable", services.Disable, "disabled")
}

func (h *Handlers) ServicesDelete(w http.ResponseWriter, r *http.Request) {
	h.serviceAction(w, r, "delete", services.Delete, "deleted")
}

func (h *Handlers) serviceAction(w http.ResponseWriter, r *http.Request, action string, fn func(string) error, status string) {
	name := r.PathValue("name")
	if !services.ValidName(name) {
		http.NotFound(w, r)
		return
	}
	if err := fn(name); err != nil {
		if errors.Is(err, services.ErrNotEditable) {
			status := "protected"
			if action == "delete" && name != services.ProtectedName {
				status = "nofile"
			}
			http.Redirect(w, r, "/services?status="+status, http.StatusSeeOther)
			return
		}
		log.Printf("%s service %s: %v", action, name, err)
		http.Redirect(w, r, "/services?status=failed", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/services?status="+status, http.StatusSeeOther)
}

func (h *Handlers) ServicesStore(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	content := r.FormValue("content")
	if !services.ValidName(name) || services.ValidateContent(content) != "" {
		http.Redirect(w, r, "/services?status=invalid", http.StatusSeeOther)
		return
	}
	if err := services.Create(name, content); err != nil {
		if errors.Is(err, services.ErrExists) {
			http.Redirect(w, r, "/services?status=exists", http.StatusSeeOther)
			return
		}
		log.Printf("create service %s: %v", name, err)
		http.Redirect(w, r, "/services?status=failed", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/services?status=created", http.StatusSeeOther)
}

func (h *Handlers) ServicesUpdate(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !services.ValidName(name) {
		http.NotFound(w, r)
		return
	}
	content := r.FormValue("content")
	if services.ValidateContent(content) != "" {
		http.Redirect(w, r, "/services?status=invalid", http.StatusSeeOther)
		return
	}
	if err := services.Update(name, content); err != nil {
		if errors.Is(err, services.ErrNotEditable) {
			http.Redirect(w, r, "/services?status=protected", http.StatusSeeOther)
			return
		}
		log.Printf("update service %s: %v", name, err)
		http.Redirect(w, r, "/services?status=failed", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/services?status=updated", http.StatusSeeOther)
}
