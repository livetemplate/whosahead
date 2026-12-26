package main

import (
	"fmt"
	"net/http"
	"os"
	"time"
)

const defaultHealthURL = "http://127.0.0.1:8080/api/health"

// healthcheck asks a running server whether it is healthy and returns the
// exit code. The container's health check runs it, because the image has no
// shell or curl.
func healthcheck(args []string) int {
	url := defaultHealthURL
	if len(args) > 0 {
		url = args[0]
	}
	if err := checkHealth(url); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func checkHealth(url string) error {
	client := http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the server answered %s", resp.Status)
	}
	return nil
}
