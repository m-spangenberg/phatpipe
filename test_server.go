package main

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"time"
)

// startTestServer starts a simple HTTP server that supports Range requests.
// It serves a 10MB dummy file at /testdata.
func startTestServer(port int) {
	// Create a 10MB dummy byte slice
	const size = 10 * 1024 * 1024
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i % 256)
	}

	http.HandleFunc("/testdata", func(w http.ResponseWriter, r *http.Request) {
		log.Printf("Received %s request for %s from %s", r.Method, r.URL.Path, r.RemoteAddr)
		if rangeHeader := r.Header.Get("Range"); rangeHeader != "" {
			log.Printf("Range: %s", rangeHeader)
		}

		// Use http.ServeContent to handle Range requests automatically
		// It supports HEAD, GET with Range, and handles Content-Length, Accept-Ranges: bytes.
		http.ServeContent(w, r, "testdata.bin", time.Now(), bytes.NewReader(data))
	})

	addr := fmt.Sprintf(":%d", port)
	log.Printf("Starting test server on %s", addr)
	log.Printf("Test URL: http://localhost%s/testdata", addr)
	log.Fatal(http.ListenAndServe(addr, nil))
}
