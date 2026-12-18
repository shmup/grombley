package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"text/template"
)

func notfoundHandler(w http.ResponseWriter) {
	tmpl, err := template.ParseFS(templatesFolder, "templates/404.html")
	if err != nil {
		log.Fatal(err)
	}
	tmpl.Execute(w, nil)
}

func livezHandler(w http.ResponseWriter, req *http.Request) {
	_, verbose := req.URL.Query()["verbose"]
	if !verbose {
		fmt.Fprintf(w, "200")
		return
	}
	// Print extra info if verbose is present http://foo.bar:3000/livez?verbose
	fmt.Fprintf(w, "Server is running on http://%s\n", config.Bind)
	fmt.Fprintf(w, "Serving images at %s\n", config.ServePath)
	fmt.Fprintf(w, "Upload path is %s\n", config.UploadPath)
	hashesMutex.RLock()
	hashCount := len(hashes)
	hashesMutex.RUnlock()
	fmt.Fprintf(w, "%d image hashes in memory\n", hashCount)
}

func readyzHandler(w http.ResponseWriter, req *http.Request) {
	fmt.Fprintf(w, "200")
}

// Serve original image
func serveImageHandler(w http.ResponseWriter, r *http.Request) {
	imageName := filepath.Base(r.URL.Path)

	if err := validateImageName(imageName, config.UploadPath); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Construct the full path to the image file.
	imagePath := filepath.Join(config.UploadPath, imageName)

	// Open the image file.
	imageFile, err := os.Open(imagePath)
	if err != nil {
		// File doesn't exist - remove any stale hash entries
		if config.Debug {
			fmt.Printf("File %s not found, removing stale hash entries\n", imageName)
		}
		removeHashForFile(imageName)
		notfoundHandler(w)
		return
	}
	defer imageFile.Close()

	// Set the Content-Type header based on the file extension.
	contentType := mimeTypeHandler.getContentType(imageName)
	w.Header().Set("Content-Type", contentType)

	info, err := imageFile.Stat()
	if err != nil {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}

	// ServeContent handles Range requests, which Safari needs to play video.
	http.ServeContent(w, r, imageName, info.ModTime(), imageFile)
}

// maxUploadBytes returns the upload size limit in bytes, or 0 for no limit
func maxUploadBytes() int64 {
	if config.MaxUploadMB <= 0 {
		return 0
	}
	return int64(config.MaxUploadMB) << 20
}

func uploadTooLarge(w http.ResponseWriter) {
	http.Error(w, "File too large", http.StatusRequestEntityTooLarge)
}

func uploadHandler(w http.ResponseWriter, r *http.Request) {
	// The limit covers the whole request body, including multipart framing
	if limit := maxUploadBytes(); limit > 0 {
		r.Body = http.MaxBytesReader(w, r.Body, limit)
	}

	// Parse the multipart form data with a specified max memory limit (in bytes)
	if err := r.ParseMultipartForm(10 << 20); err != nil { // 10 MB max in-memory size
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			fmt.Printf("Upload rejected: body over %d bytes\n", maxBytesErr.Limit)
			uploadTooLarge(w)
			return
		}
	}

	// Get the uploaded file
	file, _, err := r.FormFile("file") // "file" should match the name attribute in your HTML form
	if err != nil {
		fmt.Println("Error retrieving the file:", err)
		http.Error(w, "Error retrieving the file", http.StatusBadRequest)
		return
	}
	defer file.Close()

	writeFileAndReturnURL(w, r, file)
}

func urlUploadHandler(w http.ResponseWriter, r *http.Request) {
	var requestBody map[string]string
	json.NewDecoder(r.Body).Decode(&requestBody)
	urlString := requestBody["url"]

	resp, err := http.Get(urlString)
	if err != nil {
		fmt.Printf("URL upload rejected: fetching %s failed: %v\n", urlString, err)
		return
	}
	defer resp.Body.Close()

	var body io.Reader = resp.Body
	if limit := maxUploadBytes(); limit > 0 {
		if resp.ContentLength > limit {
			fmt.Printf("URL upload rejected: Content-Length %d over %d bytes\n", resp.ContentLength, limit)
			uploadTooLarge(w)
			return
		}

		// Content-Length can be missing or wrong, so count what actually arrives
		data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil {
			fmt.Printf("URL upload rejected: downloading %s failed: %v\n", urlString, err)
			http.Error(w, "Error downloading the file", http.StatusBadGateway)
			return
		}
		if int64(len(data)) > limit {
			fmt.Printf("URL upload rejected: body over %d bytes\n", limit)
			uploadTooLarge(w)
			return
		}
		body = bytes.NewReader(data)
	}

	writeFileAndReturnURL(w, r, body)
}

func constructFileURL(r *http.Request, filename string) string {
	scheme := "http://"
	if r.TLS != nil {
		scheme = "https://"
	}
	return fmt.Sprintf("%s%s%s%s", scheme, r.Host, config.ServePath, filename)
}

func respondWithFileURL(w http.ResponseWriter, r *http.Request, url string) error {
	acceptHeader := r.Header.Get("Accept")
	switch acceptHeader {
	case "application/json":
		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(map[string]string{"url": url})
		if err != nil {
			http.Error(w, "Failed to encode JSON response", http.StatusInternalServerError)
			return err
		}
	default:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, err := w.Write([]byte(url + "\n"))
		if err != nil {
			http.Error(w, "Failed to write plain text response", http.StatusInternalServerError)
			return err
		}
	}
	return nil
}
