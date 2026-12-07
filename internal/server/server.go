// Package server recibe los eventos de Cloud Storage que envía Eventarc (CloudEvents en modo binario).
package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/facundogirardi/gcp-mainframe-ingest/internal/ingest"
)

// Processor es lo que el servidor necesita del paquete ingest.
type Processor interface {
	Process(ctx context.Context, bucket, object string) (ingest.Result, error)
}

// storageObjectData es el payload de google.cloud.storage.object.v1.finalized.
type storageObjectData struct {
	Bucket string `json:"bucket"`
	Name   string `json:"name"`
}

// New arma el router.
//
// Códigos de respuesta y su efecto en Eventarc:
//   - 2xx: evento consumido (incluye objetos ignorados y errores permanentes, que ya se movieron a failed/)
//   - 5xx: error transitorio, Eventarc reintenta con backoff
func New(p Processor, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /", func(w http.ResponseWriter, r *http.Request) {
		ceType := r.Header.Get("Ce-Type")
		var data storageObjectData
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&data); err != nil || data.Bucket == "" || data.Name == "" {
			log.Warn("evento inválido", "ce_type", ceType, "err", err)
			http.Error(w, "evento inválido", http.StatusBadRequest)
			return
		}
		log := log.With("ce_id", r.Header.Get("Ce-Id"), "bucket", data.Bucket, "object", data.Name)

		res, err := p.Process(r.Context(), data.Bucket, data.Name)
		var ignored ingest.ErrIgnored
		switch {
		case errors.As(err, &ignored):
			w.WriteHeader(http.StatusNoContent)
		case errors.Is(err, ingest.ErrPermanent):
			log.Error("error permanente", "err", err)
			w.WriteHeader(http.StatusOK)
		case err != nil:
			log.Error("error transitorio, se reintentará", "err", err)
			http.Error(w, "error transitorio", http.StatusInternalServerError)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(res)
		}
	})
	return mux
}
