package downloader

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGetFilenameFromURL(t *testing.T) {
	tests := []struct {
		url      string
		expected string
	}{
		{"http://example.com/file.txt", "file.txt"},
		{"http://example.com/some/path/file.zip?query=1", "file.zip"},
		{"https://example.com/photo.jpg#top", "photo.jpg"},
		{"http://example.com/dir/", "dir"},
		{"http://example.com/", "output"},
		{"", "output"},
	}

	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			got := GetFilenameFromURL(tt.url)
			if got != tt.expected {
				t.Errorf("GetFilenameFromURL(%q) = %q; want %q", tt.url, got, tt.expected)
			}
		})
	}
}

func TestSanitizePath(t *testing.T) {
	tmpDir := t.TempDir()

	tests := []struct {
		dir      string
		filename string
		wantErr  bool
	}{
		{tmpDir, "valid.txt", false},
		{tmpDir, "../outside.txt", false},  // base name will be taken
		{tmpDir, "subdir/file.txt", false}, // base name will be taken
	}

	for _, tt := range tests {
		t.Run(tt.filename, func(t *testing.T) {
			res, err := SanitizePath(tt.dir, tt.filename)
			if (err != nil) != tt.wantErr {
				t.Errorf("SanitizePath(%q, %q) error = %v, wantErr %v", tt.dir, tt.filename, err, tt.wantErr)
				return
			}
			if err == nil {
				if !strings.HasPrefix(res, tt.dir) && !tt.wantErr {
					// On some OSes paths might be slightly different - we check abs clean
					absDir, _ := filepath.Abs(tt.dir)
					if !strings.HasPrefix(res, absDir) {
						t.Errorf("SanitizePath result %q not in %q", res, tt.dir)
					}
				}
			}
		})
	}
}

func TestValidateDestination(t *testing.T) {
	tmpDir := t.TempDir()

	t.Run("Valid Directory", func(t *testing.T) {
		if !ValidateDestination(tmpDir) {
			t.Error("Expected ValidateDestination to return true for valid temp dir")
		}
	})

	t.Run("New Directory Creation", func(t *testing.T) {
		newDir := filepath.Join(tmpDir, "new_dir")
		if !ValidateDestination(newDir) {
			t.Error("Expected ValidateDestination to create and return true for new dir")
		}
	})

	t.Run("Invalid Path", func(t *testing.T) {
		// Using a file as a directory
		filePath := filepath.Join(tmpDir, "file.txt")
		os.WriteFile(filePath, []byte("test"), 0644)
		if ValidateDestination(filePath) {
			t.Error("Expected ValidateDestination to return false for a file path")
		}
	})
}

func TestDownloadFile(t *testing.T) {
	// Setup mock server
	content := "hello world"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(content)))
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(content))
	}))
	defer server.Close()

	tmpDir := t.TempDir()
	dest := filepath.Join(tmpDir, "test_download.txt")

	err := DownloadFile(server.URL, dest)
	if err != nil {
		t.Fatalf("DownloadFile failed: %v", err)
	}

	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("Failed to read downloaded file: %v", err)
	}

	if string(data) != content {
		t.Errorf("File content mismatch: got %q, want %q", string(data), content)
	}
}

func TestDownloadFileInChunks(t *testing.T) {
	content := "this is a multi-part content for chunked download test"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "HEAD" {
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(content)))
			w.Header().Set("Accept-Ranges", "bytes")
			w.WriteHeader(http.StatusOK)
			return
		}

		rangeHeader := r.Header.Get("Range")
		if rangeHeader != "" {
			// Basic range parsing
			var start, end int
			fmt.Sscanf(rangeHeader, "bytes=%d-%d", &start, &end)
			if end >= len(content) {
				end = len(content) - 1
			}
			w.WriteHeader(http.StatusPartialContent)
			w.Write([]byte(content[start : end+1]))
			return
		}

		w.WriteHeader(http.StatusOK)
		w.Write([]byte(content))
	}))
	defer server.Close()

	tmpDir := t.TempDir()
	dest := filepath.Join(tmpDir, "chunked_output.txt")

	err := DownloadFileInChunks(server.URL, dest, 4)
	if err != nil {
		t.Fatalf("DownloadFileInChunks failed: %v", err)
	}

	err = MergeChunks(dest, 4)
	if err != nil {
		t.Fatalf("MergeChunks failed: %v", err)
	}

	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("Failed to read merged file: %v", err)
	}

	if string(data) != content {
		t.Errorf("Chunked download content mismatch: got %q, want %q", string(data), content)
	}
}

func TestTimeRemaining(t *testing.T) {
	tests := []struct {
		size     int64
		speed    int64
		expected string
	}{
		{6000, 100, "1m 0s"},
		{3661, 1, "61m 1s"},
		{100, 0, "Unknown"},
		{-10, 10, "0s"},
	}

	for _, tt := range tests {
		got := TimeRemaining(tt.size, tt.speed)
		if got != tt.expected {
			t.Errorf("TimeRemaining(%d, %d) = %q; want %q", tt.size, tt.speed, got, tt.expected)
		}
	}
}

func TestProgressBar(t *testing.T) {
	t.Run("0 percent", func(t *testing.T) {
		got := ProgressBar(0)
		if !strings.Contains(got, "[") || !strings.Contains(got, "]") || strings.Contains(got, "=") {
			t.Errorf("ProgressBar(0) invalid: %q", got)
		}
	})

	t.Run("100 percent", func(t *testing.T) {
		got := ProgressBar(100)
		if !strings.Contains(got, "==================================================") {
			t.Errorf("ProgressBar(100) invalid: %q", got)
		}
	})
}
