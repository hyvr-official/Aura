package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"

	"aura/internal/compose"
	"aura/internal/containers"
	"aura/internal/modules"
	"aura/internal/repositories"
	"aura/internal/system"
	"aura/internal/webhooks"
)

const webhookBodyLimit = 25 << 20

type webhookRow struct {
	Webhook   webhooks.Webhook
	TaskCount int
	LastRun   webhooks.Run
	HasRun    bool
}

type webhooksIndexData struct {
	Webhooks  []webhookRow
	Flash     string
	FlashType string
	Form      webhooks.Webhook
	Errors    map[string]string
	EditID    int64
	FormOpen  bool
}

type webhookTaskRow struct {
	Step           int
	Task           webhooks.Task
	RepositoryName string
	Missing        bool
}

type webhookComposeOption struct {
	ID      int64
	Name    string
	Folders []compose.Folder
}

type webhooksShowData struct {
	Webhook       webhooks.Webhook
	URL           string
	Tasks         []webhookTaskRow
	Runs          []webhooks.Run
	Types         []webhooks.TaskType
	States        []webhooks.StateOption
	ComposeStates []webhooks.StateOption
	Composes      []webhookComposeOption
	Repositories  []repositories.Repository
	Containers    []containers.Container
	Images        []string
	DockerMissing bool
	DockerError   string
	Flash         string
	FlashType     string
	NameForm      string
	NameErrors    map[string]string
	NameOpen      bool
	TaskForm      webhooks.Task
	TaskErrors    map[string]string
	TaskOpen      bool
}

var webhookFlashes = map[string]string{
	"created":           "Webhook created.",
	"updated":           "Webhook updated.",
	"deleted":           "Webhook deleted.",
	"token_regenerated": "Webhook URL regenerated. Update it wherever the old URL was used.",
	"task_created":      "Task added.",
	"task_updated":      "Task updated.",
	"task_deleted":      "Task deleted.",
}

func (h *Handlers) WebhooksIndex(w http.ResponseWriter, r *http.Request) {
	h.renderWebhooksIndex(w, http.StatusOK, webhooksIndexData{
		Flash:     webhookFlashes[r.URL.Query().Get("status")],
		FlashType: "success",
	})
}

func (h *Handlers) WebhooksStore(w http.ResponseWriter, r *http.Request) {
	wh := webhooks.Webhook{Name: r.PostFormValue("name")}
	wh.Normalize()
	if errs := wh.Validate(); len(errs) > 0 {
		h.renderWebhooksIndex(w, http.StatusUnprocessableEntity, webhooksIndexData{Form: wh, Errors: errs, FormOpen: true})
		return
	}
	if err := h.webhooks.Create(&wh); err != nil {
		serverError(w, "create webhook", err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/webhooks/%d?status=created", wh.ID), http.StatusSeeOther)
}

func (h *Handlers) WebhooksShow(w http.ResponseWriter, r *http.Request) {
	wh, ok := h.findWebhook(w, r)
	if !ok {
		return
	}
	h.renderWebhookShow(w, r, http.StatusOK, wh, webhooksShowData{
		Flash:     webhookFlashes[r.URL.Query().Get("status")],
		FlashType: "success",
	})
}

func (h *Handlers) WebhooksUpdate(w http.ResponseWriter, r *http.Request) {
	existing, ok := h.findWebhook(w, r)
	if !ok {
		return
	}
	wh := webhooks.Webhook{ID: existing.ID, Name: r.PostFormValue("name")}
	wh.Normalize()
	fromShow := r.PostFormValue("return") == "show"
	if errs := wh.Validate(); len(errs) > 0 {
		if fromShow {
			h.renderWebhookShow(w, r, http.StatusUnprocessableEntity, existing, webhooksShowData{NameForm: wh.Name, NameErrors: errs, NameOpen: true})
			return
		}
		h.renderWebhooksIndex(w, http.StatusUnprocessableEntity, webhooksIndexData{Form: wh, Errors: errs, EditID: wh.ID, FormOpen: true})
		return
	}
	err := h.webhooks.UpdateName(wh.ID, wh.Name)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, "update webhook", err)
		return
	}
	if fromShow {
		http.Redirect(w, r, fmt.Sprintf("/webhooks/%d?status=updated", wh.ID), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/webhooks?status=updated", http.StatusSeeOther)
}

func (h *Handlers) WebhooksDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	err := h.webhooks.Delete(id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, "delete webhook", err)
		return
	}
	http.Redirect(w, r, "/webhooks?status=deleted", http.StatusSeeOther)
}

func (h *Handlers) WebhooksRegenerate(w http.ResponseWriter, r *http.Request) {
	wh, ok := h.findWebhook(w, r)
	if !ok {
		return
	}
	if err := h.webhooks.RegenerateToken(wh.ID); err != nil {
		serverError(w, "regenerate webhook token", err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/webhooks/%d?status=token_regenerated", wh.ID), http.StatusSeeOther)
}

func (h *Handlers) WebhookTasksStore(w http.ResponseWriter, r *http.Request) {
	wh, ok := h.findWebhook(w, r)
	if !ok {
		return
	}
	t := webhookTaskFromForm(r, r.PostFormValue("type"))
	t.WebhookID = wh.ID
	if errs := h.validateWebhookTask(t); len(errs) > 0 {
		h.renderWebhookShow(w, r, http.StatusUnprocessableEntity, wh, webhooksShowData{TaskForm: t, TaskErrors: errs, TaskOpen: true})
		return
	}
	if err := h.webhooks.CreateTask(&t); err != nil {
		serverError(w, "create webhook task", err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/webhooks/%d?status=task_created", wh.ID), http.StatusSeeOther)
}

func (h *Handlers) WebhookTasksUpdate(w http.ResponseWriter, r *http.Request) {
	wh, existing, ok := h.findWebhookTask(w, r)
	if !ok {
		return
	}
	t := webhookTaskFromForm(r, existing.Type)
	t.ID, t.WebhookID = existing.ID, wh.ID
	if errs := h.validateWebhookTask(t); len(errs) > 0 {
		h.renderWebhookShow(w, r, http.StatusUnprocessableEntity, wh, webhooksShowData{TaskForm: t, TaskErrors: errs, TaskOpen: true})
		return
	}
	err := h.webhooks.UpdateTask(&t)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, "update webhook task", err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/webhooks/%d?status=task_updated", wh.ID), http.StatusSeeOther)
}

func (h *Handlers) WebhookTasksDelete(w http.ResponseWriter, r *http.Request) {
	wh, t, ok := h.findWebhookTask(w, r)
	if !ok {
		return
	}
	err := h.webhooks.DeleteTask(wh.ID, t.ID)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, "delete webhook task", err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/webhooks/%d?status=task_deleted", wh.ID), http.StatusSeeOther)
}

func (h *Handlers) WebhookTasksOrder(w http.ResponseWriter, r *http.Request) {
	wh, ok := h.findWebhook(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Invalid request."})
		return
	}
	values := r.PostForm["ids[]"]
	ids := make([]int64, 0, len(values))
	for _, v := range values {
		id, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil || id <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "Invalid task order."})
			return
		}
		ids = append(ids, id)
	}
	if err := h.webhooks.ReorderTasks(wh.ID, ids); err != nil {
		log.Printf("reorder webhook %d tasks: %v", wh.ID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "Could not save the task order."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Handlers) WebhookReceive(w http.ResponseWriter, r *http.Request) {
	wh, err := h.webhooks.GetByToken(r.PathValue("token"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]any{"status": "error", "message": "Webhook not found."})
		return
	}
	if err != nil {
		log.Printf("webhook: find by token: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"status": "error", "message": "Internal server error."})
		return
	}
	io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, webhookBodyLimit))
	_, position, err := h.hookRunner.Enqueue(wh, remoteHost(r))
	if err != nil {
		log.Printf("webhook %q: enqueue: %v", wh.Name, err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"status": "error", "message": "Internal server error."})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "success", "queue": position})
}

func remoteHost(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func (h *Handlers) webhookURL(token string) string {
	return "https://" + net.JoinHostPort(system.PublicIP(), h.cfg.WebhookPort) + "/hooks/" + token
}

func (h *Handlers) validateWebhookTask(t webhooks.Task) map[string]string {
	errs := t.Validate()
	if t.IsPull() {
		if _, ok := errs["RepositoryID"]; !ok {
			if _, err := h.repos.Get(t.RepositoryID); err != nil {
				errs["RepositoryID"] = "Select a valid repository."
			}
		}
	}
	if t.IsCompose() {
		if _, ok := errs["ComposeID"]; !ok {
			p, err := h.compose.Get(t.ComposeID)
			if err != nil {
				errs["ComposeID"] = "Select a valid compose."
			} else if _, ok := errs["ComposeFolder"]; !ok {
				if root, rerr := h.composeRoot(p); rerr == nil {
					if _, found := compose.FindFolder(root, t.ComposeFolder); !found {
						errs["ComposeFolder"] = "Select a valid compose file."
					}
				}
			}
		}
	}
	return errs
}

func webhookTaskFromForm(r *http.Request, typ string) webhooks.Task {
	repoID, _ := strconv.ParseInt(strings.TrimSpace(r.PostFormValue("repository_id")), 10, 64)
	composeID, _ := strconv.ParseInt(strings.TrimSpace(r.PostFormValue("compose_id")), 10, 64)
	t := webhooks.Task{
		Type:          typ,
		ComposeID:     composeID,
		ComposeFolder: r.PostFormValue("compose_folder"),
		Commands:      r.PostFormValue("commands"),
		RepositoryID:  repoID,
		Container:     r.PostFormValue("container"),
		State:         r.PostFormValue("state"),
		Image:         r.PostFormValue("image"),
	}
	t.Normalize()
	return t
}

func (h *Handlers) renderWebhooksIndex(w http.ResponseWriter, status int, data webhooksIndexData) {
	list, err := h.webhooks.List()
	if err != nil {
		serverError(w, "list webhooks", err)
		return
	}
	counts, err := h.webhooks.CountTasks()
	if err != nil {
		serverError(w, "count webhook tasks", err)
		return
	}
	lastRuns, err := h.webhooks.LastRuns()
	if err != nil {
		serverError(w, "list last webhook runs", err)
		return
	}
	data.Webhooks = make([]webhookRow, 0, len(list))
	for _, wh := range list {
		run, hasRun := lastRuns[wh.ID]
		data.Webhooks = append(data.Webhooks, webhookRow{Webhook: wh, TaskCount: counts[wh.ID], LastRun: run, HasRun: hasRun})
	}
	h.render(w, status, "webhooks/index.html", page{
		Title:  "Webhooks",
		Active: "webhooks",
		Data:   data,
	})
}

func (h *Handlers) renderWebhookShow(w http.ResponseWriter, r *http.Request, status int, wh webhooks.Webhook, data webhooksShowData) {
	tasks, err := h.webhooks.ListTasks(wh.ID)
	if err != nil {
		serverError(w, "list webhook tasks", err)
		return
	}
	runs, err := h.webhooks.ListRuns(wh.ID)
	if err != nil {
		serverError(w, "list webhook runs", err)
		return
	}
	repoList, err := h.repos.List()
	if err != nil {
		serverError(w, "list repositories", err)
		return
	}
	var containerList []containers.Container
	err = containers.ErrDockerMissing
	if modules.DockerEnabled() {
		containerList, err = containers.List()
		switch {
		case errors.Is(err, containers.ErrDockerMissing):
			data.DockerMissing = true
		case err != nil:
			log.Printf("webhook %d: list containers: %v", wh.ID, err)
			data.DockerError = err.Error()
		}
	}
	composeList, err2 := h.compose.List()
	if err2 != nil {
		serverError(w, "list compose", err2)
		return
	}
	composeOptions := make([]webhookComposeOption, 0, len(composeList))
	composeIDs := make(map[int64]bool, len(composeList))
	for _, p := range composeList {
		composeIDs[p.ID] = true
		option := webhookComposeOption{ID: p.ID, Name: p.Name}
		if root, rerr := h.composeRoot(p); rerr == nil {
			if folders, serr := compose.ScanFolders(root); serr == nil {
				for _, f := range folders {
					if f.IsCompose() {
						option.Folders = append(option.Folders, f)
					}
				}
			}
		}
		composeOptions = append(composeOptions, option)
	}
	repoNames := make(map[int64]string, len(repoList))
	for _, repo := range repoList {
		repoNames[repo.ID] = repo.Name
	}
	containerNames := make(map[string]bool, len(containerList))
	for _, c := range containerList {
		containerNames[c.Name] = true
	}
	data.Tasks = make([]webhookTaskRow, 0, len(tasks))
	for i, t := range tasks {
		row := webhookTaskRow{Step: i + 1, Task: t}
		switch t.Type {
		case webhooks.TypePull:
			name, found := repoNames[t.RepositoryID]
			row.RepositoryName, row.Missing = name, !found
		case webhooks.TypeCompose:
			row.Missing = !composeIDs[t.ComposeID]
		case webhooks.TypeContainer, webhooks.TypeRedeploy:
			row.Missing = err == nil && !containerNames[t.Container]
		}
		data.Tasks = append(data.Tasks, row)
	}
	if data.NameForm == "" {
		data.NameForm = wh.Name
	}
	data.Webhook = wh
	data.Runs = runs
	data.URL = h.webhookURL(wh.Token)
	data.Types = webhooks.Types()
	data.States = webhooks.States()
	data.ComposeStates = webhooks.ComposeStates()
	data.Composes = composeOptions
	data.Repositories = repoList
	data.Containers = containerList
	if err == nil {
		data.Images = webhookImageRefs()
	}
	h.render(w, status, "webhooks/show.html", page{
		Title:  wh.Name,
		Active: "webhooks",
		Data:   data,
	})
}

func webhookImageRefs() []string {
	list, err := containers.ListImages()
	if err != nil {
		log.Printf("webhook: list images: %v", err)
		return nil
	}
	seen := map[string]bool{}
	refs := make([]string, 0, len(list))
	for _, img := range list {
		if !img.Tagged() || seen[img.Ref()] {
			continue
		}
		seen[img.Ref()] = true
		refs = append(refs, img.Ref())
	}
	return refs
}

func (h *Handlers) findWebhook(w http.ResponseWriter, r *http.Request) (webhooks.Webhook, bool) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return webhooks.Webhook{}, false
	}
	wh, err := h.webhooks.Get(id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return webhooks.Webhook{}, false
	}
	if err != nil {
		serverError(w, "get webhook", err)
		return webhooks.Webhook{}, false
	}
	return wh, true
}

func (h *Handlers) findWebhookTask(w http.ResponseWriter, r *http.Request) (webhooks.Webhook, webhooks.Task, bool) {
	wh, ok := h.findWebhook(w, r)
	if !ok {
		return wh, webhooks.Task{}, false
	}
	id, ok := pathID(w, r, "task")
	if !ok {
		return wh, webhooks.Task{}, false
	}
	t, err := h.webhooks.GetTask(wh.ID, id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return wh, t, false
	}
	if err != nil {
		serverError(w, "get webhook task", err)
		return wh, t, false
	}
	return wh, t, true
}

func pathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return 0, false
	}
	return id, true
}
