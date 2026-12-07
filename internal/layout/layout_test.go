package layout

import (
	"math/big"
	"strings"
	"testing"
)

const movimientosYAML = `
name: movimientos
table: core.movimientos
record_length: 40
fields:
  - {name: cuenta,  start: 1,  length: 10, type: string, required: true}
  - {name: fecha,   start: 11, length: 8,  type: date}
  - {name: importe, start: 19, length: 13, type: decimal, scale: 2}
  - {name: cantidad, start: 32, length: 5, type: int}
  - {name: canal,   start: 37, length: 4,  type: string}
`

func mustLayout(t *testing.T) *Layout {
	t.Helper()
	l, err := Parse([]byte(movimientosYAML))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestParseRecord(t *testing.T) {
	l := mustLayout(t)
	row, err := l.ParseRecord("0001234567" + "20261130" + "0000001234567" + "0003-" + "ATM ")
	if err != nil {
		t.Fatal(err)
	}
	if row["cuenta"] != "0001234567" || row["fecha"] != "2026-11-30" || row["canal"] != "ATM" {
		t.Errorf("row = %v", row)
	}
	if got := row["importe"].(*big.Rat); got.Cmp(big.NewRat(1234567, 100)) != 0 {
		t.Errorf("importe = %s", got.FloatString(2))
	}
	if row["cantidad"] != int64(-3) {
		t.Errorf("cantidad = %v (signo al final estilo COBOL)", row["cantidad"])
	}
}

func TestParseRecord_BlancosFinalesYNulos(t *testing.T) {
	l := mustLayout(t)
	row, err := l.ParseRecord("0001234567000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	if row["fecha"] != nil || row["canal"] != nil || row["cantidad"] != nil {
		t.Errorf("se esperaban nulos: %v", row)
	}
}

func TestParseRecord_Errores(t *testing.T) {
	l := mustLayout(t)
	_, err := l.ParseRecord("          20261340000000ABC4567")
	if err == nil {
		t.Fatal("se esperaban errores")
	}
	for _, want := range []string{"cuenta: campo obligatorio", "fecha", "importe"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("falta %q en %v", want, err)
		}
	}
	if _, err := l.ParseRecord(strings.Repeat("X", 41)); err == nil {
		t.Error("registro demasiado largo debería fallar")
	}
}

func TestValidate(t *testing.T) {
	_, err := Parse([]byte(`
name: x
table: d.t
record_length: 10
fields:
  - {name: a, start: 1, length: 6, type: string}
  - {name: b, start: 5, length: 3, type: string}
  - {name: c, start: 9, length: 5, type: int}
  - {name: d, start: 8, length: 1, type: float}
`))
	if err == nil {
		t.Fatal("se esperaban errores")
	}
	for _, want := range []string{"se superpone", "fuera del registro", `tipo "float"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("falta %q en %v", want, err)
		}
	}
}

func TestLoadDir(t *testing.T) {
	ls, err := LoadDir("../../layouts")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := ls["movimientos"]; !ok {
		t.Errorf("layouts = %v", ls)
	}
}
