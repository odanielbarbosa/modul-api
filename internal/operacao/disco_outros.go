//go:build !unix

package operacao

// espacoEmDisco fora de unix (o desenvolvimento no Windows): sem medida, o disco fica UNKNOWN.
func espacoEmDisco(string) (livre, total int64, ok bool) { return 0, 0, false }
