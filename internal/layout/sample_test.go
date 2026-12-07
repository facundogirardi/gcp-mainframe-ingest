package layout

import (
	"bufio"
	"os"
	"testing"
)

// El archivo de muestra tiene 4 registros válidos y 2 con errores (cuenta vacía y fecha 20261301).
func TestArchivoDeMuestra(t *testing.T) {
	ls, err := LoadDir("../../layouts")
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open("../../samples/MOV20261130.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ok, bad := 0, 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if _, err := ls["movimientos"].ParseRecord(sc.Text()); err != nil {
			bad++
		} else {
			ok++
		}
	}
	if ok != 4 || bad != 2 {
		t.Errorf("válidos=%d rechazados=%d, se esperaba 4 y 2", ok, bad)
	}
}
