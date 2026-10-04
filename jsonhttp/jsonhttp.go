// Package jsonhttp has the JSON-over-HTTP helpers shared by the agent, the
// injector, and the model client.
package jsonhttp

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

func Write(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// Do sends req and decodes the JSON reply into out, which may be nil. A reply
// that isn't 2xx becomes an error carrying the start of its body.
func Do(req *http.Request, out any) error {
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%s %s: %s: %s", req.Method, req.URL.Path, resp.Status, strings.TrimSpace(string(msg)))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
