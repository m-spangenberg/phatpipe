package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/m-spangenberg/phatpipe/downloader"
)

// This is the main entry point for the PhatPipe application.

type Config struct {
	Chunks      int
	Retries     int
	URL         string
	DownloadDir string
	Filename    string
	ServeMode   bool
	ServePort   int
}

func main() {

	// Parse command-line arguments
	var config Config
	flag.IntVar(&config.Chunks, "chunks", 4, "Number of chunks to download")
	flag.IntVar(&config.Retries, "retries", 3, "Number of retries for failed downloads")
	flag.StringVar(&config.URL, "url", "", "URL of the file to download")
	flag.StringVar(&config.DownloadDir, "dir", "./", "Directory to save the downloaded file")
	flag.StringVar(&config.Filename, "filename", "", "Name of the downloaded file (defaults to filename in URL)")
	flag.BoolVar(&config.ServeMode, "serve", false, "Start a test server with range support")
	flag.IntVar(&config.ServePort, "port", 8080, "Port for the test server")
	flag.Parse()

	// Handle Test Server Mode
	if config.ServeMode {
		startTestServer(config.ServePort)
		return
	}

	// Basic Argument Validation
	if config.URL == "" {
		fmt.Println("Error: URL is required. Use -url flag.")
		flag.Usage()
		os.Exit(1)
	}

	// Default filename from URL if not provided
	if config.Filename == "" {
		config.Filename = downloader.GetFilenameFromURL(config.URL)
	}

	// Security Check & Path Setup
	destPath, err := downloader.SanitizePath(config.DownloadDir, config.Filename)
	if err != nil {
		fmt.Printf("Security Error: Invalid path or potential traversal: %v\n", err)
		os.Exit(1)
	}

	if !downloader.ValidateDestination(config.DownloadDir) {
		fmt.Printf("Error: Cannot write to destination directory: %s\n", config.DownloadDir)
		os.Exit(1)
	}

	// Metadata Extraction
	totalSize, err := downloader.GetTotalSize(config.URL)
	if err != nil {
		fmt.Printf("Error: Unable to retrieve file size: %v\n", err)
		os.Exit(1)
	}

	// Set up Progress Tracking
	isRangeSupported := downloader.CheckServerSupport(config.URL)
	numChunks := 1
	if isRangeSupported {
		numChunks = config.Chunks
	}
	progress := downloader.NewDownloadProgress(totalSize, numChunks)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go downloader.TrackProgress(ctx, progress)

	// Download Execution
	start := time.Now()
	if isRangeSupported {
		fmt.Printf("\nRange support detected. Downloading in %d chunks...\n", config.Chunks)
		err = downloader.DownloadFileInChunks(config.URL, destPath, config.Chunks, progress)
		if err != nil {
			fmt.Printf("\nChunked download unsuccessful: %v. Attempting retry...\n", err)
			err = downloader.RetryDownload(config.URL, destPath, config.Retries, progress)
		} else {
			err = downloader.MergeChunks(destPath, config.Chunks)
		}
	} else {
		fmt.Println("\nServer does not support range requests. Using single download.")
		err = downloader.DownloadFile(config.URL, destPath, progress)
		if err != nil {
			err = downloader.RetryDownload(config.URL, destPath, config.Retries, progress)
		}
	}

	// Finalization
	cancel()                           // Stop progress tracker before printing conclusion
	time.Sleep(100 * time.Millisecond) // Give time for last progress refresh

	if err != nil {
		fmt.Printf("\n\nDownload failed: %v\n", err)
		os.Exit(1)
	}

	elapsed := time.Since(start).Round(time.Millisecond)
	fmt.Printf("\n\nDownload completed in %s. Saved to %s\n", elapsed, destPath)
}
