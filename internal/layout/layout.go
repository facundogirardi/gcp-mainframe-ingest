// Package layout describe registros de ancho fijo (como los de COBOL/Natural) y los convierte en filas.
package layout

import (
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Tipos de campo soportados.
const (
	TypeString  = "string"  // texto, se recortan blancos
	TypeInt     = "int"     // entero con signo opcional al principio o al final (+/-)
	TypeDecimal = "decimal" // numérico con decimales implícitos (PIC 9(n)V99), usa Scale
	TypeDate    = "date"    // fecha con Format (por defecto AAAAMMDD); ceros o blancos = nulo
)

// Field es un campo del registro. Start es 1-based, como en los diseños de registro del mainframe.
type Field struct {
	Name     string `yaml:"name"`
	Start    int    `yaml:"start"`
	Length   int    `yaml:"length"`
	Type     string `yaml:"type"`
	Scale    int    `yaml:"scale,omitempty"`
	Format   string `yaml:"format,omitempty"`
	Required bool   `yaml:"required,omitempty"`
}

// Layout es el diseño de un tipo de archivo y la tabla de BigQuery de destino.
type Layout struct {
	Name         string  `yaml:"name"`
	Table        string  `yaml:"table"`
	RecordLength int     `yaml:"record_length"`
	SkipHeader   int     `yaml:"skip_header,omitempty"`
	Fields       []Field `yaml:"fields"`
}

// Row es una fila lista para insertar.
type Row map[string]any

// Parse lee un layout desde YAML y lo valida.
func Parse(b []byte) (*Layout, error) {
	var l Layout
	if err := yaml.Unmarshal(b, &l); err != nil {
		return nil, err
	}
	return &l, l.Validate()
}

// LoadDir carga todos los *.yaml de una carpeta, indexados por nombre.
func LoadDir(dir string) (map[string]*Layout, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, err
	}
	out := map[string]*Layout{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		l, err := Parse(b)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(f), err)
		}
		out[l.Name] = l
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no hay layouts en %s", dir)
	}
	return out, nil
}

// Validate controla nombres, tipos y que los campos no se superpongan ni excedan el registro.
func (l *Layout) Validate() error {
	var errs []error
	if l.Name == "" || l.Table == "" {
		errs = append(errs, errors.New("name y table son obligatorios"))
	}
	if l.RecordLength <= 0 {
		errs = append(errs, errors.New("record_length debe ser positivo"))
	}
	used := make([]string, l.RecordLength+1)
	for _, f := range l.Fields {
		switch f.Type {
		case TypeString, TypeInt, TypeDecimal, TypeDate:
		default:
			errs = append(errs, fmt.Errorf("%s: tipo %q no soportado", f.Name, f.Type))
		}
		end := f.Start + f.Length - 1
		if f.Start < 1 || f.Length < 1 || end > l.RecordLength {
			errs = append(errs, fmt.Errorf("%s: posición %d-%d fuera del registro de %d", f.Name, f.Start, end, l.RecordLength))
			continue
		}
		for p := f.Start; p <= end; p++ {
			if used[p] != "" {
				errs = append(errs, fmt.Errorf("%s: se superpone con %s en la posición %d", f.Name, used[p], p))
				break
			}
			used[p] = f.Name
		}
	}
	return errors.Join(errs...)
}

// ParseRecord convierte una línea en una fila. Devuelve todos los errores de campo juntos.
func (l *Layout) ParseRecord(line string) (Row, error) {
	line = strings.TrimRight(line, "\r\n")
	if n := utf8.RuneCountInString(line); n < l.RecordLength {
		line += strings.Repeat(" ", l.RecordLength-n) // los blancos finales suelen perderse en la transferencia
	} else if n > l.RecordLength {
		return nil, fmt.Errorf("longitud %d, se esperaba %d", n, l.RecordLength)
	}
	runes := []rune(line)
	row := Row{}
	var errs []error
	for _, f := range l.Fields {
		raw := string(runes[f.Start-1 : f.Start-1+f.Length])
		v, err := f.convert(raw)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s=%q: %w", f.Name, raw, err))
			continue
		}
		if v == nil && f.Required {
			errs = append(errs, fmt.Errorf("%s: campo obligatorio vacío", f.Name))
			continue
		}
		row[f.Name] = v
	}
	return row, errors.Join(errs...)
}

func (f Field) convert(raw string) (any, error) {
	s := strings.TrimSpace(raw)
	switch f.Type {
	case TypeString:
		if s == "" {
			return nil, nil
		}
		return s, nil
	case TypeInt:
		if s == "" {
			return nil, nil
		}
		return strconv.ParseInt(normalizeSign(s), 10, 64)
	case TypeDecimal:
		if s == "" {
			return nil, nil
		}
		n, ok := new(big.Int).SetString(normalizeSign(s), 10)
		if !ok {
			return nil, errors.New("no es numérico")
		}
		// big.Rat conserva la precisión exacta (BigQuery NUMERIC); nunca float64 para importes.
		return new(big.Rat).SetFrac(n, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(f.Scale)), nil)), nil
	case TypeDate:
		if s == "" || strings.Trim(s, "0") == "" {
			return nil, nil
		}
		format := f.Format
		if format == "" {
			format = "20060102"
		}
		t, err := time.Parse(format, s)
		if err != nil {
			return nil, errors.New("fecha inválida")
		}
		return t.Format("2006-01-02"), nil
	}
	return nil, fmt.Errorf("tipo %q no soportado", f.Type)
}

// normalizeSign acepta "123-" (signo al final, típico de COBOL) además de "-123".
func normalizeSign(s string) string {
	if strings.HasSuffix(s, "-") {
		return "-" + strings.TrimSuffix(s, "-")
	}
	return strings.TrimSuffix(s, "+")
}
