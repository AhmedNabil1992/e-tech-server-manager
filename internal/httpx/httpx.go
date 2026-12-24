// Package httpx holds the JSON helpers shared by the core's API and the node API.
package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"

	"servergate/internal/docker"
	"servergate/internal/nginx"
)

func WriteJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("write json: %v", err)
	}
}

func WriteErr(w http.ResponseWriter, code int, msg string) {
	WriteJSON(w, code, map[string]string{"error": msg})
}

// WriteFail maps an error to a response, passing nginx's own output through.
func WriteFail(w http.ResponseWriter, err error) {
	var te *nginx.TestError
	if errors.As(err, &te) {
		WriteJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "nginx rejected the configuration", "output": te.Output})
		return
	}
	var ae *docker.APIError
	if errors.As(err, &ae) && ae.Status >= 400 && ae.Status < 500 {
		WriteErr(w, ae.Status, ae.Message)
		return
	}
	WriteErr(w, http.StatusBadGateway, err.Error())
}

func ReadJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(v); err != nil {
		return errors.New("invalid JSON body")
	}
	return nil
}
