// Package autodriver selects the OS driver for the running platform.
package autodriver

import "github.com/hangarbay/levo/internal/platform/driver"

// New returns the driver for the current operating system.
func New() driver.Driver { return newDriver() }
