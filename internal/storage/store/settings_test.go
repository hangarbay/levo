package store_test

import (
	"context"
	"testing"

	"github.com/hangarbay/levo/internal/storage/store"
	"github.com/hangarbay/levo/internal/testkit"
)

func TestStore_SettingsRoundTrip(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(testkit.TempSQLitePath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, ok, err := st.LoadSetting(ctx, "model.config"); err != nil || ok {
		t.Fatalf("LoadSetting missing = ok:%v err:%v", ok, err)
	}
	if err := st.SaveSetting(ctx, "model.config", `{"model_id":"llama3"}`); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSetting(ctx, "model.config", `{"model_id":"qwen"}`); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.LoadSetting(ctx, "model.config")
	if err != nil || !ok || got != `{"model_id":"qwen"}` {
		t.Fatalf("LoadSetting = %q %v %v", got, ok, err)
	}
	if err := st.SaveSetting(ctx, "", "x"); err == nil {
		t.Fatal("empty setting key accepted")
	}
}
