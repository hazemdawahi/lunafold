//go:build !linux && !windows

package daemon

import "github.com/hazemdawahi/lunafold/app/internal/contract"

// spaceRefusal refuses no folder on macOS: the mount rule of D-190 is Linux's.
func spaceRefusal(string) string { return "" }

// spaceWarnings: doctor warns about places on Windows only (D-426).
func spaceWarnings(contract.LocalSpace, func(string) string) []SpaceWarning { return nil }
