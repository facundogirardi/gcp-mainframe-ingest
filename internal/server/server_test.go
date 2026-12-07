package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/facundogirardi/gcp-mainframe-ingest/internal/ingest"
)

type fakeProc struct{ err error }

func (f fakeProc) Process(_ context.Context, _, object string) (ingest.Result, error) {
	return ingest.Result{Object: object, Loaded: 10}, f.err
}

func TestEventos(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	evento := `{"bucket":"b","name":"incoming/movimientos/M.txt"}`
	tests := []struct {
		name string
		err  error
		body string
		want int
	}{
		{"ok", nil, evento, http.StatusOK},
		{"ignorado", ingest.ErrIgnored{Object: "x"}, evento, http.StatusNoContent},
		{"permanente", fmt.Errorf("%w: layout", ingest.ErrPermanent), evento, http.StatusOK},
		{"transitorio", errors.New("timeout"), evento, http.StatusInternalServerError},
		{"payload inválido", nil, `{"bucket":""}`, http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/", strings.NewReader(tt.body))
			req.Header.Set("Ce-Type", "google.cloud.storage.object.v1.finalized")
			req.Header.Set("Ce-Id", "123")
			rec := httptest.NewRecorder()
			New(fakeProc{tt.err}, quiet).ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Errorf("status = %d, quería %d", rec.Code, tt.want)
			}
		})
	}
}
