package ingest

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/facundogirardi/gcp-mainframe-ingest/internal/layout"
)

type memStore struct {
	files map[string][]byte
}

func (m *memStore) Open(_ context.Context, _, object string) (io.ReadCloser, error) {
	b, ok := m.files[object]
	if !ok {
		return nil, errors.New("no existe")
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (m *memStore) Write(_ context.Context, _, object string, data []byte) error {
	m.files[object] = append([]byte{}, data...)
	return nil
}

func (m *memStore) Move(_ context.Context, _, src, dst string) error {
	b, ok := m.files[src]
	if !ok {
		return errors.New("no existe")
	}
	m.files[dst] = b
	delete(m.files, src)
	return nil
}

type memSink struct {
	batches [][]Record
	err     error
}

func (m *memSink) Insert(_ context.Context, _ string, recs []Record) error {
	if m.err != nil {
		return m.err
	}
	m.batches = append(m.batches, append([]Record{}, recs...))
	return nil
}

func procesador(t *testing.T, store *memStore, sink *memSink) *Processor {
	t.Helper()
	ls, err := layout.LoadDir("../../layouts")
	if err != nil {
		t.Fatal(err)
	}
	return &Processor{
		Store: store, Sink: sink, Layouts: ls, BatchSize: 2,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC) },
	}
}

var archivo = reg("0000000001", "20261130", "0000000010000", "0001-", "WEB ") +
	reg("0000000002", "20261130", "0000000020000", "00002", "ATM ") +
	reg("          ", "20261130", "0000000030000", "00003", "POS ") + // sin cuenta: rechazo
	"\n" +
	reg("0000000004", "20261130", "0000000040000", "00004", "ATM ")

// reg arma un registro de 40 posiciones: cuenta(10) fecha(8) importe(13) cantidad(5) canal(4).
func reg(cuenta, fecha, importe, cantidad, canal string) string {
	return cuenta + fecha + importe + cantidad + canal + "\n"
}

func TestProcess(t *testing.T) {
	store := &memStore{files: map[string][]byte{"incoming/movimientos/MOV20261130.txt": []byte(archivo)}}
	sink := &memSink{}
	res, err := procesador(t, store, sink).Process(context.Background(), "b", "incoming/movimientos/MOV20261130.txt")
	if err != nil {
		t.Fatal(err)
	}
	if res.Loaded != 3 || res.Rejected != 1 {
		t.Errorf("res = %+v", res)
	}
	if len(sink.batches) != 2 || len(sink.batches[0]) != 2 {
		t.Errorf("se esperaban lotes de 2 y 1: %d lotes", len(sink.batches))
	}
	if sink.batches[0][0].InsertID != "incoming/movimientos/MOV20261130.txt#1" {
		t.Errorf("insertID = %q", sink.batches[0][0].InsertID)
	}
	if _, ok := store.files["processed/2026/12/01/movimientos/MOV20261130.txt"]; !ok {
		t.Errorf("el archivo no se movió a processed/: %v", keys(store.files))
	}
	rej := string(store.files["rejected/movimientos/MOV20261130.txt.rechazos.tsv"])
	if !strings.HasPrefix(rej, "3\t") || !strings.Contains(rej, "cuenta: campo obligatorio") {
		t.Errorf("rechazos = %q", rej)
	}
}

func TestProcess_IgnoraFueraDeIncoming(t *testing.T) {
	store := &memStore{files: map[string][]byte{"processed/x.txt": nil}}
	_, err := procesador(t, store, &memSink{}).Process(context.Background(), "b", "processed/x.txt")
	var ign ErrIgnored
	if !errors.As(err, &ign) {
		t.Fatalf("err = %v", err)
	}
	if _, ok := store.files["processed/x.txt"]; !ok {
		t.Error("un objeto ignorado no debe moverse")
	}
}

func TestProcess_LayoutDesconocidoVaAFailed(t *testing.T) {
	store := &memStore{files: map[string][]byte{"incoming/clientes/C.txt": []byte("x")}}
	if _, err := procesador(t, store, &memSink{}).Process(context.Background(), "b", "incoming/clientes/C.txt"); err == nil {
		t.Fatal("se esperaba error")
	}
	if _, ok := store.files["failed/C.txt"]; !ok {
		t.Errorf("debería moverse a failed/: %v", keys(store.files))
	}
}

func TestProcess_ErrorDeBigQueryNoMueveElArchivo(t *testing.T) {
	obj := "incoming/movimientos/M.txt"
	store := &memStore{files: map[string][]byte{obj: []byte(archivo)}}
	_, err := procesador(t, store, &memSink{err: errors.New("quota")}).Process(context.Background(), "b", obj)
	if err == nil {
		t.Fatal("se esperaba error")
	}
	if _, ok := store.files[obj]; !ok {
		t.Error("ante un error transitorio el archivo debe quedar en incoming/ para reintentar")
	}
}

func keys(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
