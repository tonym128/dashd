package main

import (
	"net/http"
	"time"
)

func newHTTPClient() *http.Client { return &http.Client{Timeout: 15 * time.Second} }

// autostartValue is the command Windows runs at login.
func autostartValue(exe string) string { return `"` + exe + `"` }
