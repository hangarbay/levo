package autodriver

import (
	"github.com/hangarbay/levo/internal/platform/driver"
	"github.com/hangarbay/levo/internal/platform/drivers/windows"
)

func newDriver() driver.Driver { return windows.New() }
