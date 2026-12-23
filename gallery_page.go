package main

import (
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

type galleryItem struct {
	Name    string
	URL     string
	IsVideo bool
}

// galleryPageHandler renders the uploads named in the URL: /g/abc.jpg,def.png
func galleryPageHandler(w http.ResponseWriter, r *http.Request) {
	var items []galleryItem
	for _, name := range strings.Split(strings.TrimPrefix(r.URL.Path, "/g/"), ",") {
		if name != filepath.Base(name) || validateImageName(name, config.UploadPath) != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(config.UploadPath, name)); err != nil {
			continue
		}
		items = append(items, galleryItem{
			Name:    name,
			URL:     config.ServePath + name,
			IsVideo: strings.HasPrefix(mimeTypeHandler.getContentType(name), "video/"),
		})
	}
	if len(items) == 0 {
		notfoundHandler(w)
		return
	}

	tmpl, err := template.ParseFS(templatesFolder, "templates/gallery.html")
	if err != nil {
		http.Error(w, "Error loading gallery", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	tmpl.Execute(w, items)
}
