// Servicio de Cloud Run que carga en BigQuery los archivos de ancho fijo que llegan a Cloud Storage.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"cloud.google.com/go/bigquery"
	"cloud.google.com/go/storage"

	"github.com/facundogirardi/gcp-mainframe-ingest/internal/gcp"
	"github.com/facundogirardi/gcp-mainframe-ingest/internal/ingest"
	"github.com/facundogirardi/gcp-mainframe-ingest/internal/layout"
	"github.com/facundogirardi/gcp-mainframe-ingest/internal/server"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		// Cloud Logging reconoce "severity" y "message".
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			switch a.Key {
			case slog.LevelKey:
				a.Key = "severity"
			case slog.MessageKey:
				a.Key = "message"
			}
			return a
		},
	}))
	if err := run(log); err != nil {
		log.Error("fin con error", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	project := os.Getenv("GOOGLE_CLOUD_PROJECT")
	if project == "" {
		return errors.New("falta GOOGLE_CLOUD_PROJECT")
	}
	layoutsDir := envOr("LAYOUTS_DIR", "/layouts")
	layouts, err := layout.LoadDir(layoutsDir)
	if err != nil {
		return err
	}

	gcs, err := storage.NewClient(ctx)
	if err != nil {
		return err
	}
	defer gcs.Close()
	bq, err := bigquery.NewClient(ctx, project)
	if err != nil {
		return err
	}
	defer bq.Close()

	proc := &ingest.Processor{
		Store:   gcp.Storage{Client: gcs},
		Sink:    gcp.BigQuery{Client: bq},
		Layouts: layouts,
		Log:     log,
	}
	srv := &http.Server{
		Addr:              ":" + envOr("PORT", "8080"),
		Handler:           server.New(proc, log),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()

	log.Info("servicio iniciado", "addr", srv.Addr, "layouts", len(layouts))
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
