package main

import (
	"embed"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path"
	"sync"
)

// version will be set at build time via -ldflags
var version = "dev"

type Config struct {
	Bind         string `toml:"bind"`
	Debug        bool   `toml:"debug"`
	MaxDimension int    `toml:"max_dimension"`
	MaxUploadMB  int    `toml:"max_upload_mb"`
	ServePath    string `toml:"serve_path"`
	UploadPath   string `toml:"upload_path"`
}

var config Config
var hashes = make(map[string]string)
var hashesMutex sync.RWMutex
var mimeTypeHandler MimeTypeHandler

//go:embed templates
var templatesFolder embed.FS

func main() {

	fmt.Printf("commit: %s\n", version)
	config = GenerateConfig()
	mimeTypeHandler = *newMimeTypeHandler()

	// Create the upload directory if it doesn't exist
	if _, err := os.Stat(config.UploadPath); os.IsNotExist(err) {
		fmt.Printf("Creating upload directory at %s\n", config.UploadPath)
		os.MkdirAll(config.UploadPath, os.ModePerm)
	}
	// Existing files become available for deduplication after the full scan is
	// merged under hashesMutex. Until then, uploads can create duplicates.
	go loadHashes(config.UploadPath)

	// Create a new HTTP router
	http.HandleFunc("/livez", livezHandler)
	http.HandleFunc("/readyz", readyzHandler)
	http.HandleFunc("/g/", galleryPageHandler)
	http.HandleFunc("/t/", serveThumbnailImageHandler)
	http.HandleFunc("/upload", uploadHandler)
	http.HandleFunc("/url", urlUploadHandler)
	http.HandleFunc(config.ServePath, serveImageHandler)
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		filePath := path.Join("templates", r.URL.Path)
		if r.URL.Path == "/" {
			filePath = "templates/index.html"
		}
		file, err := templatesFolder.Open(filePath)
		if err != nil {
			notfoundHandler(w)
			return
		}
		defer file.Close()

		// Without this, SVGs go out as text/plain and browsers won't render them in <img>
		if contentType := mime.TypeByExtension(path.Ext(filePath)); contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		io.Copy(w, file)
	})

	if config.Debug {
		fmt.Println("Debug mode is enabled")
	}

	fmt.Printf("Server is running on http://%s\n"+
		"Serving images at %s\n"+
		"Upload path is %s\n",

		config.Bind, config.ServePath, config.UploadPath)

	log.Fatal(http.ListenAndServe(config.Bind, nil))
}
