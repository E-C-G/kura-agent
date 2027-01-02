//go:build !windows

package power

// KeepAwake ne fait rien hors Windows.
func KeepAwake(string) (release func(), err error) { return func() {}, nil }
