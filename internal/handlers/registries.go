package handlers

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strconv"

	"aura/internal/registries"
)

type registriesIndexData struct {
	Registries []registries.Registry
	Flash      string
	FlashType  string
}

type registriesUpsertData struct {
	Registry    registries.Registry
	Types       []registries.Option
	Errors      map[string]string
	HasPassword bool
	HasSecret   bool
}

type registryTestResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

var registryErrorOrder = []string{"Name", "Type", "URL", "Username", "Password", "AWSRegion", "AWSAccessKey", "AWSSecretKey"}

var registryFlashes = map[string]string{
	"created":      "Registry created.",
	"updated":      "Registry updated.",
	"deleted":      "Registry deleted.",
	"login_failed": "Registry saved, but logging Docker in to it failed. Use Test connection to check the details.",
}

var registryFlashTypes = map[string]string{
	"login_failed": "warning",
}

func (h *Handlers) RegistriesIndex(w http.ResponseWriter, r *http.Request) {
	list, err := h.registries.List()
	if err != nil {
		serverError(w, "list registries", err)
		return
	}
	status := r.URL.Query().Get("status")
	flashType := registryFlashTypes[status]
	if flashType == "" {
		flashType = "success"
	}
	h.render(w, http.StatusOK, "registries/index.html", page{
		Title:  "Registries",
		Active: "registries",
		Data:   registriesIndexData{Registries: list, Flash: registryFlashes[status], FlashType: flashType},
	})
}

func (h *Handlers) RegistriesCreate(w http.ResponseWriter, r *http.Request) {
	registry := registries.Registry{Type: registries.TypeGeneric, Visibility: registries.VisibilityPrivate}
	h.renderRegistryForm(w, http.StatusOK, registry, registries.Registry{}, nil)
}

func (h *Handlers) RegistriesStore(w http.ResponseWriter, r *http.Request) {
	registry := registryFromForm(r)
	if errs := registry.Validate(); len(errs) > 0 {
		h.renderRegistryForm(w, http.StatusUnprocessableEntity, registry, registries.Registry{}, errs)
		return
	}
	if err := h.registries.Create(&registry); err != nil {
		serverError(w, "create registry", err)
		return
	}
	status := "created"
	if err := h.registryAuth.Apply(nil, &registry); err != nil {
		log.Printf("registry %q login: %v", registry.Name, err)
		status = "login_failed"
	}
	http.Redirect(w, r, "/registries?status="+status, http.StatusSeeOther)
}

func (h *Handlers) RegistriesEdit(w http.ResponseWriter, r *http.Request) {
	registry, ok := h.findRegistry(w, r)
	if !ok {
		return
	}
	h.renderRegistryForm(w, http.StatusOK, registry, registry, nil)
}

func (h *Handlers) RegistriesUpdate(w http.ResponseWriter, r *http.Request) {
	existing, ok := h.findRegistry(w, r)
	if !ok {
		return
	}
	registry := registryFromForm(r)
	registry.ID = existing.ID
	registry.KeepSecrets(existing)
	if errs := registry.Validate(); len(errs) > 0 {
		h.renderRegistryForm(w, http.StatusUnprocessableEntity, registry, existing, errs)
		return
	}
	err := h.registries.Update(&registry)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, "update registry", err)
		return
	}
	status := "updated"
	if err := h.registryAuth.Apply(&existing, &registry); err != nil {
		log.Printf("registry %q login: %v", registry.Name, err)
		status = "login_failed"
	}
	http.Redirect(w, r, "/registries?status="+status, http.StatusSeeOther)
}

func (h *Handlers) RegistriesDelete(w http.ResponseWriter, r *http.Request) {
	registry, ok := h.findRegistry(w, r)
	if !ok {
		return
	}
	err := h.registries.Delete(registry.ID)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, "delete registry", err)
		return
	}
	if err := h.registryAuth.Apply(&registry, nil); err != nil {
		log.Printf("registry %q logout: %v", registry.Name, err)
	}
	http.Redirect(w, r, "/registries?status=deleted", http.StatusSeeOther)
}

func (h *Handlers) RegistriesTest(w http.ResponseWriter, r *http.Request) {
	registry, ok := h.findRegistry(w, r)
	if !ok {
		return
	}
	testRegistry(w, r, registry)
}

func (h *Handlers) RegistriesTestForm(w http.ResponseWriter, r *http.Request) {
	registry := registryFromForm(r)
	if id, err := strconv.ParseInt(r.PostFormValue("id"), 10, 64); err == nil && id > 0 {
		existing, err := h.registries.Get(id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			serverError(w, "get registry", err)
			return
		}
		if err == nil {
			registry.ID = existing.ID
			registry.KeepSecrets(existing)
		}
	}
	errs := registry.Validate()
	delete(errs, "Name")
	for _, key := range registryErrorOrder {
		if message, ok := errs[key]; ok {
			writeJSON(w, http.StatusOK, registryTestResult{Message: message})
			return
		}
	}
	testRegistry(w, r, registry)
}

func testRegistry(w http.ResponseWriter, r *http.Request, registry registries.Registry) {
	message, err := registries.Test(r.Context(), registry)
	if err != nil {
		log.Printf("test registry %q: %v", registry.URL, err)
		writeJSON(w, http.StatusOK, registryTestResult{Message: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, registryTestResult{OK: true, Message: message})
}

func (h *Handlers) renderRegistryForm(w http.ResponseWriter, status int, registry, stored registries.Registry, errs map[string]string) {
	title := "Create registry"
	if registry.ID != 0 {
		title = "Edit registry"
	}
	h.render(w, status, "registries/upsert.html", page{
		Title:  title,
		Active: "registries",
		Data: registriesUpsertData{
			Registry:    registry,
			Types:       registries.Types,
			Errors:      errs,
			HasPassword: stored.Password != "",
			HasSecret:   stored.AWSSecretKey != "",
		},
	})
}

func registryFromForm(r *http.Request) registries.Registry {
	registry := registries.Registry{
		Name:         r.PostFormValue("name"),
		Type:         r.PostFormValue("type"),
		Visibility:   r.PostFormValue("visibility"),
		URL:          r.PostFormValue("url"),
		Username:     r.PostFormValue("username"),
		Password:     r.PostFormValue("password"),
		AWSRegion:    r.PostFormValue("aws_region"),
		AWSAccessKey: r.PostFormValue("aws_access_key"),
		AWSSecretKey: r.PostFormValue("aws_secret_key"),
	}
	registry.Normalize()
	return registry
}

func (h *Handlers) findRegistry(w http.ResponseWriter, r *http.Request) (registries.Registry, bool) {
	id, ok := registryID(w, r)
	if !ok {
		return registries.Registry{}, false
	}
	registry, err := h.registries.Get(id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return registries.Registry{}, false
	}
	if err != nil {
		serverError(w, "get registry", err)
		return registries.Registry{}, false
	}
	return registry, true
}

func registryID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return 0, false
	}
	return id, true
}
