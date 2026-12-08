package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"

	"aura/internal/compose"
	"aura/internal/repositories"
)

type composeRow struct {
	Compose           compose.Compose
	Repository        repositories.Repository
	RepositoryMissing bool
}

type composeIndexData struct {
	List  []composeRow
	Flash string
}

type composeShowData struct {
	Compose           compose.Compose
	Repository        repositories.Repository
	RepositoryMissing bool
	State             repositories.FolderState
	Info              repositories.Info
	InfoError         string
	Dir               string
	DirReady          bool
	Folders           []compose.Folder
	FoldersError      string
	DockerStatus      string
	DefaultDeploy     string
	DefaultDown       string
	Flash             string
	FlashType         string
}

type composeUpsertData struct {
	Compose      compose.Compose
	Repositories []repositories.Repository
	Errors       map[string]string
}

var composeFlashes = map[string]string{
	"created":        "Compose created.",
	"updated":        "Compose updated.",
	"deleted":        "Compose deleted. The files on disk and running containers were not removed.",
	"pulled":         "Latest changes pulled.",
	"deployed":       "Deployment finished.",
	"stopped":        "Compose is down.",
	"settings_saved": "Settings saved.",
	"failed":         "Operation failed. See the output below.",
	"busy":           "Another operation is already running for this compose.",
	"invalid_folder": "Select a valid folder.",
	"not_repository": "This compose is not linked to a cloned repository.",
}

var composeFlashTypes = map[string]string{
	"failed":         "danger",
	"busy":           "warning",
	"invalid_folder": "danger",
	"not_repository": "danger",
}

func (h *Handlers) ComposeIndex(w http.ResponseWriter, r *http.Request) {
	list, err := h.compose.List()
	if err != nil {
		serverError(w, "list compose", err)
		return
	}
	repoList, err := h.repos.List()
	if err != nil {
		serverError(w, "list repositories", err)
		return
	}
	repoByID := make(map[int64]repositories.Repository, len(repoList))
	for _, repo := range repoList {
		repoByID[repo.ID] = repo
	}
	rows := make([]composeRow, 0, len(list))
	for _, p := range list {
		row := composeRow{Compose: p}
		if p.IsRepository() {
			repo, ok := repoByID[p.RepositoryID]
			row.Repository = repo
			row.RepositoryMissing = !ok
		}
		rows = append(rows, row)
	}
	h.render(w, http.StatusOK, "compose/index.html", page{
		Title:  "Compose",
		Active: "compose",
		Data:   composeIndexData{List: rows, Flash: composeFlashes[r.URL.Query().Get("status")]},
	})
}

func (h *Handlers) ComposeShow(w http.ResponseWriter, r *http.Request) {
	p, ok := h.findCompose(w, r)
	if !ok {
		return
	}
	status := r.URL.Query().Get("status")
	data := composeShowData{
		Compose:       p,
		Flash:         composeFlashes[status],
		FlashType:     composeFlashTypes[status],
		DefaultDeploy: compose.DefaultDeployCommands,
		DefaultDown:   compose.DefaultDownCommands,
	}
	if data.FlashType == "" {
		data.FlashType = "success"
	}
	dir, repo, missing, err := h.composeDir(p)
	if err != nil {
		serverError(w, "get compose repository", err)
		return
	}
	data.Dir, data.Repository, data.RepositoryMissing = dir, repo, missing
	if p.IsRepository() && !missing {
		data.State = repositories.State(repo.Path)
		if data.State.IsRepo() {
			info, err := repositories.ReadInfo(repo)
			if err != nil {
				data.InfoError = err.Error()
			}
			data.Info = info
		}
	}
	data.DirReady = dir != "" && (p.IsFolder() || data.State.IsRepo())
	if data.DirReady {
		folders, err := compose.ScanFolders(dir)
		if err != nil {
			data.FoldersError = err.Error()
		}
		data.Folders = folders
		if len(folders) == 1 {
			data.DockerStatus = h.docker.Status(p, folders[0])
		}
	}
	h.render(w, http.StatusOK, "compose/show.html", page{
		Title:  p.Name,
		Active: "compose",
		Data:   data,
	})
}

func (h *Handlers) ComposeCreate(w http.ResponseWriter, r *http.Request) {
	h.renderComposeForm(w, http.StatusOK, compose.Compose{Type: compose.TypeFolder}, nil)
}

func (h *Handlers) ComposeStore(w http.ResponseWriter, r *http.Request) {
	p := composeFromForm(r, r.PostFormValue("type"))
	errs := h.validateCompose(p)
	if len(errs) > 0 {
		h.renderComposeForm(w, http.StatusUnprocessableEntity, p, errs)
		return
	}
	if err := h.compose.Create(&p); err != nil {
		serverError(w, "create compose", err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/compose/%d?status=created", p.ID), http.StatusSeeOther)
}

func (h *Handlers) ComposeEdit(w http.ResponseWriter, r *http.Request) {
	p, ok := h.findCompose(w, r)
	if !ok {
		return
	}
	h.renderComposeForm(w, http.StatusOK, p, nil)
}

func (h *Handlers) ComposeUpdate(w http.ResponseWriter, r *http.Request) {
	existing, ok := h.findCompose(w, r)
	if !ok {
		return
	}
	p := composeFromForm(r, existing.Type)
	p.ID = existing.ID
	if errs := h.validateCompose(p); len(errs) > 0 {
		h.renderComposeForm(w, http.StatusUnprocessableEntity, p, errs)
		return
	}
	err := h.compose.Update(&p)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, "update compose", err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/compose/%d?status=updated", p.ID), http.StatusSeeOther)
}

func (h *Handlers) ComposePull(w http.ResponseWriter, r *http.Request) {
	p, ok := h.findCompose(w, r)
	if !ok {
		return
	}
	target := fmt.Sprintf("/compose/%d", p.ID)
	if !p.IsRepository() {
		http.Redirect(w, r, target+"?status=not_repository", http.StatusSeeOther)
		return
	}
	repo, err := h.repos.Get(p.RepositoryID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !repositories.State(repo.Path).IsRepo()) {
		http.Redirect(w, r, target+"?status=not_repository", http.StatusSeeOther)
		return
	}
	if err != nil {
		serverError(w, "get compose repository", err)
		return
	}
	output, err := h.git.Pull(repo)
	if errors.Is(err, repositories.ErrBusy) {
		http.Redirect(w, r, target+"?status=busy", http.StatusSeeOther)
		return
	}
	if serr := h.repos.SaveAction(repo.ID, repositories.ActionPull, output); serr != nil {
		log.Printf("save repository action %q: %v", repo.Name, serr)
	}
	if serr := h.compose.SaveAction(p.ID, compose.ActionPull, "", output); serr != nil {
		log.Printf("save compose action %q: %v", p.Name, serr)
	}
	if err != nil {
		log.Printf("compose %q pull: %v", p.Name, err)
		http.Redirect(w, r, target+"?status=failed", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, target+"?status=pulled", http.StatusSeeOther)
}

func (h *Handlers) ComposeSettings(w http.ResponseWriter, r *http.Request) {
	p, ok := h.findCompose(w, r)
	if !ok {
		return
	}
	deploy := strings.TrimSpace(strings.ReplaceAll(r.PostFormValue("deploy_commands"), "\r\n", "\n"))
	down := strings.TrimSpace(strings.ReplaceAll(r.PostFormValue("down_commands"), "\r\n", "\n"))
	if deploy == compose.DefaultDeployCommands {
		deploy = ""
	}
	if down == compose.DefaultDownCommands {
		down = ""
	}
	err := h.compose.UpdateCommands(p.ID, deploy, down)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, "update compose deploy and down commands", err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/compose/%d?status=settings_saved", p.ID), http.StatusSeeOther)
}

func (h *Handlers) ComposeDeploy(w http.ResponseWriter, r *http.Request) {
	h.composeAction(w, r, compose.ActionDeploy, "deployed", h.docker.Deploy)
}

func (h *Handlers) ComposeDown(w http.ResponseWriter, r *http.Request) {
	h.composeAction(w, r, compose.ActionDown, "stopped", h.docker.Down)
}

func (h *Handlers) ComposeDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := composeID(w, r)
	if !ok {
		return
	}
	err := h.compose.Delete(id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		serverError(w, "delete compose", err)
		return
	}
	http.Redirect(w, r, "/compose?status=deleted", http.StatusSeeOther)
}

func (h *Handlers) composeAction(w http.ResponseWriter, r *http.Request, action, okStatus string, fn func(compose.Compose, compose.Folder) (string, error)) {
	p, ok := h.findCompose(w, r)
	if !ok {
		return
	}
	target := fmt.Sprintf("/compose/%d", p.ID)
	folder, found, err := h.composeFolder(p, strings.TrimSpace(r.PostFormValue("folder")))
	if err != nil {
		serverError(w, "get compose folder", err)
		return
	}
	if !found {
		http.Redirect(w, r, target+"?status=invalid_folder", http.StatusSeeOther)
		return
	}
	output, err := fn(p, folder)
	if errors.Is(err, compose.ErrBusy) {
		http.Redirect(w, r, target+"?status=busy", http.StatusSeeOther)
		return
	}
	if serr := h.compose.SaveAction(p.ID, action, folder.Rel, output); serr != nil {
		log.Printf("save compose action %q: %v", p.Name, serr)
	}
	if err != nil {
		log.Printf("compose %q %s %s: %v", p.Name, action, folder.Rel, err)
		http.Redirect(w, r, target+"?status=failed", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, target+"?status="+okStatus, http.StatusSeeOther)
}

func (h *Handlers) composeFolder(p compose.Compose, rel string) (compose.Folder, bool, error) {
	if rel == "" {
		return compose.Folder{}, false, nil
	}
	dir, _, missing, err := h.composeDir(p)
	if err != nil {
		return compose.Folder{}, false, err
	}
	if missing || dir == "" {
		return compose.Folder{}, false, nil
	}
	folder, found := compose.FindFolder(dir, rel)
	return folder, found, nil
}

func (h *Handlers) composeRoot(p compose.Compose) (string, error) {
	dir, _, missing, err := h.composeDir(p)
	if err != nil {
		return "", err
	}
	if missing || dir == "" {
		return "", errors.New("compose folder is unavailable")
	}
	return dir, nil
}

func (h *Handlers) composeDir(p compose.Compose) (string, repositories.Repository, bool, error) {
	if p.IsFolder() {
		return p.Path, repositories.Repository{}, false, nil
	}
	repo, err := h.repos.Get(p.RepositoryID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", repositories.Repository{}, true, nil
	}
	if err != nil {
		return "", repositories.Repository{}, false, err
	}
	return repo.Path, repo, false, nil
}

func (h *Handlers) validateCompose(p compose.Compose) map[string]string {
	errs := p.Validate()
	if p.IsFolder() {
		if _, ok := errs["Path"]; !ok {
			info, err := os.Stat(p.Path)
			if err != nil {
				errs["Path"] = "This folder does not exist."
			} else if !info.IsDir() {
				errs["Path"] = "This path is a file, not a folder."
			}
		}
	}
	if p.IsRepository() {
		if _, ok := errs["RepositoryID"]; !ok {
			if _, err := h.repos.Get(p.RepositoryID); err != nil {
				errs["RepositoryID"] = "Select a valid repository."
			}
		}
	}
	return errs
}

func (h *Handlers) renderComposeForm(w http.ResponseWriter, status int, p compose.Compose, errs map[string]string) {
	repoList, err := h.repos.List()
	if err != nil {
		serverError(w, "list repositories", err)
		return
	}
	title := "Create compose"
	if p.ID != 0 {
		title = "Edit compose"
	}
	h.render(w, status, "compose/upsert.html", page{
		Title:  title,
		Active: "compose",
		Data:   composeUpsertData{Compose: p, Repositories: repoList, Errors: errs},
	})
}

func composeFromForm(r *http.Request, typ string) compose.Compose {
	repoID, _ := strconv.ParseInt(strings.TrimSpace(r.PostFormValue("repository_id")), 10, 64)
	p := compose.Compose{
		Name:         r.PostFormValue("name"),
		Type:         typ,
		Path:         r.PostFormValue("path"),
		RepositoryID: repoID,
	}
	p.Normalize()
	return p
}

func (h *Handlers) findCompose(w http.ResponseWriter, r *http.Request) (compose.Compose, bool) {
	id, ok := composeID(w, r)
	if !ok {
		return compose.Compose{}, false
	}
	p, err := h.compose.Get(id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return compose.Compose{}, false
	}
	if err != nil {
		serverError(w, "get compose", err)
		return compose.Compose{}, false
	}
	return p, true
}

func composeID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return 0, false
	}
	return id, true
}
