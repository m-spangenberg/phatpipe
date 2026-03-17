package downloader

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// This package manages file downloads.

// DownloadProgress tracks the download progress of a file, potentially in chunks.
type DownloadProgress struct {
	TotalSize   int64
	NumChunks   int
	ChunkBytes  []int64 // Atomic counters for each chunk
	ChunkSizes  []int64 // Fixed size of each chunk
	IsCompleted bool
}

// NewDownloadProgress creates a new tracker for a given total size and number of chunks.
func NewDownloadProgress(totalSize int64, numChunks int) *DownloadProgress {
	if numChunks <= 0 {
		numChunks = 1
	}
	dp := &DownloadProgress{
		TotalSize:  totalSize,
		NumChunks:  numChunks,
		ChunkBytes: make([]int64, numChunks),
		ChunkSizes: make([]int64, numChunks),
	}

	// Pre-calculate chunk sizes (same logic as in Downloader)
	if numChunks == 1 {
		dp.ChunkSizes[0] = totalSize
	} else {
		baseChunkSize := totalSize / int64(numChunks)
		for i := 0; i < numChunks; i++ {
			if i == numChunks-1 {
				dp.ChunkSizes[i] = totalSize - (int64(i) * baseChunkSize)
			} else {
				dp.ChunkSizes[i] = baseChunkSize
			}
		}
	}
	return dp
}

// ProgressWriter implements io.Writer to track bytes written for a specific chunk.
type ProgressWriter struct {
	io.Writer
	Tracker *DownloadProgress
	ChunkID int
}

func (pw *ProgressWriter) Write(p []byte) (n int, err error) {
	n, err = pw.Writer.Write(p)
	if n > 0 && pw.Tracker != nil {
		atomic.AddInt64(&pw.Tracker.ChunkBytes[pw.ChunkID], int64(n))
	}
	return
}

// SanitizePath ensures the destination path is safe and within the specified directory.
func SanitizePath(dir, filename string) (string, error) {
	// Clean both parts and join them.
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("invalid directory: %w", err)
	}

	// Prevent path traversal by cleaning the filename part.
	cleanFilename := filepath.Base(filename)
	if cleanFilename == "." || cleanFilename == "/" || cleanFilename == ".." {
		return "", errors.New("invalid filename")
	}

	destPath := filepath.Join(absDir, cleanFilename)

	// Double-check that resulting path is still inside the absolute dir.
	if !strings.HasPrefix(destPath, absDir) {
		return "", errors.New("potential path traversal detected")
	}

	return destPath, nil
}

// Downloads a file from the specified URL to the given destination path.
func DownloadFile(url string, dest string, progress *DownloadProgress) error {

	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer out.Close()

	pw := &ProgressWriter{Writer: out, Tracker: progress, ChunkID: 0}
	_, err = io.Copy(pw, resp.Body)
	if err != nil {
		return err
	}

	return nil
}

// Downloads a file in chunks by making multiple range requests to the server.
// Each chunk is downloaded in a separate goroutine, and the chunks are saved to temporary files.
func DownloadFileInChunks(url string, dest string, chunks int, progress *DownloadProgress) error {
	// retrieve file size from server
	resp, err := http.Head(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return err
	}

	size := resp.ContentLength
	if size <= 0 {
		return err
	}

	// calculate chunk size (already done in NewDownloadProgress, but we reuse the logic here)
	chunkSize := size / int64(chunks)
	if chunkSize <= 0 {
		chunkSize = size
	}

	// download each chunk in a separate goroutine
	var wg sync.WaitGroup
	errCh := make(chan error, chunks)

	for i := 0; i < chunks; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			start := int64(i) * chunkSize
			end := start + chunkSize - 1
			if i == chunks-1 {
				end = size - 1 // last chunk goes to end of file
			}

			req, err := http.NewRequest("GET", url, nil)
			if err != nil {
				errCh <- err
				return
			}
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))

			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				errCh <- err
				return
			}
			defer resp.Body.Close()

			partFile := fmt.Sprintf("%s.part%d", dest, i)
			out, err := os.Create(partFile)
			if err != nil {
				errCh <- err
				return
			}
			defer out.Close()

			pw := &ProgressWriter{Writer: out, Tracker: progress, ChunkID: i}
			_, err = io.Copy(pw, resp.Body)
			if err != nil {
				errCh <- err
				return
			}
		}(i)
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		if err != nil {
			return err
		}
	}

	return nil
}

// Merges the downloaded chunks into a single file in the correct order.
func MergeChunks(dest string, chunks int) error {
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer out.Close()

	for i := 0; i < chunks; i++ {
		partFile := fmt.Sprintf("%s.part%d", dest, i)
		in, err := os.Open(partFile)
		if err != nil {
			return err
		}
		defer in.Close()

		_, err = io.Copy(out, in)
		if err != nil {
			return err
		}

		os.Remove(partFile) // clean up part file after merging
	}

	return nil
}

// GetTotalSize retrieves the file size from the server.
func GetTotalSize(url string) (int64, error) {
	resp, err := http.Head(url)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("bad status: %s", resp.Status)
	}

	return resp.ContentLength, nil
}

// Displays download progress to the user for the current download operation.
func TrackProgress(ctx context.Context, progress *DownloadProgress) {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	startTime := time.Now()
	var lastTotalBytes int64

	fmt.Printf("Downloading file (size: %.2f MB)\n", float64(progress.TotalSize)/(1024*1024))

	// Create lines for initial display so we can overwrite them
	for i := 0; i < progress.NumChunks+2; i++ {
		fmt.Println()
	}

	for {
		select {
		case <-ctx.Done():
			progress.IsCompleted = true
			render(progress, startTime, lastTotalBytes)
			return
		case <-ticker.C:
			render(progress, startTime, lastTotalBytes)

			// Update lastTotalBytes for speed calculation in next tick
			var currentTotal int64
			for i := 0; i < progress.NumChunks; i++ {
				currentTotal += atomic.LoadInt64(&progress.ChunkBytes[i])
			}
			lastTotalBytes = currentTotal
		}
	}
}

func render(progress *DownloadProgress, startTime time.Time, lastTotalBytes int64) {
	numLines := progress.NumChunks + 2
	// Move cursor up to the start of the progress block
	fmt.Printf("\033[%dA", numLines)

	var currentTotal int64
	chunkPercents := make([]int, progress.NumChunks)
	for i := 0; i < progress.NumChunks; i++ {
		cb := atomic.LoadInt64(&progress.ChunkBytes[i])
		currentTotal += cb
		chunkPercents[i] = int(float64(cb) * 100 / float64(progress.ChunkSizes[i]))
		if chunkPercents[i] > 100 {
			chunkPercents[i] = 100
		}
	}

	totalPercent := int(float64(currentTotal) * 100 / float64(progress.TotalSize))
	if totalPercent > 100 {
		totalPercent = 100
	}

	// Line 1: Summary
	fmt.Printf("\r\033[KDownloading: %d chunks, %d%% complete.\n", progress.NumChunks, totalPercent)

	// Individual Chunk Bars
	for i := 0; i < progress.NumChunks; i++ {
		fmt.Printf("\r\033[K%s %3d%%\n", ShortProgressBar(chunkPercents[i]), chunkPercents[i])
	}

	// Footer: Speed and ETA
	elapsed := time.Since(startTime).Seconds()
	speed := float64(currentTotal) / elapsed
	remainingBytes := progress.TotalSize - currentTotal
	eta := TimeRemaining(remainingBytes, int64(speed))

	if progress.IsCompleted {
		fmt.Printf("\r\033[K%s 100%% complete | Total Time: %s           \n", ProgressBar(100), time.Since(startTime).Round(time.Second))
	} else {
		fmt.Printf("\r\033[KRemaining: %s | Speed: %.2f KB/s           \n", eta, speed/1024)
	}
}

// ShortProgressBar generates a compact visual progress bar.
func ShortProgressBar(percentage int) string {
	if percentage > 100 {
		percentage = 100
	}
	filled := percentage / 10 // 10 character wide bar
	if filled < 0 {
		filled = 0
	}
	return "[" + strings.Repeat("=", filled) + strings.Repeat(".", 10-filled) + "]"
}

// Gnerates a time remaining estimate based on the current download speed and remaining data size.
func TimeRemaining(remainingSize int64, speed int64) string {
	if speed <= 0 {
		return "Calculating..."
	}
	seconds := remainingSize / speed
	if seconds < 0 {
		return "0s"
	}
	if seconds > 3600 {
		return fmt.Sprintf("%dh %dm", seconds/3600, (seconds%3600)/60)
	}
	return fmt.Sprintf("%ds", seconds)
}

// Generates a visual progress bar based on the percentage of completion.
func ProgressBar(percentage int) string {
	if percentage > 100 {
		percentage = 100
	}
	filled := percentage / 2 // 50 character wide bar
	if filled < 0 {
		filled = 0
	}
	return "[" + strings.Repeat("=", filled) + strings.Repeat(" ", 50-filled) + "]"
}

func RetryDownload(url string, dest string, retries int, progress *DownloadProgress) error {
	var lastErr error
	for i := 0; i < retries; i++ {
		if i > 0 {
			fmt.Printf("\nRetry %d of %d...\n", i, retries)
			time.Sleep(2 * time.Second) // exponential backoff could be better
		}

		lastErr = DownloadFile(url, dest, progress)
		if lastErr == nil {
			return nil
		}
	}
	return fmt.Errorf("all %d retries failed: %w", retries, lastErr)
}

// Checks if the destination directory is valid and writable.
func ValidateDestination(dest string) bool {
	dest = strings.TrimSpace(dest)
	if dest == "" {
		return false
	}
	info, err := os.Stat(dest)
	if err != nil {
		// Directory doesn't exist, try creating it.
		err = os.MkdirAll(dest, 0755)
		if err != nil {
			return false
		}
		info, err = os.Stat(dest)
	}

	if err != nil || !info.IsDir() {
		return false
	}

	// Double-check writability with a temp file
	tempFile := filepath.Join(dest, ".write-test")
	f, err := os.Create(tempFile)
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(tempFile)

	return true
}

// GetFilenameFromURL extracts the filename from the URL path.
func GetFilenameFromURL(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "output"
	}

	// Remove schema
	u := rawURL
	if idx := strings.Index(u, "://"); idx != -1 {
		u = u[idx+3:]
	}

	// Remove query parameters or fragments
	if idx := strings.Index(u, "?"); idx != -1 {
		u = u[:idx]
	}
	if idx := strings.Index(u, "#"); idx != -1 {
		u = u[:idx]
	}

	// Handle trailing slash
	u = strings.TrimSuffix(u, "/")

	// Simple extraction from path
	parts := strings.Split(u, "/")
	if len(parts) <= 1 {
		return "output"
	}

	filename := parts[len(parts)-1]
	if filename == "" {
		return "output"
	}

	return filename
}

// Checks if URL is valid and server supports range requests for chunked downloading.
func CheckServerSupport(url string) bool {
	url = strings.TrimSpace(url)
	if url == "" {
		return false
	}
	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return false
	}
	resp, err := http.Head(url)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}

	if resp.Header.Get("Accept-Ranges") != "bytes" {
		return false
	}

	return true
}
