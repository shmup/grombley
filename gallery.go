package main

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/image/draw"
)

var errImageTooLarge = errors.New("image dimensions over limit")

type MimeTypeHandler struct {
	mimeToExt map[string]string
	extToMime map[string]string
}

var supportedMimeTypes = map[string]string{
	"image/jpeg":      "jpg",
	"image/png":       "png",
	"image/gif":       "gif",
	"video/mp4":       "mp4",
	"video/webm":      "webm",
	"video/quicktime": "mov",
}

func newMimeTypeHandler() *MimeTypeHandler {
	mimeToExt := supportedMimeTypes

	extToMime := make(map[string]string, len(mimeToExt))
	for mime, ext := range mimeToExt {
		extToMime["."+ext] = mime
		if mime == "image/jpeg" {
			extToMime[".jpeg"] = mime
		}
	}

	return &MimeTypeHandler{
		mimeToExt: mimeToExt,
		extToMime: extToMime,
	}
}

func (m *MimeTypeHandler) detectContentType(file io.Reader) (string, io.Reader, error) {
	buffer := make([]byte, 512)
	n, err := file.Read(buffer)
	if err != nil && err != io.EOF {
		return "", nil, err
	}

	if isTIFF(buffer[:n]) {
		return detectDNG(buffer[:n], file)
	}

	contentType := http.DetectContentType(buffer[:n])
	// http.DetectContentType doesn't recognize QuickTime's "qt  " ftyp brand.
	if contentType == "application/octet-stream" && n >= 12 && string(buffer[4:12]) == "ftypqt  " {
		contentType = "video/quicktime"
	}
	combinedReader := io.MultiReader(bytes.NewReader(buffer[:n]), file)

	if isHEIC(buffer[:n]) {
		return ".heic", combinedReader, nil
	}

	ext, ok := m.mimeToExt[contentType]
	if !ok {
		return "", nil, fmt.Errorf("unsupported type: %s", contentType)
	}

	return "." + ext, combinedReader, nil
}

func (m *MimeTypeHandler) getContentType(filename string) string {
	ext := filepath.Ext(filename)
	if mime, ok := m.extToMime[ext]; ok {
		return mime
	}
	return "application/octet-stream"
}

func randfilename(length int, extension string) string {
	letterRunes := []rune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
	randomRunes := make([]rune, length)
	seed := rand.NewSource(time.Now().UnixNano())
	rand := rand.New(seed)
	for index := range randomRunes {
		randomRunes[index] = letterRunes[rand.Intn(len(letterRunes))]
	}
	return string(randomRunes) + extension
}

func writeFileAndReturnURL(w http.ResponseWriter, r *http.Request, file io.Reader) error {
	// Buffer the entire file in memory so we can hash it and still use it
	fileData, err := io.ReadAll(file)
	if err != nil {
		return err
	}

	// Compute hash from buffered data
	hash, err := computeFileHash(bytes.NewReader(fileData))
	if err != nil {
		return err
	}
	value, exists := imageHashExists(hash)

	if exists {
		// Verify the file actually exists on disk
		filePath := filepath.Join(config.UploadPath, value)
		if _, err := os.Stat(filePath); err == nil {
			// File exists, return existing URL
			if config.Debug {
				fmt.Printf("Hash %s exists: %s\n", hash, value)
			}
			fileURL := constructFileURL(r, value)
			return respondWithFileURL(w, r, fileURL)
		} else {
			// File was deleted, remove stale hash and proceed with upload
			if config.Debug {
				fmt.Printf("Hash %s exists but file %s is missing, removing stale hash\n", hash, value)
			}
			removeHash(hash)
		}
	}

	if config.Debug {
		fmt.Printf("Hash %s does not exist\n", hash)
	}
	ext, fileReader, err := mimeTypeHandler.detectContentType(bytes.NewReader(fileData))
	if err != nil {
		fmt.Printf("Upload rejected: %v, starts with %q\n", err, fileData[:min(len(fileData), 16)])
		http.Error(w, "Unsupported file type", http.StatusBadRequest)
		return err
	}

	// Browsers other than Safari can't show HEIC, so only the JPEG is stored
	if ext == ".heic" {
		fileReader, err = convertHEICToJPEG(fileReader)
		if err != nil {
			fmt.Printf("Upload rejected: HEIC conversion failed: %v\n", err)
			http.Error(w, "Error converting HEIC file", http.StatusBadRequest)
			return err
		}
		ext = ".jpg"
	}

	// Only the embedded JPEG preview is kept; the raw data isn't decoded
	if ext == ".dng" {
		fileReader, err = extractDNGPreview(fileReader)
		if err != nil {
			fmt.Printf("Upload rejected: DNG preview extraction failed: %v\n", err)
			http.Error(w, "Error reading DNG file", http.StatusBadRequest)
			return err
		}
		ext = ".jpg"
	}

	genfilename := randfilename(6, ext)
	filepath := filepath.Join(config.UploadPath, genfilename)

	if err := processAndSaveImage(filepath, fileReader, ext); err != nil {
		fmt.Printf("Upload rejected: %v\n", err)
		if errors.Is(err, errImageTooLarge) {
			http.Error(w, "Image dimensions too large", http.StatusRequestEntityTooLarge)
			return err
		}
		http.Error(w, "Error processing file", http.StatusInternalServerError)
		return err
	}

	// Add hash to map (thread-safe)
	hashesMutex.Lock()
	hashes[hash] = genfilename
	hashesMutex.Unlock()

	fileURL := constructFileURL(r, genfilename)
	return respondWithFileURL(w, r, fileURL)
}

const uploadTempPrefix = ".upload-"

func createAndCopyFile(filename string, src io.Reader) error {
	// Publish only complete files so the startup scan cannot hash partial uploads.
	newFile, err := os.CreateTemp(filepath.Dir(filename), uploadTempPrefix)
	if err != nil {
		return fmt.Errorf("error creating the file: %w", err)
	}
	defer os.Remove(newFile.Name())
	defer newFile.Close()

	if _, err = io.Copy(newFile, src); err != nil {
		return fmt.Errorf("error copying file data: %w", err)
	}
	if err := newFile.Chmod(0644); err != nil {
		return fmt.Errorf("error setting file permissions: %w", err)
	}
	if err := newFile.Close(); err != nil {
		return fmt.Errorf("error closing the file: %w", err)
	}
	if err := os.Rename(newFile.Name(), filename); err != nil {
		return fmt.Errorf("error publishing the file: %w", err)
	}
	return nil
}

func processAndSaveImage(filepath string, src io.Reader, ext string) error {
	if config.MaxDimension > 0 && (ext == ".jpg" || ext == ".png" || ext == ".gif") {
		data, err := io.ReadAll(src)
		if err != nil {
			return fmt.Errorf("error reading image: %w", err)
		}
		data, err = fitToMaxDimension(data, ext, config.MaxDimension)
		if err != nil {
			return err
		}
		src = bytes.NewReader(data)
	}

	// For GIF files, just save as-is (animated GIFs shouldn't be re-encoded)
	// WebM metadata isn't stripped.
	if ext == ".gif" || ext == ".webm" {
		return createAndCopyFile(filepath, src)
	}

	if ext == ".mp4" || ext == ".mov" {
		data, err := io.ReadAll(src)
		if err != nil {
			return fmt.Errorf("error reading video: %w", err)
		}
		if err := stripVideoMetadata(data); err != nil {
			return fmt.Errorf("error processing video: %w", err)
		}
		return createAndCopyFile(filepath, bytes.NewReader(data))
	}

	// Strip EXIF and metadata:
	data, err := stripExifButKeepOrientationFromReader(src)
	if err != nil {
		return fmt.Errorf("error processing image: %w", err)
	}

	// Write the processed image
	return createAndCopyFile(filepath, bytes.NewReader(data))
}

// fitToMaxDimension downscales a JPEG or PNG whose longest side is over
// maxDim and returns data unchanged otherwise. GIFs over the limit are
// rejected because resizing would drop their animation.
func fitToMaxDimension(data []byte, ext string, maxDim int) ([]byte, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("error reading image dimensions: %w", err)
	}

	longest := max(cfg.Width, cfg.Height)
	if longest <= maxDim {
		return data, nil
	}
	if ext == ".gif" {
		if config.Debug {
			fmt.Printf("GIF rejected: %dx%d over max dimension %d\n", cfg.Width, cfg.Height, maxDim)
		}
		return nil, errImageTooLarge
	}

	// Decoding drops EXIF, so carry the orientation over to the new image
	orientation := getImageOrientation(data)

	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("error decoding image: %w", err)
	}

	newW := max(1, (cfg.Width*maxDim+longest/2)/longest)
	newH := max(1, (cfg.Height*maxDim+longest/2)/longest)
	if config.Debug {
		fmt.Printf("Resizing %dx%d to %dx%d\n", cfg.Width, cfg.Height, newW, newH)
	}
	dst := image.NewRGBA(image.Rect(0, 0, newW, newH))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)

	var buf bytes.Buffer
	if format == "png" {
		err = png.Encode(&buf, dst)
	} else {
		err = jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 90})
	}
	if err != nil {
		return nil, fmt.Errorf("error encoding resized image: %w", err)
	}

	return addOrientationTag(buf.Bytes(), orientation)
}

// validateImageName checks for path traversal, empty names, and allowed extensions
func validateImageName(imageName string, uploadPath string) error {
	if imageName == "" || imageName == "." || imageName == ".." {
		return fmt.Errorf("invalid file name")
	}

	if strings.HasPrefix(imageName, ".") {
		return fmt.Errorf("invalid file name")
	}

	imagePath := filepath.Join(uploadPath, imageName)
	absImagePath, err := filepath.Abs(imagePath)
	absUploadPath, err2 := filepath.Abs(uploadPath)
	if err != nil || err2 != nil || !strings.HasPrefix(absImagePath, absUploadPath) {
		return fmt.Errorf("invalid file path")
	}

	ext := strings.ToLower(filepath.Ext(imageName))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".gif", ".mp4", ".webm", ".mov":
		return nil
	default:
		return fmt.Errorf("unsupported file type")
	}
}
