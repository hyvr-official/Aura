package handlers

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"

	"aura/internal/files"
)

type filesIndexData struct {
	Path      string
	Parent    string
	Crumbs    []files.Crumb
	Entries   []files.Entry
	Open      string
	Flash     string
	FlashType string
}

type fileContentResponse struct {
	OK      bool   `json:"ok"`
	Path    string `json:"path"`
	Name    string `json:"name"`
	Content string `json:"content"`
	Mode    string `json:"mode"`
	Size    string `json:"size"`
}

type fileBrowseCrumb struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type fileBrowseEntry struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	IsDir  bool   `json:"isDir"`
	IsLink bool   `json:"isLink"`
	Size   string `json:"size"`
}

type fileBrowseResponse struct {
	OK      bool              `json:"ok"`
	Path    string            `json:"path"`
	Parent  string            `json:"parent"`
	Crumbs  []fileBrowseCrumb `json:"crumbs"`
	Entries []fileBrowseEntry `json:"entries"`
}

type fileErrorResponse struct {
	OK    bool   `json:"ok"`
	Path  string `json:"path,omitempty"`
	Error string `json:"error,omitempty"`
}

var fileFlashes = map[string]string{
	"created":  "Created successfully.",
	"renamed":  "Renamed successfully.",
	"copied":   "Copied successfully.",
	"moved":    "Moved successfully.",
	"intoself": "A folder cannot be copied or moved into itself.",
	"deleted":  "Deleted successfully.",
	"exists":   "A file or folder with that name already exists.",
	"invalid":  "Invalid name. Names cannot be empty, \".\", \"..\" or contain \"/\".",
	"notext":   "This file is not a text file and cannot be edited.",
	"toolarge": "This file is too large to edit (limit 2 MB).",
	"notfound": "The file or folder was not found.",
	"denied":   "Permission denied.",
	"isroot":   "The root folder cannot be renamed or deleted.",
	"failed":   "The action failed. Check the server logs.",
}

var fileSuccessFlashes = map[string]bool{
	"created": true,
	"renamed": true,
	"copied":  true,
	"moved":   true,
	"deleted": true,
}

func (h *Handlers) FilesIndex(w http.ResponseWriter, r *http.Request) {
	requested, err := h.files.Resolve(r.URL.Query().Get("path"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	p, info, err := h.files.Stat(requested)
	if err != nil {
		if h.files.IsRoot(requested) {
			serverError(w, "stat files root", err)
			return
		}
		h.fileRedirect(w, r, h.files.Root(), fileErrorStatus(err))
		return
	}
	if !info.IsDir() {
		http.Redirect(w, r, fileOpenURL(p), http.StatusSeeOther)
		return
	}
	data := filesIndexData{
		Path:   p,
		Parent: h.files.Parent(p),
		Crumbs: h.files.Breadcrumbs(p),
	}
	if open := r.URL.Query().Get("open"); open != "" {
		if resolved, err := h.files.Resolve(open); err == nil {
			data.Open = resolved
		}
	}
	entries, err := h.files.List(p)
	status := r.URL.Query().Get("status")
	if err != nil {
		log.Printf("list files %s: %v", p, err)
		status = fileErrorStatus(err)
	}
	data.Entries = entries
	data.Flash = fileFlashes[status]
	data.FlashType = "danger"
	if fileSuccessFlashes[status] {
		data.FlashType = "success"
	}
	h.render(w, http.StatusOK, "files/index.html", page{
		Title:  "File Manager",
		Active: "files",
		Data:   data,
	})
}

func (h *Handlers) FilesContent(w http.ResponseWriter, r *http.Request) {
	p, info, err := h.files.Stat(r.URL.Query().Get("path"))
	if err == nil && info.IsDir() {
		err = files.ErrNotFile
	}
	var content string
	if err == nil {
		content, err = h.files.Read(p)
	}
	if err != nil {
		writeFileError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, fileContentResponse{
		OK:      true,
		Path:    p,
		Name:    filepath.Base(p),
		Content: content,
		Mode:    info.Mode().String(),
		Size:    files.FormatSize(info.Size()),
	})
}

func (h *Handlers) FilesBrowse(w http.ResponseWriter, r *http.Request) {
	dir, err := h.files.Resolve(r.URL.Query().Get("path"))
	if err != nil {
		dir = h.files.Root()
	}
	for !h.files.IsRoot(dir) {
		if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
			break
		}
		dir = filepath.Dir(dir)
	}
	entries, err := h.files.List(dir)
	if err != nil {
		log.Printf("browse %s: %v", dir, err)
		writeFileError(w, err)
		return
	}
	onlyDirs := r.URL.Query().Get("type") == "dir"
	response := fileBrowseResponse{
		OK:      true,
		Path:    dir,
		Parent:  h.files.Parent(dir),
		Crumbs:  []fileBrowseCrumb{},
		Entries: []fileBrowseEntry{},
	}
	for _, crumb := range h.files.Breadcrumbs(dir) {
		response.Crumbs = append(response.Crumbs, fileBrowseCrumb{Name: crumb.Name, Path: crumb.Path})
	}
	for _, entry := range entries {
		if onlyDirs && !entry.IsDir {
			continue
		}
		response.Entries = append(response.Entries, fileBrowseEntry{
			Name:   entry.Name,
			Path:   entry.Path,
			IsDir:  entry.IsDir,
			IsLink: entry.IsLink,
			Size:   files.FormatSize(entry.Size),
		})
	}
	writeJSON(w, http.StatusOK, response)
}

func (h *Handlers) FilesDownload(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	f, info, err := h.files.Open(p)
	if errors.Is(err, files.ErrOutsideRoot) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		log.Printf("download %s: %v", p, err)
		h.fileRedirect(w, r, filepath.Dir(p), fileErrorStatus(err))
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": info.Name()}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

func (h *Handlers) FilesDownloadZip(w http.ResponseWriter, r *http.Request) {
	p, info, err := h.files.Stat(r.URL.Query().Get("path"))
	if err == nil && !info.IsDir() {
		err = files.ErrNotDir
	}
	if errors.Is(err, files.ErrOutsideRoot) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		log.Printf("download zip %s: %v", p, err)
		h.fileRedirect(w, r, filepath.Dir(r.URL.Query().Get("path")), fileErrorStatus(err))
		return
	}
	name := info.Name()
	if h.files.IsRoot(p) {
		name = "root"
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + ".zip"}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if err := h.files.Zip(p, w); err != nil {
		log.Printf("zip %s: %v", p, err)
	}
}

func (h *Handlers) FilesCopy(w http.ResponseWriter, r *http.Request) {
	h.fileTransfer(w, r, h.files.Copy, "copy", "copied")
}

func (h *Handlers) FilesMove(w http.ResponseWriter, r *http.Request) {
	h.fileTransfer(w, r, h.files.Move, "move", "moved")
}

func (h *Handlers) fileTransfer(w http.ResponseWriter, r *http.Request, action func(src, dest string) (string, error), verb, status string) {
	p := r.PostFormValue("path")
	dest := r.PostFormValue("dest")
	target, err := action(p, dest)
	if err != nil {
		log.Printf("%s %s to %s: %v", verb, p, dest, err)
		if wantsJSON(r) {
			writeFileError(w, err)
			return
		}
		h.fileRedirect(w, r, filepath.Dir(p), fileErrorStatus(err))
		return
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, fileErrorResponse{OK: true, Path: target})
		return
	}
	h.fileRedirect(w, r, filepath.Dir(p), status)
}

func (h *Handlers) FilesCreate(w http.ResponseWriter, r *http.Request) {
	dir := r.PostFormValue("dir")
	name := r.PostFormValue("name")
	var target string
	var err error
	if r.PostFormValue("type") == "folder" {
		target, err = h.files.CreateDir(dir, name)
	} else {
		target, err = h.files.CreateFile(dir, name)
		if err == nil && !wantsJSON(r) {
			http.Redirect(w, r, fileOpenURL(target)+"&status=created", http.StatusSeeOther)
			return
		}
	}
	if err != nil {
		log.Printf("create %s in %s: %v", name, dir, err)
		if wantsJSON(r) {
			writeFileError(w, err)
			return
		}
		h.fileRedirect(w, r, dir, fileErrorStatus(err))
		return
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, fileErrorResponse{OK: true, Path: target})
		return
	}
	h.fileRedirect(w, r, dir, "created")
}

func (h *Handlers) FilesRename(w http.ResponseWriter, r *http.Request) {
	p := r.PostFormValue("path")
	name := r.PostFormValue("name")
	target, err := h.files.Rename(p, name)
	if err != nil {
		log.Printf("rename %s to %s: %v", p, name, err)
		if wantsJSON(r) {
			writeFileError(w, err)
			return
		}
		h.fileRedirect(w, r, filepath.Dir(p), fileErrorStatus(err))
		return
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, fileErrorResponse{OK: true, Path: target})
		return
	}
	h.fileRedirect(w, r, filepath.Dir(target), "renamed")
}

func (h *Handlers) FilesDelete(w http.ResponseWriter, r *http.Request) {
	p := r.PostFormValue("path")
	if err := h.files.Delete(p); err != nil {
		log.Printf("delete %s: %v", p, err)
		if wantsJSON(r) {
			writeFileError(w, err)
			return
		}
		h.fileRedirect(w, r, filepath.Dir(p), fileErrorStatus(err))
		return
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, fileErrorResponse{OK: true})
		return
	}
	h.fileRedirect(w, r, filepath.Dir(p), "deleted")
}

func wantsJSON(r *http.Request) bool {
	return r.Header.Get("X-Requested-With") == "XMLHttpRequest"
}

func (h *Handlers) FilesSave(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, files.MaxEditSize*4)
	p := r.PostFormValue("path")
	if err := h.files.Write(p, r.PostFormValue("content")); err != nil {
		log.Printf("save %s: %v", p, err)
		writeFileError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, fileErrorResponse{OK: true})
}

func (h *Handlers) fileRedirect(w http.ResponseWriter, r *http.Request, dir, status string) {
	resolved, err := h.files.Resolve(dir)
	if err != nil {
		resolved = h.files.Root()
	}
	values := url.Values{"path": {resolved}}
	if status != "" {
		values.Set("status", status)
	}
	http.Redirect(w, r, "/files?"+values.Encode(), http.StatusSeeOther)
}

func fileOpenURL(p string) string {
	return "/files?" + url.Values{"path": {filepath.Dir(p)}, "open": {p}}.Encode()
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(data); err != nil {
		log.Printf("write json: %v", err)
	}
}

func writeFileError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, files.ErrOutsideRoot), errors.Is(err, fs.ErrNotExist):
		status = http.StatusNotFound
	case errors.Is(err, fs.ErrPermission):
		status = http.StatusForbidden
	case errors.Is(err, files.ErrTooLarge), errors.Is(err, files.ErrNotFile), errors.Is(err, files.ErrNotText), errors.Is(err, files.ErrIntoSelf):
		status = http.StatusUnprocessableEntity
	}
	writeJSON(w, status, fileErrorResponse{OK: false, Error: fileFlashes[fileErrorStatus(err)]})
}

func fileErrorStatus(err error) string {
	switch {
	case errors.Is(err, files.ErrExists):
		return "exists"
	case errors.Is(err, files.ErrInvalidName):
		return "invalid"
	case errors.Is(err, files.ErrNotText), errors.Is(err, files.ErrNotFile):
		return "notext"
	case errors.Is(err, files.ErrTooLarge):
		return "toolarge"
	case errors.Is(err, files.ErrIsRoot):
		return "isroot"
	case errors.Is(err, files.ErrIntoSelf):
		return "intoself"
	case errors.Is(err, files.ErrOutsideRoot), errors.Is(err, fs.ErrNotExist):
		return "notfound"
	case errors.Is(err, fs.ErrPermission):
		return "denied"
	default:
		return "failed"
	}
}
