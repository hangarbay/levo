package autodriver

import (
	"github.com/hangarbay/levo/internal/platform/driver"
	"github.com/hangarbay/levo/internal/platform/drivers/linux"
)

func newDriver() driver.Driver { return linux.New() }
