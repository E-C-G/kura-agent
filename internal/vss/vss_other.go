//go:build !windows

package vss

import (
	"context"
	"time"
)

// System renvoie le preneur de clichés du système : aucun hors Windows.
func System() Snapshotter { return unsupported{} }

type unsupported struct{}

func (unsupported) Create(context.Context, []string, time.Duration) (Set, error) {
	return nil, ErrUnsupported
}

// VolumeOf : pas de volumes VSS hors Windows.
func VolumeOf(string) (Volume, error) { return Volume{}, ErrUnsupported }

// Writers : pas de writers hors Windows.
func Writers(time.Duration) ([]Writer, error) { return nil, ErrUnsupported }

// ShadowStorage : pas d'espace des clichés hors Windows.
func ShadowStorage(string) (Storage, error) { return Storage{}, ErrUnsupported }
