package arquivos

import (
	"context"
	"errors"
	"testing"
)

func TestReservarEnvioSemVagaDevolveOcupado(t *testing.T) {
	var devolver []func()
	for range EnviosSimultaneos {
		d, err := ReservarEnvio(context.Background())
		if err != nil {
			t.Fatalf("vaga %d: %v", len(devolver)+1, err)
		}
		devolver = append(devolver, d)
	}
	cancelado, cancelar := context.WithCancel(context.Background())
	cancelar()
	if _, err := ReservarEnvio(cancelado); !errors.Is(err, ErrEnviosOcupados) {
		t.Fatalf("sem vaga: esperava ErrEnviosOcupados, veio %v", err)
	}
	devolver[0]()
	d, err := ReservarEnvio(context.Background())
	if err != nil {
		t.Fatalf("depois de devolver uma vaga: %v", err)
	}
	d()
	for _, d := range devolver[1:] {
		d()
	}
}
