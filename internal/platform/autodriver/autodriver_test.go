package autodriver_test

import (
	"runtime"
	"testing"

	"github.com/hangarbay/levo/internal/domain"
	"github.com/hangarbay/levo/internal/platform/autodriver"
)

func TestNewSelectsPlatformDriver(t *testing.T) {
	d := autodriver.New()
	if d == nil {
		t.Fatal("New returned nil")
	}
	supported := runtime.GOOS == "darwin" || runtime.GOOS == "linux" || runtime.GOOS == "windows"
	if got := d.Supports(domain.KindClick); got != supported {
		t.Fatalf("Supports(Click) = %v on %s, want %v", got, runtime.GOOS, supported)
	}
}
