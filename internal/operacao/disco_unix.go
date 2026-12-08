//go:build unix

package operacao

import (
	"math"
	"syscall"
)

// espacoEmDisco lê livre (para quem não é root, como o actuator) e total, em bytes.
func espacoEmDisco(caminho string) (livre, total int64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(caminho, &st); err != nil || st.Bsize <= 0 {
		return 0, 0, false
	}
	bloco := float64(st.Bsize)
	return emBytes(float64(st.Bavail) * bloco), emBytes(float64(st.Blocks) * bloco), true
}

func emBytes(v float64) int64 { return int64(math.Min(v, math.MaxInt64)) }
