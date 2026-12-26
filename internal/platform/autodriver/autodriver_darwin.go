package autodriver

import (
	"github.com/hangarbay/levo/internal/platform/driver"
	"github.com/hangarbay/levo/internal/platform/drivers/darwin"
)

func newDriver() driver.Driver { return darwin.New() }
