package nook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
)

// CreateAdmin makes the first login from the app's settings, before the server listens. NetBird otherwise lets
// whoever opens it first make themselves its owner.
func CreateAdmin(api http.Handler) error {
	var instance struct {
		SetupRequired bool `json:"setup_required"`
	}
	status, body := call(api, http.MethodGet, "/api/instance", nil)
	if status != http.StatusOK || json.Unmarshal(body, &instance) != nil {
		return fmt.Errorf("reading whether it's set up: %d %s", status, body)
	}
	if !instance.SetupRequired {
		return nil
	}
	email, password := os.Getenv("NETBIRD_ADMIN_EMAIL"), os.Getenv("NETBIRD_ADMIN_PASSWORD")
	if email == "" || password == "" {
		return fmt.Errorf("set NETBIRD_ADMIN_EMAIL and NETBIRD_ADMIN_PASSWORD")
	}
	owner, err := json.Marshal(map[string]string{"email": email, "password": password, "name": email})
	if err != nil {
		return err
	}
	if status, body := call(api, http.MethodPost, "/api/setup", owner); status != http.StatusOK {
		return fmt.Errorf("%d %s", status, bytes.TrimSpace(body))
	}
	return nil
}

func call(api http.Handler, method, path string, body []byte) (int, []byte) {
	response := httptest.NewRecorder()
	api.ServeHTTP(response, httptest.NewRequest(method, path, bytes.NewReader(body)))
	return response.Code, response.Body.Bytes()
}
