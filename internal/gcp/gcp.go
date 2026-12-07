// Package gcp implementa ingest.Store y ingest.Sink sobre Cloud Storage y BigQuery.
package gcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"cloud.google.com/go/bigquery"
	"cloud.google.com/go/storage"

	"github.com/facundogirardi/gcp-mainframe-ingest/internal/ingest"
)

// Storage implementa ingest.Store.
type Storage struct{ Client *storage.Client }

func (s Storage) Open(ctx context.Context, bucket, object string) (io.ReadCloser, error) {
	return s.Client.Bucket(bucket).Object(object).NewReader(ctx)
}

func (s Storage) Write(ctx context.Context, bucket, object string, data []byte) error {
	w := s.Client.Bucket(bucket).Object(object).NewWriter(ctx)
	w.ContentType = "text/tab-separated-values; charset=utf-8"
	if _, err := w.Write(data); err != nil {
		_ = w.Close()
		return err
	}
	return w.Close()
}

// Move copia y borra (Cloud Storage no tiene "rename" atómico en buckets planos).
func (s Storage) Move(ctx context.Context, bucket, src, dst string) error {
	b := s.Client.Bucket(bucket)
	if _, err := b.Object(dst).CopierFrom(b.Object(src)).Run(ctx); err != nil {
		return fmt.Errorf("copiar: %w", err)
	}
	if err := b.Object(src).Delete(ctx); err != nil && !errors.Is(err, storage.ErrObjectNotExist) {
		return fmt.Errorf("borrar origen: %w", err)
	}
	return nil
}

// BigQuery implementa ingest.Sink con streaming inserts.
type BigQuery struct{ Client *bigquery.Client }

type saver ingest.Record

// Save implementa bigquery.ValueSaver. El insertID permite que BigQuery deduplique reintentos.
func (r saver) Save() (map[string]bigquery.Value, string, error) {
	row := make(map[string]bigquery.Value, len(r.Row))
	for k, v := range r.Row {
		row[k] = v
	}
	return row, r.InsertID, nil
}

func (b BigQuery) Insert(ctx context.Context, table string, records []ingest.Record) error {
	ds, tbl, ok := strings.Cut(table, ".")
	if !ok {
		return fmt.Errorf("tabla %q: se esperaba dataset.tabla", table)
	}
	savers := make([]saver, len(records))
	for i, r := range records {
		savers[i] = saver(r)
	}
	return b.Client.Dataset(ds).Table(tbl).Inserter().Put(ctx, savers)
}
