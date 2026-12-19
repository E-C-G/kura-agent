//go:build !windows && !linux && !darwin

package machine

import "github.com/E-C-G/kura-agent/internal/state"

func collect(*state.Machine) {}
