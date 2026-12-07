package update

import (
	"errors"
	"sync/atomic"
)

// ErrManualDistribution is returned when the app has no release channel.
var ErrManualDistribution = errors.New("Pigeon updates are installed manually from a Pigeon package")

// Configure the executable before it starts any command or server. The
// upstream updater stays available to its package tests and unconfigured
// callers, while the Pigeon executable has no built-in release source.
var manualDistribution atomic.Bool

func UseManualDistribution() { manualDistribution.Store(true) }

func ManualDistribution() bool { return manualDistribution.Load() }
