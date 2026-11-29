package handlers

import (
	"errors"
	"log"
	"mime"
	"net/http"
	"path/filepath"
	"strings"

	"aura/internal/containers"
)

const maxImageUpload = 20 << 30

type imagesIndexData struct {
	Images        []containers.Image
	DockerMissing bool
	Flash         string
	FlashType     string
}

var imageFlashes = map[string]string{
	"pulled":   "Image pulled.",
	"uploaded": "Image uploaded.",
	"tagged":   "Image tagged.",
	"removed":  "Image removed.",
	"invalid":  "Invalid image name, tag or file.",
	"failed":   "Image action failed. Check the server logs.",
}

func imageRef(name, tag string) string {
	name = strings.TrimSpace(name)
	tag = strings.TrimSpace(tag)
	if tag == "" {
		tag = "latest"
	}
	return name + ":" + tag
}

func (h *Handlers) ImagesIndex(w http.ResponseWriter, r *http.Request) {
	data := imagesIndexData{}
	list, err := containers.ListImages()
	if errors.Is(err, containers.ErrDockerMissing) {
		data.DockerMissing = true
	} else if err != nil {
		serverError(w, "list images", err)
		return
	}
	data.Images = list
	status := r.URL.Query().Get("status")
	data.Flash = imageFlashes[status]
	data.FlashType = "success"
	if status == "failed" || status == "invalid" {
		data.FlashType = "danger"
	}
	h.render(w, http.StatusOK, "images/index.html", page{
		Title:  "Images",
		Active: "images",
		Data:   data,
	})
}

func (h *Handlers) ImagesPull(w http.ResponseWriter, r *http.Request) {
	ref := imageRef(r.FormValue("name"), r.FormValue("tag"))
	if strings.TrimSpace(r.FormValue("name")) == "" || !containers.ValidImageRef(ref) {
		http.Redirect(w, r, "/images?status=invalid", http.StatusSeeOther)
		return
	}
	if err := containers.PullImage(ref); err != nil {
		log.Printf("pull image %s: %v", ref, err)
		http.Redirect(w, r, "/images?status=failed", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/images?status=pulled", http.StatusSeeOther)
}

func (h *Handlers) ImagesRepull(w http.ResponseWriter, r *http.Request) {
	ref := strings.TrimSpace(r.FormValue("ref"))
	if !containers.ValidImageRef(ref) {
		http.Redirect(w, r, "/images?status=invalid", http.StatusSeeOther)
		return
	}
	if err := containers.PullImage(ref); err != nil {
		log.Printf("pull image %s: %v", ref, err)
		http.Redirect(w, r, "/images?status=failed", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/images?status=pulled", http.StatusSeeOther)
}

func (h *Handlers) ImagesUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxImageUpload)
	reader, err := r.MultipartReader()
	if err != nil {
		http.Redirect(w, r, "/images?status=invalid", http.StatusSeeOther)
		return
	}
	for {
		part, err := reader.NextPart()
		if err != nil {
			http.Redirect(w, r, "/images?status=invalid", http.StatusSeeOther)
			return
		}
		if part.FormName() != "file" || part.FileName() == "" {
			continue
		}
		name := strings.ToLower(part.FileName())
		if !strings.HasSuffix(name, ".tar") && !strings.HasSuffix(name, ".tar.gz") && !strings.HasSuffix(name, ".tgz") {
			http.Redirect(w, r, "/images?status=invalid", http.StatusSeeOther)
			return
		}
		if _, err := containers.LoadImage(part); err != nil {
			log.Printf("upload image %s: %v", part.FileName(), err)
			http.Redirect(w, r, "/images?status=failed", http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, "/images?status=uploaded", http.StatusSeeOther)
		return
	}
}

func (h *Handlers) ImagesTag(w http.ResponseWriter, r *http.Request) {
	source := strings.TrimSpace(r.FormValue("ref"))
	target := imageRef(r.FormValue("name"), r.FormValue("tag"))
	if strings.TrimSpace(r.FormValue("name")) == "" || !containers.ValidImageRef(source) || !containers.ValidImageRef(target) {
		http.Redirect(w, r, "/images?status=invalid", http.StatusSeeOther)
		return
	}
	if err := containers.TagImage(source, target); err != nil {
		log.Printf("tag image %s as %s: %v", source, target, err)
		http.Redirect(w, r, "/images?status=failed", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/images?status=tagged", http.StatusSeeOther)
}

func (h *Handlers) ImagesExport(w http.ResponseWriter, r *http.Request) {
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if !containers.ValidImageRef(ref) {
		http.NotFound(w, r)
		return
	}
	cmd, err := containers.ExportImage(r.Context(), ref)
	if err != nil {
		serverError(w, "export image", err)
		return
	}
	base := strings.NewReplacer("/", "_", ":", "_", "@", "_").Replace(ref)
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(base) + ".tar"}))
	cmd.Stdout = w
	if err := cmd.Run(); err != nil {
		log.Printf("export image %s: %v", ref, err)
	}
}

func (h *Handlers) ImagesRemove(w http.ResponseWriter, r *http.Request) {
	ref := strings.TrimSpace(r.FormValue("ref"))
	if !containers.ValidImageRef(ref) {
		http.Redirect(w, r, "/images?status=invalid", http.StatusSeeOther)
		return
	}
	if err := containers.RemoveImage(ref); err != nil {
		log.Printf("remove image %s: %v", ref, err)
		http.Redirect(w, r, "/images?status=failed", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/images?status=removed", http.StatusSeeOther)
}
