// Package ingest procesa un archivo de ancho fijo: lo parsea, carga las filas válidas
// y deja un archivo de rechazos con el motivo de cada uno.
package ingest

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"strings"
	"time"

	"github.com/facundogirardi/gcp-mainframe-ingest/internal/layout"
)

// Prefijos de la convención de carpetas del bucket.
const (
	PrefixIncoming  = "incoming/"  // incoming/<layout>/<archivo>
	PrefixProcessed = "processed/" // archivos cargados
	PrefixRejected  = "rejected/"  // registros con error, con el motivo
	PrefixFailed    = "failed/"    // archivos que no se pudieron procesar
)

// Store abstrae Cloud Storage.
type Store interface {
	Open(ctx context.Context, bucket, object string) (io.ReadCloser, error)
	Write(ctx context.Context, bucket, object string, data []byte) error
	Move(ctx context.Context, bucket, src, dst string) error
}

// Record es una fila con un ID estable para que BigQuery descarte duplicados si se reintenta.
type Record struct {
	InsertID string
	Row      layout.Row
}

// Sink abstrae BigQuery.
type Sink interface {
	Insert(ctx context.Context, table string, records []Record) error
}

// Result resume el procesamiento de un archivo.
type Result struct {
	Object   string `json:"object"`
	Layout   string `json:"layout"`
	Loaded   int    `json:"loaded"`
	Rejected int    `json:"rejected"`
}

// Processor coordina lectura, parseo y carga.
type Processor struct {
	Store     Store
	Sink      Sink
	Layouts   map[string]*layout.Layout
	BatchSize int
	Log       *slog.Logger
	Now       func() time.Time
}

// ErrIgnored indica que el objeto no corresponde a la carpeta de entrada.
type ErrIgnored struct{ Object string }

func (e ErrIgnored) Error() string { return "objeto ignorado: " + e.Object }

// ErrPermanent marca errores que no se resuelven reintentando (el archivo ya se movió a failed/).
var ErrPermanent = errors.New("error permanente")

// LayoutFor deduce el layout a partir de la ruta incoming/<layout>/<archivo>.
func (p *Processor) LayoutFor(object string) (*layout.Layout, error) {
	if !strings.HasPrefix(object, PrefixIncoming) || strings.HasSuffix(object, "/") {
		return nil, ErrIgnored{object}
	}
	parts := strings.SplitN(strings.TrimPrefix(object, PrefixIncoming), "/", 2)
	if len(parts) != 2 || parts[1] == "" {
		return nil, fmt.Errorf("ruta %q: se esperaba incoming/<layout>/<archivo>", object)
	}
	l, ok := p.Layouts[parts[0]]
	if !ok {
		return nil, fmt.Errorf("no existe el layout %q", parts[0])
	}
	return l, nil
}

// Process carga un archivo. Si falla, mueve el archivo a failed/ y devuelve el error.
func (p *Processor) Process(ctx context.Context, bucket, object string) (Result, error) {
	res := Result{Object: object}
	l, err := p.LayoutFor(object)
	if err != nil {
		if _, ignored := err.(ErrIgnored); !ignored {
			p.fail(ctx, bucket, object, err)
			return res, fmt.Errorf("%w: %w", ErrPermanent, err)
		}
		return res, err
	}
	res.Layout = l.Name

	rc, err := p.Store.Open(ctx, bucket, object)
	if err != nil {
		return res, fmt.Errorf("abrir %s: %w", object, err) // error transitorio: Eventarc reintenta
	}
	defer rc.Close()

	batchSize := p.BatchSize
	if batchSize <= 0 {
		batchSize = 500
	}
	var (
		batch   []Record
		rejects bytes.Buffer
		lineNo  int
	)
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if err := p.Sink.Insert(ctx, l.Table, batch); err != nil {
			return fmt.Errorf("insertar en %s: %w", l.Table, err)
		}
		res.Loaded += len(batch)
		batch = batch[:0]
		return nil
	}

	sc := bufio.NewScanner(rc)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		lineNo++
		line := sc.Text()
		if lineNo <= l.SkipHeader || strings.TrimSpace(line) == "" {
			continue
		}
		row, perr := l.ParseRecord(line)
		if perr != nil {
			res.Rejected++
			fmt.Fprintf(&rejects, "%d\t%s\t%s\n", lineNo, strings.ReplaceAll(perr.Error(), "\n", "; "), line)
			continue
		}
		batch = append(batch, Record{InsertID: fmt.Sprintf("%s#%d", object, lineNo), Row: row})
		if len(batch) >= batchSize {
			if err := flush(); err != nil {
				return res, err
			}
		}
	}
	if err := sc.Err(); err != nil {
		return res, fmt.Errorf("leer %s: %w", object, err)
	}
	if err := flush(); err != nil {
		return res, err
	}

	base := strings.TrimPrefix(object, PrefixIncoming)
	if rejects.Len() > 0 {
		if err := p.Store.Write(ctx, bucket, PrefixRejected+base+".rechazos.tsv", rejects.Bytes()); err != nil {
			return res, fmt.Errorf("grabar rechazos: %w", err)
		}
	}
	dst := PrefixProcessed + p.now().Format("2006/01/02/") + base
	if err := p.Store.Move(ctx, bucket, object, dst); err != nil {
		return res, fmt.Errorf("mover a %s: %w", dst, err)
	}
	p.log().Info("archivo procesado", "object", object, "layout", l.Name, "loaded", res.Loaded, "rejected", res.Rejected)
	return res, nil
}

func (p *Processor) fail(ctx context.Context, bucket, object string, cause error) {
	dst := PrefixFailed + path.Base(object)
	if err := p.Store.Move(ctx, bucket, object, dst); err != nil {
		p.log().Error("no se pudo mover a failed/", "object", object, "err", err)
		return
	}
	p.log().Error("archivo rechazado", "object", object, "destino", dst, "causa", cause.Error())
}

func (p *Processor) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Processor) log() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.Default()
}
